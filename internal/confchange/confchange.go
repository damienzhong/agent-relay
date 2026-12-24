// Package confchange writes a project's own configuration back into the
// project (v7 第 8 步, 需求 84, 13c-config-project, 手机 ㉓～㉖): a steering
// file, AGENTS.md, a hook, mcp.json or a skill the owner changed on the
// config page, or a team's rules (.kiro/steering/agentrelay-rules.md).
//
// AgentRelay commits the new content itself, on top of the project's main
// branch, with git plumbing only (hash-object, a temporary index,
// commit-tree, update-ref): the owner's working tree, index and checked-out
// branch are never touched, and no model is called. It checks the commit
// changes exactly that one file to exactly that content, then follows the
// team's 合进 main 前问我 (Gates.Release): on, the change waits for the
// owner (a card on the phone and on the page); off, it goes on by itself.
// Going on is: push the branch to origin, open a pull request with gh, and
// merge it. Anything that does not go through stops the change (failed)
// with the reason; nothing is forced.
package confchange

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"agentrelay/internal/gitrepo"
	"agentrelay/internal/team"
)

// MaxText is the largest content a change carries.
const MaxText = 256 << 10

// RulesPath is where a team's rules go in its project.
const RulesPath = ".kiro/steering/agentrelay-rules.md"

// States.
const (
	Preparing = "preparing"
	Waiting   = "waiting"
	Merging   = "merging"
	Merged    = "merged"
	Failed    = "failed"
	Rejected  = "rejected"
)

// Change is one write-back.
type Change struct {
	ID       int64  `json:"id"`
	Code     string `json:"code"` // C-<id>
	TeamID   int64  `json:"team"`
	Team     string `json:"team_name"`
	Project  string `json:"project"`
	Path     string `json:"path"` // relative to the project
	Shown    string `json:"shown"`
	Kind     string `json:"kind"` // file, rules
	Remove   bool   `json:"remove"`
	Existed  bool   `json:"existed"`
	State    string `json:"state"`
	Auto     bool   `json:"auto"`
	Channel  string `json:"channel"`
	Base     string `json:"base"`
	BaseName string `json:"base_name"`
	Branch   string `json:"branch"`
	Commit   string `json:"commit"`
	PR       string `json:"pr"`
	PRNumber int    `json:"pr_number"`
	MergedAt string `json:"merged_sha"`
	Problem  string `json:"problem"`
	Added    int    `json:"added"`
	Removed  int    `json:"removed"`
	Diff     []Line `json:"diff,omitempty"`
	At       int64  `json:"at"`
	Updated  int64  `json:"updated"`

	text, old string
}

// Invalid is a change the owner can fix.
type Invalid string

func (e Invalid) Error() string { return string(e) }

// ErrChanged: main moved since the owner opened the file.
var ErrChanged = Invalid("main 上这个文件在你打开之后变了，请重新打开再改。")

// Code is a change's short name.
func Code(id int64) string { return fmt.Sprintf("C-%d", id) }

var skillRE = regexp.MustCompile(`^\.kiro/skills/[A-Za-z0-9._-]+/SKILL\.md$`)

// Allowed says whether rel (relative, slash-separated) is a file the page
// may write into a project.
func Allowed(rel string) bool {
	if rel == "" || path.Clean(rel) != rel || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "../") || strings.Contains(rel, "/../") {
		return false
	}
	dir, base := path.Split(rel)
	switch {
	case rel == "AGENTS.md", rel == ".kiro/settings/mcp.json":
		return true
	case dir == ".kiro/steering/":
		return strings.HasSuffix(base, ".md") && !strings.HasPrefix(base, ".")
	case dir == ".kiro/hooks/":
		return (strings.HasSuffix(base, ".json") || strings.HasSuffix(base, ".kiro.hook")) && !strings.HasPrefix(base, ".")
	}
	return skillRE.MatchString(rel)
}

