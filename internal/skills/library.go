package skills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// StoreDir is where the plugins added on the page are kept, one folder
// each: the plugin's files in pluginDir and where they came from in
// originFile. It is outside the application data directory, which the AI
// may not read.
func StoreDir(home string) string { return filepath.Join(home, "AgentRelay", "plugins") }

const (
	pluginDir  = "plugin"
	originFile = "source.json"
)

// Bounds of one plugin and of one download.
const (
	maxPluginFiles = 5000
	maxPluginBytes = 100 << 20
	fetchTimeout   = 3 * time.Minute
)

// origin is where an added plugin came from: Source is what the page looks
// at again for 更新, Item the plugin's name there.
type origin struct {
	Source string `json:"source"`
	Item   string `json:"item"`
	Added  int64  `json:"added"`
}

func readOrigin(dir string) (origin, error) {
	var o origin
	b, err := os.ReadFile(filepath.Join(dir, originFile))
	if err != nil {
		return o, err
	}
	return o, json.Unmarshal(b, &o)
}

// Problem is a failure in words for the owner.
type Problem string

func (p Problem) Error() string { return string(p) }

// Market is a plugin marketplace the owner already has in Claude Code.
type Market struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

// Found is one plugin a source offers.
type Found struct {
	Name     string   `json:"name"`
	Note     string   `json:"note"`
	Skills   int      `json:"skills"`
	Agents   int      `json:"agents"`
	Commands int      `json:"commands"`
	Left     []string `json:"left"`
	// Elsewhere: it is in a repository of its own, read when it is added.
	Elsewhere bool `json:"elsewhere,omitempty"`
	// Bad says why it cannot be added.
	Bad string `json:"bad,omitempty"`

	rel    string // its folder in the tree
	remote *remote
}

// Listing is what looking at a source found.
type Listing struct {
	Source string  `json:"source"`
	Items  []Found `json:"items"`
}

// remote is a folder of a git repository.
type remote struct{ URL, Ref, SHA, Path string }

type tree struct {
	dir  string // the repository's files
	temp bool
	Listing
}

// Library looks at sources and keeps the added plugins of one home. One
// operation runs at a time.
type Library struct {
	Home string
	Tmp  string
	// Git finds the git to run, "" when there is none (nil: /usr/bin/git);
	// Env adds to the environment of a download (PATH, the system proxy);
	// Args go before the subcommand.
	Git  func(context.Context) string
	Env  func(context.Context) []string
	Args []string
	Logf func(string, ...any)
	Now  func() time.Time

	mu   sync.Mutex
	last *tree // what was looked at last: adding from it needs no new download
}

func (l *Library) logf(format string, args ...any) {
	if l.Logf != nil {
		l.Logf(format, args...)
	}
}