// Service carries out changes. Notify is told when a change waits for the
// owner, went into main or stopped.
type Service struct {
	DB        *sql.DB
	Git       string          // the git executable
	LoginPath func() string   // the owner's login PATH (to find gh)
	Proxy     func() []string // HTTPS_PROXY etc. for gh
	Notify    func(context.Context, Change)
	Logf      func(string, ...any)
	Now       func() time.Time
	// GH overrides finding gh; NoFetch leaves origin alone (tests).
	GH      string
	NoFetch bool

	mu sync.Mutex // one network step at a time
	wg sync.WaitGroup
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) logf(f string, a ...any) {
	if s.Logf != nil {
		s.Logf("confchange: "+f, a...)
	}
}

func (s *Service) repo(project string) gitrepo.Repo { return gitrepo.Repo{Dir: project, Git: s.Git} }

// git runs a hardened git call with its own index file (or none) and
// stdin, and returns trimmed stdout.
func (s *Service) git(ctx context.Context, project string, network bool, index string, stdin []byte, args ...string) (string, error) {
	r := s.repo(project)
	if err := r.Check(); err != nil {
		return "", Invalid("这个项目不是 git 仓库（或者 .git 不是普通文件夹），没法写回。")
	}
	idx := gitrepo.NoIndex
	if index != "" {
		idx = "GIT_INDEX_FILE=" + index
	}
	timeout := 20 * time.Second
	if network {
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := r.Command(ctx, network, []string{idx}, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", args[0], err, cut(strings.TrimSpace(errb.String()), 300))
	}
	return strings.TrimSpace(out.String()), nil
}

// gitRaw is git with stdout untrimmed (file content).
func (s *Service) blob(ctx context.Context, project, rev, rel string) (string, bool, error) {
	r := s.repo(project)
	if err := r.Check(); err != nil {
		return "", false, Invalid("这个项目不是 git 仓库（或者 .git 不是普通文件夹），没法写回。")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := r.Command(ctx, false, []string{gitrepo.NoIndex}, "cat-file", "-e", rev+":"+rel).Run(); err != nil {
		return "", false, nil
	}
	out, err := r.Command(ctx, false, []string{gitrepo.NoIndex}, "cat-file", "blob", rev+":"+rel).Output()
	if err != nil {
		return "", false, fmt.Errorf("git cat-file: %w", err)
	}
	return string(out), true, nil
}

// Main is the project's main branch: its name and commit, from origin when
// there is one (fetched first when fetch is set; a fetch that fails falls
// back to what is there).
func (s *Service) Main(ctx context.Context, project string, fetch bool) (name, commit string, err error) {
	if fetch {
		for _, n := range []string{"main", "master"} {
			if _, err := s.git(ctx, project, false, "", nil, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+n); err == nil {
				if _, err := s.git(ctx, project, true, "", nil, "fetch", "--no-tags", "--quiet", "origin", "refs/heads/"+n+":refs/remotes/origin/"+n); err != nil {
					s.logf("fetch %s: %v", project, err)
				}
				break
			}
		}
	}
	for _, ref := range []string{"refs/remotes/origin/main", "refs/remotes/origin/master", "refs/heads/main", "refs/heads/master"} {
		c, err := s.git(ctx, project, false, "", nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
		if err == nil && len(c) == 40 {
			return path.Base(ref), c, nil
		}
		var bad Invalid
		if errors.As(err, &bad) {
			return "", "", err
		}
	}
	return "", "", Invalid("这个项目里找不到 main（或 master）分支。")
}

// MainText is rel on the project's main branch (no fetch).
func (s *Service) MainText(ctx context.Context, project, rel string) (text string, exists bool, err error) {
	_, c, err := s.Main(ctx, project, false)
	if err != nil {
		return "", false, err
	}
	return s.blob(ctx, project, c, rel)
}

// Input is what the owner asked for.
type Input struct {
	TeamID  int64
	Project string
	Path    string
	Kind    string // file, rules
	Text    string
	Remove  bool
	// Hash: the main text the owner edited (Hash of it); "" skips the check.
	Hash    string
	Request string
	Channel string
}

// Hash is what Input.Hash compares.
func Hash(text string, exists bool) string {
	if !exists {
		return "none"
	}
	return fmt.Sprintf("%x", sha([]byte(text)))[:16]
}

var requestRE = regexp.MustCompile(`^[A-Za-z0-9_:-]{4,80}$`)

// Propose commits in.Text as in.Path on top of main into a new branch and
// checks it, then waits for the owner or goes on, by the team's gate.
func (s *Service) Propose(ctx context.Context, in Input) (Change, error) {
	if !requestRE.MatchString(in.Request) {
		return Change{}, Invalid("请求无效，请刷新页面后重试。")
	}
	if c, err := s.byRequest(ctx, in.Request); err == nil {
		return c, nil
	}
	if !Allowed(in.Path) {
		return Change{}, Invalid("这个文件不能从这里写回项目。")
	}
	if in.Kind != "file" && in.Kind != "rules" {
		in.Kind = "file"
	}
	if len(in.Text) > MaxText || !utf8.ValidString(in.Text) {
		return Change{}, Invalid("内容太长了，或者里面有无法识别的字符。")
	}
	if !in.Remove && (strings.HasSuffix(in.Path, ".json") || strings.HasSuffix(in.Path, ".kiro.hook")) && !json.Valid([]byte(in.Text)) {
		return Change{}, Invalid("这个文件要是合法的 JSON，请检查括号、引号和逗号。")
	}
	var teamName, project string
	if err := s.DB.QueryRowContext(ctx, "SELECT name,project FROM ai_team WHERE id=?", in.TeamID).Scan(&teamName, &project); err != nil {
		return Change{}, Invalid("这个团队不在了，刷新一下再试。")
	}
	if filepath.Clean(project) != filepath.Clean(in.Project) {
		return Change{}, Invalid("这个文件不在这个团队的项目里。")
	}
	project = filepath.Clean(project)
	baseName, base, err := s.Main(ctx, project, !s.NoFetch)
	if err != nil {
		return Change{}, err
	}
	old, existed, err := s.blob(ctx, project, base, in.Path)
	if err != nil {
		return Change{}, err
	}
	if in.Hash != "" && Hash(old, existed) != in.Hash {
		return Change{}, ErrChanged
	}
	if in.Remove && !existed {
		return Change{}, Invalid(baseName + " 上没有这个文件，不用删。")
	}
	if !in.Remove && existed && old == in.Text {
		return Change{}, Invalid("和 " + baseName + " 上的一样，不用改。")
	}
	now := s.now().UnixMilli()
	r, err := s.DB.ExecContext(ctx, `INSERT INTO config_change(team_id,project,path,kind,text,remove,old_text,existed,base,base_name,state,channel,request,created_at,updated_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,'preparing',?,?,?,?)`, in.TeamID, project, in.Path, in.Kind, in.Text, in.Remove, old, existed, base, baseName, in.Channel, in.Request, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			if c, err := s.byRequest(ctx, in.Request); err == nil {
				return c, nil
			}
			return Change{}, Invalid("这个文件已经有一件改动在路上了，等它合进去或者处理掉再改。")
		}
		return Change{}, err
	}
	id, _ := r.LastInsertId()
	branch := fmt.Sprintf("agentrelay/config-%d", id)
	commit, err := s.commit(ctx, project, base, in, id)
	if err == nil {
		_, err = s.git(ctx, project, false, "", nil, "update-ref", "refs/heads/"+branch, commit, strings.Repeat("0", 40))
	}
	if err != nil {
		s.logf("C-%d: %v", id, err)
		why := "没能在本机提交：" + cut(err.Error(), 200)
		var bad Invalid
		if errors.As(err, &bad) {
			why = string(bad)
		}
		s.set(ctx, id, Failed, "problem=?", why)
		c, _ := s.Get(ctx, id)
		return c, nil
	}
	g, err := team.GatesOf(ctx, s.DB, in.TeamID)
	if err != nil {
		return Change{}, err
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE config_change SET state='waiting',branch=?,commit_sha=?,updated_at=? WHERE id=?", branch, commit, s.now().UnixMilli(), id); err != nil {
		return Change{}, err
	}
	if !g.Release {
		if _, err := s.DB.ExecContext(ctx, "UPDATE config_change SET state='merging',auto=1,channel='auto',updated_at=? WHERE id=? AND state='waiting'", s.now().UnixMilli(), id); err != nil {
			return Change{}, err
		}
		s.goMerge(id)
	} else {
		s.tell(ctx, id)
	}
	return s.Get(ctx, id)
}

// commit makes the commit: base's tree with in.Path replaced.
func (s *Service) commit(ctx context.Context, project, base string, in Input, id int64) (string, error) {
	tmp, err := os.MkdirTemp("", "agentrelay-conf-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	index := filepath.Join(tmp, "index")
	if _, err := s.git(ctx, project, false, index, nil, "read-tree", base); err != nil {
		return "", err
	}
	if in.Remove {
		if _, err := s.git(ctx, project, false, index, nil, "update-index", "--force-remove", "--", in.Path); err != nil {
			return "", err
		}
	} else {
		blob, err := s.git(ctx, project, false, "", []byte(in.Text), "hash-object", "-w", "--stdin")
		if err != nil {
			return "", err
		}
		if _, err := s.git(ctx, project, false, index, nil, "update-index", "--add", "--cacheinfo", "100644,"+blob+","+in.Path); err != nil {
			return "", err
		}
	}
	tree, err := s.git(ctx, project, false, index, nil, "write-tree")
	if err != nil {
		return "", err
	}
	what := "改 " + in.Path
	if in.Remove {
		what = "删掉 " + in.Path
	} else if in.Kind == "rules" {
		what = "团队规矩写进 " + in.Path
	}
	msg := fmt.Sprintf("配置：%s\n\n用户在 AgentRelay 配置页定的（%s）。AgentRelay 在本机提交，只动这一个文件。\n", what, Code(id))
	c, err := s.git(ctx, project, false, "", []byte(msg), "commit-tree", tree, "-p", base)
	if err != nil {
		if strings.Contains(err.Error(), "identity") || strings.Contains(err.Error(), "user.email") {
			return "", Invalid("git 不知道提交人是谁：请在终端里设好 git config --global user.name 和 user.email 再试。")
		}
		return "", err
	}
	return c, s.check(ctx, project, base, c, in, filepath.Join(tmp, "check-index"))
}

// check: the commit's only change against base is in.Path, and it holds
// exactly in.Text (or is gone).
func (s *Service) check(ctx context.Context, project, base, commit string, in Input, index string) error {
	names, err := s.git(ctx, project, false, index, nil, "diff-tree", "--no-commit-id", "--name-only", "-r", "-z", base, commit)
	if err != nil {
		return err
	}
	got := strings.Split(strings.Trim(names, "\x00"), "\x00")
	if len(got) != 1 || got[0] != in.Path {
		return Invalid(fmt.Sprintf("核对没过：提交改了 %d 个文件，应该只改 %s。没有合进 main。", len(got), in.Path))
	}
	text, exists, err := s.blob(ctx, project, commit, in.Path)
	if err != nil {
		return err
	}
	if in.Remove != !exists || (!in.Remove && text != in.Text) {
		return Invalid("核对没过：提交里的内容和你写的不一致。没有合进 main。")
	}
	return nil
}

// Decide is the owner's 批准合进 main (ok) or 不要 on a waiting change.
func (s *Service) Decide(ctx context.Context, id int64, ok bool, channel string) (Change, string, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return c, "找不到这件配置改动了。", nil
	}
	if c.State != Waiting {
		return c, alreadyWords(c), nil
	}
	if !ok {
		r, err := s.DB.ExecContext(ctx, "UPDATE config_change SET state='rejected',channel=?,updated_at=? WHERE id=? AND state='waiting'", channel, s.now().UnixMilli(), id)
		if err != nil {
			return c, "", err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			c, _ = s.Get(ctx, id)
			return c, alreadyWords(c), nil
		}
		if _, err := s.git(ctx, c.Project, false, "", nil, "update-ref", "-d", "refs/heads/"+c.Branch, c.Commit); err != nil {
			s.logf("%s: delete branch: %v", c.Code, err)
		}
		c, _ = s.Get(ctx, id)
		return c, "好，" + c.Code + " 不要了，" + c.Shown + " 不改，本地分支也删了。", nil
	}
	r, err := s.DB.ExecContext(ctx, "UPDATE config_change SET state='merging',channel=?,updated_at=? WHERE id=? AND state='waiting'", channel, s.now().UnixMilli(), id)
	if err != nil {
		return c, "", err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		c, _ = s.Get(ctx, id)
		return c, alreadyWords(c), nil
	}
	s.goMerge(id)
	c, _ = s.Get(ctx, id)
	return c, "批准了，" + c.Code + " 正在推分支、开 PR、合进 " + c.BaseName + "，合好了告诉你。只合进 " + c.BaseName + "，不打包、不部署。", nil
}

func alreadyWords(c Change) string {
	switch c.State {
	case Merging:
		return c.Code + " 已经在合并了。"
	case Merged:
		return c.Code + " 已经合进 " + c.BaseName + " 了。"
	case Rejected:
		return c.Code + " 你已经选了不要。"
	case Failed:
		return c.Code + " 没合进去：" + c.Problem
	}
	return c.Code + " 已经处理过了。"
}

// Redo commits a failed change's content again on the latest main.
func (s *Service) Redo(ctx context.Context, id int64, channel string) (Change, string, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return c, "找不到这件配置改动了。", nil
	}
	if c.State != Failed {
		return c, alreadyWords(c), nil
	}
	n, err := s.Propose(ctx, Input{TeamID: c.TeamID, Project: c.Project, Path: c.Path, Kind: c.Kind, Text: c.text, Remove: c.Remove, Request: fmt.Sprintf("redo-%d", id), Channel: channel})
	return s.after(n, err, "按最新的 "+c.BaseName+" 重做了")
}

// Undo puts a merged change's file back as it was before.
func (s *Service) Undo(ctx context.Context, id int64, channel string) (Change, string, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return c, "找不到这件配置改动了。", nil
	}
	if c.State != Merged {
		return c, "只有合进去了的才能撤回。", nil
	}
	n, err := s.Propose(ctx, Input{TeamID: c.TeamID, Project: c.Project, Path: c.Path, Kind: c.Kind, Text: c.old, Remove: !c.Existed, Request: fmt.Sprintf("undo-%d", id), Channel: channel})
	return s.after(n, err, "撤回 "+c.Code)
}

func (s *Service) after(n Change, err error, what string) (Change, string, error) {
	var bad Invalid
	if errors.As(err, &bad) {
		return n, "没能" + what + "：" + string(bad), nil
	}
	if err != nil {
		return n, "", err
	}
	switch n.State {
	case Failed:
		return n, "没能" + what + "：" + n.Problem, nil
	case Waiting:
		return n, what + "：" + n.Code + " 已提交到新分支，等你批准合进 " + n.BaseName + "。", nil
	}
	return n, what + "：" + n.Code + " 正在推分支、开 PR、合进 " + n.BaseName + "。", nil
}

func (s *Service) goMerge(id int64) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx := context.Background()
		s.merge(ctx, id)
		s.tell(ctx, id)
	}()
}

// Wait waits for the merges running (tests, shutdown).
func (s *Service) Wait() { s.wg.Wait() }

// Recover stops the merges a restart cut off: their outcome is unknown.
func (s *Service) Recover(ctx context.Context) {
	if _, err := s.DB.ExecContext(ctx, `UPDATE config_change SET state='failed',problem='AgentRelay 重启时这次合并还没做完，不知道做到哪了。请到 GitHub 上看看有没有这个分支和 PR，再决定重做还是不管。',updated_at=? WHERE state='merging'`, s.now().UnixMilli()); err != nil {
		s.logf("recover: %v", err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE config_change SET state='failed',problem='AgentRelay 重启时这次提交还没做完。',updated_at=? WHERE state='preparing'`, s.now().UnixMilli()); err != nil {
		s.logf("recover: %v", err)
	}
}

var ghRepoRE = regexp.MustCompile(`^(?:git@github\.com:|ssh://git@github\.com/|https://github\.com/)([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?/?$`)

func (s *Service) gh() string {
	if s.GH != "" {
		return s.GH
	}
	if s.LoginPath != nil {
		for _, dir := range filepath.SplitList(s.LoginPath()) {
			if !filepath.IsAbs(dir) {
				continue
			}
			p := filepath.Join(dir, "gh")
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
				return p
			}
		}
	}
	for _, p := range []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"} {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

func (s *Service) runGH(ctx context.Context, project string, args ...string) (string, error) {
	gh := s.gh()
	if gh == "" {
		return "", Invalid("这台 Mac 上找不到 gh（GitHub 命令行），没法开 PR。装好 gh 并 gh auth login 后点「重做」。")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, gh, args...)
	cmd.Dir = project
	pathEnv := "/usr/bin:/bin:/usr/sbin:/sbin"
	if s.LoginPath != nil && s.LoginPath() != "" {
		pathEnv = s.LoginPath()
	}
	env := []string{"PATH=" + pathEnv, "HOME=" + os.Getenv("HOME"), "USER=" + os.Getenv("USER"), "TMPDIR=" + os.TempDir(), "LANG=en_US.UTF-8",
		"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1", "GIT_TERMINAL_PROMPT=0"}
	if s.Proxy != nil {
		env = append(env, s.Proxy()...)
	}
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := cut(strings.TrimSpace(errb.String()), 300)
		if ctx.Err() != nil {
			msg = "超过 90 秒没有回复（GitHub 连不上？看看代理开着没有）"
		}
		return "", fmt.Errorf("gh %s %s: %s", args[0], args[1], msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// merge pushes the branch, opens the pull request and merges it.
func (s *Service) merge(ctx context.Context, id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.Get(ctx, id)
	if err != nil || c.State != Merging {
		return
	}
	fail := func(step string, err error) {
		why := step + "：" + cut(err.Error(), 300)
		var bad Invalid
		if errors.As(err, &bad) {
			why = string(bad)
		}
		s.logf("%s: %s", c.Code, why)
		s.set(ctx, id, Failed, "problem=?", why)
	}
	url, err := s.git(ctx, c.Project, false, "", nil, "remote", "get-url", "origin")
	if err != nil {
		fail("找不到 origin", Invalid("这个项目没有 origin 远端，没法推分支。分支 "+c.Branch+" 留在本机。"))
		return
	}
	m := ghRepoRE.FindStringSubmatch(url)
	if m == nil {
		fail("origin", Invalid("origin 不是 GitHub 上的仓库，没法开 PR。分支 "+c.Branch+" 留在本机，可以自己合。"))
		return
	}
	repo := m[1]
	if c.PR == "" {
		push := func() error {
			_, err := s.git(ctx, c.Project, true, "", nil, "push", "--porcelain", "--no-verify", "origin", c.Commit+":refs/heads/"+c.Branch)
			return err
		}
		if err := push(); err != nil {
			s.logf("%s: push: %v; again in 10s", c.Code, err)
			time.Sleep(10 * time.Second)
			if err := push(); err != nil {
				fail("推分支没成功", err)
				return
			}
		}
		title := "配置：" + map[bool]string{true: "删掉 ", false: "改 "}[c.Remove] + c.Path
		if c.Kind == "rules" {
			title = "配置：团队规矩写进 " + c.Path
		}
		how := "用户批准的"
		if c.Auto {
			how = "团队的「合进 main 前问我」关着，AgentRelay 自动合并"
		}
		body := fmt.Sprintf("AgentRelay %s · 团队「%s」\n\n用户在 AgentRelay 配置页改的，AgentRelay 在本机提交，只动 `%s` 这一个文件，内容已核对一字不差。%s。", c.Code, c.Team, c.Path, how)
		out, err := s.runGH(ctx, c.Project, "pr", "create", "--repo", repo, "--base", c.BaseName, "--head", c.Branch, "--title", title, "--body", body)
		if err != nil {
			fail("开 PR 没成功", err)
			return
		}
		pr := lastLine(out)
		var num int
		fmt.Sscanf(path.Base(pr), "%d", &num)
		if _, err := s.DB.ExecContext(ctx, "UPDATE config_change SET pr_url=?,pr_number=?,updated_at=? WHERE id=?", pr, num, s.now().UnixMilli(), id); err != nil {
			s.logf("%s: %v", c.Code, err)
		}
		c.PR = pr
	}
	if _, err := s.runGH(ctx, c.Project, "pr", "merge", c.PR, "--repo", repo, "--merge"); err != nil {
		if strings.Contains(err.Error(), "not mergeable") || strings.Contains(err.Error(), "conflict") {
			err = Invalid(c.BaseName + " 上这个文件在提交之后又被改过，PR 有冲突，没有合进去。PR 留着：" + c.PR + "。可以按最新的 " + c.BaseName + " 重做。")
		}
		fail("PR 合并没成功（PR 留着："+c.PR+"）", err)
		return
	}
	merged := ""
	if out, err := s.runGH(ctx, c.Project, "pr", "view", c.PR, "--repo", repo, "--json", "mergeCommit", "--jq", ".mergeCommit.oid"); err == nil {
		merged = lastLine(out)
	}
	s.set(ctx, id, Merged, "merged_sha=?", merged)
	if _, err := s.git(ctx, c.Project, false, "", nil, "update-ref", "-d", "refs/heads/"+c.Branch, c.Commit); err != nil {
		s.logf("%s: delete local branch: %v", c.Code, err)
	}
	// The PR keeps the record; the branch on GitHub goes too, only when it
	// is still the commit pushed (a branch someone moved stays).
	if _, err := s.git(ctx, c.Project, true, "", nil, "push", "--porcelain", "--no-verify", "--force-with-lease=refs/heads/"+c.Branch+":"+c.Commit, "origin", ":refs/heads/"+c.Branch); err != nil {
		s.logf("%s: delete branch on origin: %v", c.Code, err)
	}
}

func (s *Service) set(ctx context.Context, id int64, state, col string, v any) {
	if _, err := s.DB.ExecContext(ctx, "UPDATE config_change SET state=?,"+col+",updated_at=? WHERE id=?", state, v, s.now().UnixMilli(), id); err != nil {
		s.logf("C-%d: %v", id, err)
	}
}

func (s *Service) tell(ctx context.Context, id int64) {
	if s.Notify == nil {
		return
	}
	if c, err := s.Get(ctx, id); err == nil && (c.State == Waiting || c.State == Merged || c.State == Failed) {
		s.Notify(ctx, c)
	}
}

const cols = `c.id,c.team_id,COALESCE(t.name,''),c.project,c.path,c.kind,c.text,c.remove,c.old_text,c.existed,c.base,c.base_name,c.branch,c.commit_sha,c.state,c.auto,c.channel,c.pr_url,c.pr_number,c.merged_sha,c.problem,c.created_at,c.updated_at`

func scan(rows interface{ Scan(...any) error }) (Change, error) {
	var c Change
	err := rows.Scan(&c.ID, &c.TeamID, &c.Team, &c.Project, &c.Path, &c.Kind, &c.text, &c.Remove, &c.old, &c.Existed, &c.Base, &c.BaseName, &c.Branch, &c.Commit, &c.State, &c.Auto, &c.Channel,
		&c.PR, &c.PRNumber, &c.MergedAt, &c.Problem, &c.At, &c.Updated)
	if err != nil {
		return c, err
	}
	c.Code = Code(c.ID)
	c.Shown = filepath.Join(filepath.Base(c.Project), c.Path)
	newText := c.text
	if c.Remove {
		newText = ""
	}
	c.Diff = Diff(c.old, newText)
	for _, l := range c.Diff {
		switch l.Op {
		case "+":
			c.Added++
		case "-":
			c.Removed++
		}
	}
	return c, nil
}

// Get is change id.
func (s *Service) Get(ctx context.Context, id int64) (Change, error) {
	return scan(s.DB.QueryRowContext(ctx, "SELECT "+cols+" FROM config_change c LEFT JOIN ai_team t ON t.id=c.team_id WHERE c.id=?", id))
}

// Text is what a change writes (rules banner, tests).
func (c Change) Text() string { return c.text }

func (s *Service) byRequest(ctx context.Context, req string) (Change, error) {
	return scan(s.DB.QueryRowContext(ctx, "SELECT "+cols+" FROM config_change c LEFT JOIN ai_team t ON t.id=c.team_id WHERE c.request=?", req))
}

// Recent are the open changes and those of the past week, newest first.
func (s *Service) Recent(ctx context.Context) ([]Change, error) {
	since := s.now().Add(-7 * 24 * time.Hour).UnixMilli()
	rows, err := s.DB.QueryContext(ctx, "SELECT "+cols+" FROM config_change c LEFT JOIN ai_team t ON t.id=c.team_id WHERE c.state IN ('preparing','waiting','merging') OR c.updated_at>=? ORDER BY c.id DESC LIMIT 50", since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Change{}
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(s)
}

func cut(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}