// Markets are the marketplaces known to Claude Code whose files are here.
func (l *Library) Markets() []Market {
	out := []Market{}
	for name, m := range l.known() {
		if _, err := os.Stat(m.dir); err == nil {
			out = append(out, Market{Name: name, Source: m.source})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type knownMarket struct{ dir, source string }

func (l *Library) known() map[string]knownMarket {
	var file map[string]struct {
		Source struct {
			Source, Repo, URL string
		} `json:"source"`
		Dir string `json:"installLocation"`
	}
	out := map[string]knownMarket{}
	b, err := os.ReadFile(filepath.Join(l.Home, ".claude/plugins/known_marketplaces.json"))
	if err != nil || json.Unmarshal(b, &file) != nil {
		return out
	}
	for name, m := range file {
		source := m.Source.Repo
		if source == "" {
			source = m.Source.URL
		}
		if _, err := parseSource(source); err == nil && filepath.IsAbs(m.Dir) {
			out[name] = knownMarket{m.Dir, source}
		}
	}
	return out
}

var (
	shortRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
	gitRef    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/@+-]*$`)
	gitSHA    = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

const badSource = Problem("看不懂这个地址。填 GitHub 上的「作者/仓库」，或者完整的 https:// 地址。")

// parseSource reads what the owner typed: owner/repo, a repository's
// address, or a page of a folder in it (…/tree/<branch>/<folder>).
func parseSource(s string) (remote, error) {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "git@github.com:"); ok {
		s = "https://github.com/" + rest
	}
	if shortRepo.MatchString(s) {
		s = "https://github.com/" + s
	} else if strings.HasPrefix(s, "github.com/") || strings.HasPrefix(s, "www.github.com/") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return remote{}, badSource
	}
	path := strings.Trim(u.Path, "/")
	r := remote{}
	if u.Hostname() == "github.com" || u.Hostname() == "www.github.com" {
		p := strings.Split(path, "/")
		if len(p) < 2 {
			return remote{}, badSource
		}
		if len(p) > 3 && (p[2] == "tree" || p[2] == "blob") {
			r.Ref, r.Path = p[3], strings.TrimSuffix(strings.TrimSuffix(strings.Join(p[4:], "/"), "SKILL.md"), "/")
		}
		path = strings.TrimSuffix(p[0]+"/"+p[1], ".git") + ".git"
	}
	r.URL = "https://" + u.Host + "/" + path
	if path == "" || r.Ref != "" && !gitRef.MatchString(r.Ref) || r.Path != "" && !filepath.IsLocal(r.Path) {
		return remote{}, badSource
	}
	return r, nil
}

// repoName names a repository that is not a plugin: owner-repo.
func repoName(address string) string {
	p := strings.Split(strings.TrimSuffix(strings.Trim(address, "/"), ".git"), "/")
	if len(p) > 2 {
		p = p[len(p)-2:]
	}
	return pluginName(strings.Join(p, "-"))
}

// Look lists the plugins source offers: a marketplace's, or the one plugin
// (or collection of skills) a repository or folder is.
func (l *Library) Look(ctx context.Context, source string) (Listing, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, err := l.look(ctx, strings.TrimSpace(source), false)
	if err != nil {
		return Listing{}, err
	}
	return t.Listing, nil
}

// look reads source; fresh does without the copies already here.
func (l *Library) look(ctx context.Context, source string, fresh bool) (*tree, error) {
	at, err := parseSource(source)
	if err != nil {
		return nil, err
	}
	if !fresh && l.last != nil && l.last.Source == source {
		if _, err := os.Stat(l.last.dir); err == nil {
			return l.last, nil
		}
	}
	t := &tree{Listing: Listing{Source: source, Items: []Found{}}}
	if !fresh {
		for _, m := range l.known() {
			if m.source == source {
				t.dir = m.dir
			}
		}
	}
	if t.dir == "" {
		dir, err := os.MkdirTemp(l.Tmp, "agentrelay-plugin-")
		if err != nil {
			return nil, err
		}
		if err := l.fetch(ctx, at, dir); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		t.dir, t.temp = dir, true
	}
	if t.dir, err = filepath.EvalSymlinks(t.dir); err == nil {
		err = t.list(at)
	}
	if err != nil {
		t.drop()
		return nil, err
	}
	l.last.drop()
	l.last = t
	return t, nil
}

func (t *tree) drop() {
	if t != nil && t.temp {
		os.RemoveAll(t.dir)
	}
}

// marketFiles are where a repository lists its plugins, for Claude Code, for
// Codex and for Cursor. The lists differ (Cursor's own has hundreds more in
// its own), and a plugin works the same whichever names it: they are put
// together, the first to name one counts.
var marketFiles = []string{".claude-plugin/marketplace.json", ".agents/plugins/marketplace.json", ".cursor-plugin/marketplace.json"}

const nothingHere = Problem("这里没有找到 skill 或插件：没有 SKILL.md，也没有插件清单。换一个地址试试。")

func (t *tree) list(at remote) error {
	base := filepath.Join(t.dir, at.Path)
	if at.Path == "" {
		for _, f := range marketFiles {
			var m struct {
				Plugins []struct {
					Name        string          `json:"name"`
					Description string          `json:"description"`
					Source      json.RawMessage `json:"source"`
				} `json:"plugins"`
				Metadata struct {
					Root string `json:"pluginRoot"`
				} `json:"metadata"`
			}
			b, err := os.ReadFile(filepath.Join(t.dir, f))
			if err != nil || json.Unmarshal(b, &m) != nil || len(m.Plugins) == 0 {
				continue
			}
			for _, e := range m.Plugins {
				it := Found{Name: pluginName(e.Name), Note: oneLine(e.Description), Left: []string{}}
				if it.Name == "" || slices.ContainsFunc(t.Items, func(f Found) bool { return f.Name == it.Name }) {
					continue
				}
				var rel string
				if json.Unmarshal(e.Source, &rel) == nil {
					it.rel = filepath.Clean(rel)
					if !strings.HasPrefix(rel, "./") && !strings.HasPrefix(rel, "../") {
						it.rel = filepath.Join(m.Metadata.Root, rel)
					}
					it.count(filepath.Join(t.dir, it.rel))
				} else {
					it.away(e.Source)
				}
				t.Items = append(t.Items, it)
			}
		}
		if len(t.Items) > 0 {
			// What cannot be added comes last.
			sort.SliceStable(t.Items, func(i, j int) bool { return t.Items[i].Bad == "" && t.Items[j].Bad != "" })
			return nil
		}
	}
	it := Found{Name: repoName(at.URL), Left: []string{}, rel: at.Path}
	if at.Path != "" {
		it.Name = pluginName(filepath.Base(at.Path))
	}
	if p, err := readPlugin(base, ""); err == nil && p.Name != "" {
		it.Name = p.Name
	}
	it.count(base)
	if it.Bad != "" {
		return nothingHere
	}
	t.Items = append(t.Items, it)
	return nil
}

const nothingUsable = "里面没有 skill、子助手或命令，AgentRelay 用不上。"

func (f *Found) count(dir string) {
	p, err := readPlugin(dir, f.Name)
	if err != nil || f.rel != "" && !filepath.IsLocal(f.rel) {
		f.Bad = "清单里写的文件夹不在这个仓库里。"
		return
	}
	if f.Note == "" {
		f.Note = p.Note
	}
	f.Skills, f.Agents, f.Commands, f.Left = len(p.Skills), len(p.Agents), len(p.Commands), p.Left
	if p.empty() {
		f.Bad = nothingUsable
	}
}

// away reads the source of a plugin kept in another repository.
func (f *Found) away(raw json.RawMessage) {
	var s struct{ Source, Repo, URL, Ref, SHA, Path string }
	_ = json.Unmarshal(raw, &s)
	address := s.URL
	if s.Source == "github" {
		address = s.Repo
	}
	r, err := parseSource(address)
	if err != nil || s.Ref != "" && !gitRef.MatchString(s.Ref) || s.SHA != "" && !gitSHA.MatchString(s.SHA) || s.Path != "" && !filepath.IsLocal(filepath.Clean(s.Path)) {
		f.Bad = "它的来源 AgentRelay 取不了，请在 Claude Code 里装，装好后会出现在这一页。"
		return
	}
	if s.Path != "" {
		r.Path = filepath.Clean(s.Path)
	}
	r.Ref, r.SHA = s.Ref, s.SHA
	f.Elsewhere, f.remote = true, &r
}

// Add takes the plugin name of source and keeps it; the one of that name
// kept before is replaced. It returns the name it goes by.
func (l *Library) Add(ctx context.Context, source, name string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	name, _, err := l.add(ctx, strings.TrimSpace(source), name, false)
	return name, err
}

// Update takes an added plugin again from where it came from; changed is
// false when it is the same.
func (l *Library) Update(ctx context.Context, name string) (changed bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	dir, ok := l.kept(name)
	if !ok {
		return false, gonePlugin
	}
	o, err := readOrigin(dir)
	if err != nil {
		return false, gonePlugin
	}
	_, changed, err = l.add(ctx, o.Source, o.Item, true)
	return changed, err
}

// Remove deletes an added plugin from the store.
func (l *Library) Remove(name string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	dir, ok := l.kept(name)
	if !ok {
		return gonePlugin
	}
	return os.RemoveAll(dir)
}

const gonePlugin = Problem("这个插件不在了，刷新一下再看。")

func (l *Library) kept(name string) (string, bool) {
	if name == "" || strings.HasPrefix(name, ".") || name != pluginName(name) {
		return "", false
	}
	dir := filepath.Join(StoreDir(l.Home), name)
	_, err := os.Stat(filepath.Join(dir, originFile))
	return dir, err == nil
}

func (l *Library) add(ctx context.Context, source, name string, fresh bool) (string, bool, error) {
	t, err := l.look(ctx, source, fresh)
	if err != nil {
		return "", false, err
	}
	var it *Found
	for i := range t.Items {
		if t.Items[i].Name == name {
			it = &t.Items[i]
		}
	}
	switch {
	case it == nil:
		return "", false, Problem("「" + name + "」已经不在那个来源里了。")
	case it.Bad != "":
		return "", false, Problem(it.Bad)
	}
	repo, from := t.dir, filepath.Join(t.dir, it.rel)
	if it.remote != nil {
		if repo, err = os.MkdirTemp(l.Tmp, "agentrelay-plugin-"); err != nil {
			return "", false, err
		}
		defer os.RemoveAll(repo)
		if err := l.fetch(ctx, *it.remote, repo); err != nil {
			return "", false, err
		}
		if repo, err = filepath.EvalSymlinks(repo); err != nil {
			return "", false, err
		}
		from = filepath.Join(repo, it.remote.Path)
	}
	store := StoreDir(l.Home)
	if err := os.MkdirAll(store, 0o755); err != nil {
		return "", false, err
	}
	tmp, err := os.MkdirTemp(store, ".new-")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(tmp)
	to := filepath.Join(tmp, pluginDir)
	if err := copyPlugin(repo, from, to); err != nil {
		return "", false, err
	}
	if p, err := readPlugin(to, name); err != nil {
		return "", false, err
	} else if p.empty() {
		return "", false, Problem(nothingUsable)
	}
	b, err := json.MarshalIndent(origin{Source: source, Item: name, Added: l.now().UnixMilli()}, "", "  ")
	if err != nil {
		return "", false, err
	}
	if err := os.WriteFile(filepath.Join(tmp, originFile), b, 0o644); err != nil {
		return "", false, err
	}
	dst := filepath.Join(store, name)
	if _, err := os.Lstat(dst); err == nil {
		if treeHash(filepath.Join(dst, pluginDir)) == treeHash(to) {
			return name, false, nil
		}
		old := tmp + "-old"
		if err := os.Rename(dst, old); err != nil {
			return "", false, err
		}
		defer os.RemoveAll(old)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", false, err
	}
	return name, true, os.Chmod(dst, 0o755)
}

func (l *Library) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// copyPlugin copies the folder from, inside the repository repo, to a new
// folder to. A link is replaced by what it leads to, which has to be in the
// repository.
func copyPlugin(repo, from, to string) error {
	files, size := 0, int64(0)
	var walk func(src, dst string, depth int) error
	walk = func(src, dst string, depth int) error {
		real, err := filepath.EvalSymlinks(src)
		if err != nil {
			return nil // a link to nothing
		}
		if real != repo && !strings.HasPrefix(real, repo+"/") {
			return Problem("这个插件里有指向仓库外面的链接，没有添加。")
		}
		st, err := os.Stat(real)
		if err != nil {
			return err
		}
		switch {
		case st.IsDir():
			if depth > 20 {
				return Problem("这个插件的文件夹套得太深，没有添加。")
			}
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return err
			}
			entries, err := os.ReadDir(real)
			if err != nil {
				return err
			}
			for _, e := range entries {
				if e.Name() == ".git" || e.Name() == "node_modules" || e.Name() == ".DS_Store" {
					continue
				}
				if err := walk(filepath.Join(real, e.Name()), filepath.Join(dst, e.Name()), depth+1); err != nil {
					return err
				}
			}
			return nil
		case !st.Mode().IsRegular():
			return nil
		}
		files++
		if size += st.Size(); files > maxPluginFiles || size > maxPluginBytes {
			return Problem(fmt.Sprintf("这个插件太大了（超过 %d 个文件或 %d MB），没有添加。", maxPluginFiles, maxPluginBytes>>20))
		}
		in, err := os.Open(real)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644|st.Mode().Perm()&0o111)
		if err != nil {
			return err
		}
		if _, err = io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	}
	if st, err := os.Stat(from); err != nil || !st.IsDir() {
		return Problem("那个文件夹不在仓库里，没有添加。")
	}
	return walk(from, to, 0)
}

func treeHash(dir string) string {
	h := sha256.New()
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		b, _ := os.ReadFile(path)
		fmt.Fprintf(h, "%s\x00%d\x00", rel, len(b))
		h.Write(b)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))
}

// fetch puts the files of r's repository in the empty folder dir. Nothing
// asks for a password, and no hook or submodule of the repository runs.
func (l *Library) fetch(ctx context.Context, r remote, dir string) error {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	git := "/usr/bin/git"
	if l.Git != nil {
		if git = l.Git(ctx); git == "" {
			return Problem("这台 Mac 上没有可用的 git。在「终端」里运行 xcode-select --install 装好命令行开发者工具，再来添加。")
		}
	}
	want := r.SHA
	if want == "" {
		want = r.Ref
	}
	if want == "" {
		want = "HEAD"
	}
	var out []byte
	var err error
	for _, a := range [][]string{
		{"init", "-q", "--template=", "."},
		{"fetch", "-q", "--depth", "1", "--no-tags", "--no-recurse-submodules", r.URL, want},
		{"checkout", "-q", "--detach", "FETCH_HEAD"},
	} {
		if out, err = l.git(ctx, git, dir, a...); err != nil {
			break
		}
	}
	if err == nil {
		return nil
	}
	msg := strings.ToLower(string(out))
	l.logf("skills: git for %s: %v: %.300q", r.URL, err, out)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(msg, w) {
				return true
			}
		}
		return false
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return Problem("等了 3 分钟还没下载完，先停了。网络好一点再试。")
	case ctx.Err() != nil:
		return ctx.Err()
	case has("couldn't find remote ref", "not our ref", "unadvertised object"):
		return Problem("仓库里没有这个分支或版本：" + want + "。")
	case has("not found", "could not read username", "authentication failed", "403"):
		return Problem("没找到这个仓库，或者它是私有的、这台 Mac 上的 git 没有权限。检查一下地址。")
	case has("could not resolve", "failed to connect", "timed out", "connection", "ssl", "proxy"):
		return Problem("连不上 " + hostOf(r.URL) + "，看看网络或代理，再试一次。")
	}
	return Problem("没能下载这个仓库，再试一次；还不行的话，在「设置」里导出诊断信息看原因。")
}

func hostOf(address string) string {
	if u, err := url.Parse(address); err == nil {
		return u.Host
	}
	return address
}

func (l *Library) git(ctx context.Context, git, dir string, args ...string) ([]byte, error) {
	a := append([]string{"-c", "core.hooksPath=/dev/null", "-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "protocol.ssh.allow=always",
		"-c", "submodule.recurse=false", "-c", "core.fsmonitor=false", "-c", "gc.auto=0"}, l.Args...)
	cmd := exec.CommandContext(ctx, git, append(a, args...)...)
	cmd.Dir = dir
	// The owner's git settings apply: they give access to private
	// repositories, and may turn https into ssh.
	cmd.Env = []string{"HOME=" + l.Home, "PATH=/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin", "LANG=C", "LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/usr/bin/false", "GCM_INTERACTIVE=never", "GIT_SSH_COMMAND=ssh -oBatchMode=yes", "GIT_LFS_SKIP_SMUDGE=1"}
	if l.Env != nil {
		cmd.Env = append(cmd.Env, l.Env(ctx)...)
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd.CombinedOutput()
}
