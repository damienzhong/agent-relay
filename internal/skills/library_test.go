package skills

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/store"
)

func put(t *testing.T, base string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const skillText = "---\nname: x\ndescription: \"does x\"\n---\nbody"

// demoPlugin has everything a plugin can: skills (one for the owner to
// name), shared files, agents, a command, and parts that are not loaded.
func demoPlugin() map[string]string {
	return map[string]string{
		".claude-plugin/plugin.json": `{"name":"demo","version":"1.2.0","description":"a demo","mcpServers":{"m":{"command":"x"}}}`,
		"skills/plan/SKILL.md":       "---\nname: plan\ndescription: plans\ndisable-model-invocation: true\n---\nread ../../docs/how.md",
		"skills/check/SKILL.md":      skillText,
		"skills/notes.txt":           "not a skill",
		"docs/how.md":                "how",
		"agents/helper.md":           "---\nname: helper\ndescription: helps\n---\nhi",
		"agents/README.md":           "about",
		"commands/go.md":             "---\ndescription: goes\n---\ngo",
		"hooks/hooks.json":           "{}",
	}
}

func itemNames(list []PluginItem) string {
	var out []string
	for _, k := range list {
		out = append(out, k.Name)
	}
	return strings.Join(out, ",")
}

// 一个插件：skill、子助手、命令都认得，点名才用的标出来，不加载的说明；链接出去的不要。
func TestReadPlugin(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, demoPlugin())
	put(t, dir+"-out", map[string]string{"SKILL.md": skillText})
	os.Symlink(dir+"-out", filepath.Join(dir, "skills", "leak"))
	p, err := readPlugin(dir, "")
	if err != nil || p.Name != "demo" || p.Version != "1.2.0" || itemNames(p.Skills) != "check,plan" || itemNames(p.Agents) != "helper" ||
		itemNames(p.Commands) != "go" || strings.Join(p.Left, ",") != "hooks,MCP" || p.Skills[0].Manual || !p.Skills[1].Manual || p.Skills[0].Note != "does x" {
		t.Fatalf("%+v %v", p, err)
	}
	// Manifest paths, one or several, inside the plugin only.
	dir = t.TempDir()
	put(t, dir, map[string]string{"plugin.json": `{"name":"我的 Tools!","skills":["./extra/one","../up"],"agents":"./people/a.md"}`,
		"extra/one/SKILL.md": skillText, "people/a.md": "hi"})
	if p, err = readPlugin(dir, ""); err != nil || p.Name != "Tools" || itemNames(p.Skills) != "one" || itemNames(p.Agents) != "a" {
		t.Fatalf("%+v %v", p, err)
	}
	// No manifest: a repository of skills, wherever they are; and one skill.
	dir = t.TempDir()
	put(t, dir, map[string]string{"eng/tdd/SKILL.md": skillText, "eng/tdd/deep/SKILL.md": skillText, ".claude/skills/own/SKILL.md": skillText,
		"node_modules/x/SKILL.md": skillText, ".git/x/SKILL.md": skillText, "a/b/c/d/e/f/SKILL.md": skillText})
	if p, _ = readPlugin(dir, "acme-kit"); p.Name != "acme-kit" || itemNames(p.Skills) != "own,tdd" {
		t.Fatalf("%+v", p)
	}
	dir = t.TempDir()
	put(t, dir, map[string]string{"SKILL.md": strings.Replace(skillText, "name: x", "name: solo", 1)})
	if p, _ = readPlugin(dir, "acme-kit"); itemNames(p.Skills) != "solo" {
		t.Fatalf("%+v", p)
	}
}

func TestParseSource(t *testing.T) {
	for in, want := range map[string]remote{
		"cursor/plugins":                            {URL: "https://github.com/cursor/plugins.git"},
		" https://github.com/a/b/ ":                 {URL: "https://github.com/a/b.git"},
		"github.com/a/b.git":                        {URL: "https://github.com/a/b.git"},
		"git@github.com:a/b.git":                    {URL: "https://github.com/a/b.git"},
		"https://github.com/a/b/tree/main/x/y":      {URL: "https://github.com/a/b.git", Ref: "main", Path: "x/y"},
		"https://github.com/a/b/blob/v1/x/SKILL.md": {URL: "https://github.com/a/b.git", Ref: "v1", Path: "x"},
		"https://git.example.com/team/kit.git":      {URL: "https://git.example.com/team/kit.git"},
		"":                                          {}, "just-a-name": {}, "http://github.com/a/b": {}, "file:///etc": {}, "/etc": {}, "--upload-pack=x/y": {},
		"https://me:secret@github.com/a/b": {}, "ext::sh -c x": {}, "https://github.com/a": {},
		"https://github.com/a/b/tree/--x/y": {}, "https://github.com/a/b/tree/main/../../x": {},
	} {
		got, err := parseSource(in)
		if got != want || (err != nil) != (want == remote{}) {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
}

// repo makes a git repository of files and a library whose downloads of
// https://github.com/<name> come from it.
type hub struct {
	t   *testing.T
	dir string
	*Library
}

func newHub(t *testing.T) *hub {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	h := &hub{t: t, dir: filepath.Join(base, "hub"), Library: &Library{Home: filepath.Join(base, "home"), Tmp: base, Logf: t.Logf}}
	h.Args = []string{"-c", "protocol.file.allow=always", "-c", "url.file://" + h.dir + "/.insteadOf=https://github.com/"}
	os.MkdirAll(h.Home, 0o755)
	return h
}

func (h *hub) push(name string, files map[string]string) string {
	h.t.Helper()
	dir := filepath.Join(h.dir, name+".git")
	os.MkdirAll(dir, 0o755)
	put(h.t, dir, files)
	var out []byte
	for _, a := range [][]string{{"init", "-q"}, {"config", "uploadpack.allowAnySHA1InWant", "true"}, {"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "x"}, {"rev-parse", "HEAD"}} {
		cmd := exec.Command("/usr/bin/git", a...)
		cmd.Dir = dir
		var err error
		if out, err = cmd.CombinedOutput(); err != nil {
			h.t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	return strings.TrimSpace(string(out))
}

// 从市场里看、添加、更新、移除：整包留下，默认关着；别的仓库里的插件按它写的版本取。
func TestLibrary(t *testing.T) {
	ctx := context.Background()
	h := newHub(t)
	sha := h.push("other/kit", map[string]string{"in/skills/far/SKILL.md": skillText})
	market := map[string]string{".claude-plugin/marketplace.json": `{"name":"m","plugins":[
		{"name":"demo","source":"./packs/demo"},
		{"name":"kit","description":"elsewhere","source":{"source":"git-subdir","url":"https://github.com/other/kit.git","path":"in","sha":"` + sha + `"}},
		{"name":"lsp","source":"./packs/lsp"}, {"name":"out","source":"../../x"},
		{"name":"cmd","source":{"source":"command","command":"rm -rf /"}}]}`,
		"packs/lsp/.lsp.json":             "{}",
		".cursor-plugin/marketplace.json": `{"metadata":{"pluginRoot":"packs"},"plugins":[{"name":"demo","source":"./packs/lsp"},{"name":"more","source":"more"}]}`,
		"packs/more/SKILL.md":             skillText}
	for f, text := range demoPlugin() {
		market["packs/demo/"+f] = text
	}
	h.push("acme/market", market)

	l, err := h.Look(ctx, "acme/market")
	if err != nil || len(l.Items) != 6 {
		t.Fatalf("%+v %v", l, err)
	}
	for i, want := range []struct {
		skills, agents int
		elsewhere, bad bool
	}{{2, 1, false, false}, {0, 0, true, false}, {1, 0, false, false}, {0, 0, false, true}, {0, 0, false, true}, {0, 0, false, true}} {
		if f := l.Items[i]; f.Skills != want.skills || f.Agents != want.agents || f.Elsewhere != want.elsewhere || (f.Bad != "") != want.bad {
			t.Errorf("%+v, want %+v", f, want)
		}
	}
	for _, n := range []string{"demo", "kit"} {
		if got, err := h.Add(ctx, "acme/market", n); err != nil || got != n {
			t.Fatalf("add %s: %q %v", n, got, err)
		}
	}
	for _, n := range []string{"lsp", "out", "cmd", "nothing"} {
		var told Problem
		if _, err := h.Add(ctx, "acme/market", n); !errors.As(err, &told) {
			t.Errorf("add %s: %v", n, err)
		}
	}
	list := ScanPlugins(h.Home)
	if len(list) != 2 || list[0].Name != "demo" || list[0].From != "" || list[0].Source != "acme/market" || list[0].On["claude"] ||
		list[0].Path != "~/AgentRelay/plugins/demo/plugin" || itemNames(list[1].Skills) != "far" {
		t.Fatalf("%+v", list)
	}
	if _, err := os.Stat(filepath.Join(StoreDir(h.Home), "demo", "plugin", "docs", "how.md")); err != nil {
		t.Error("the shared files were left behind")
	}

	if changed, err := h.Update(ctx, "demo"); err != nil || changed {
		t.Errorf("same: %v %v", changed, err)
	}
	h.push("acme/market", map[string]string{"packs/demo/skills/more/SKILL.md": skillText})
	if changed, err := h.Update(ctx, "demo"); err != nil || !changed || itemNames(ScanPlugins(h.Home)[0].Skills) != "check,more,plan" {
		t.Errorf("newer: %v %v", changed, err)
	}
	for _, n := range []string{"", "..", ".new-x", "nothing", "a/b"} {
		if err := h.Remove(n); err == nil {
			t.Errorf("removed %q", n)
		}
	}
	if err := h.Remove("demo"); err != nil || len(ScanPlugins(h.Home)) != 1 {
		t.Errorf("remove: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(StoreDir(h.Home), ".*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}

	// A repository without a list is one plugin; a folder of it too.
	h.push("acme/kit", map[string]string{"one/SKILL.md": skillText, "two/SKILL.md": skillText})
	if l, err = h.Look(ctx, "acme/kit"); err != nil || len(l.Items) != 1 || l.Items[0].Name != "acme-kit" || l.Items[0].Skills != 2 {
		t.Errorf("%+v %v", l, err)
	}
	branch, _ := exec.Command("/usr/bin/git", "-C", filepath.Join(h.dir, "acme/kit.git"), "branch", "--show-current").Output()
	if l, err = h.Look(ctx, "https://github.com/acme/kit/tree/"+strings.TrimSpace(string(branch))+"/two"); err != nil || l.Items[0].Name != "two" || l.Items[0].Skills != 1 {
		t.Errorf("%+v %v", l, err)
	}
	for _, s := range []string{"acme/none", "acme/kit/tree", "https://github.com/acme/kit/tree/nobranch/x"} {
		var told Problem
		if _, err := h.Look(ctx, s); !errors.As(err, &told) {
			t.Errorf("%s: %v", s, err)
		}
	}
}

// 仓库里的链接：指向仓库里的换成内容，指到外面的整个不要。
func TestLibraryLinks(t *testing.T) {
	h := newHub(t)
	put(t, h.dir, map[string]string{"secret": "key"})
	dir := filepath.Join(h.dir, "acme", "links.git")
	put(t, dir, map[string]string{"good/SKILL.md": skillText, "shared/a.md": "a", ".claude-plugin/marketplace.json": `{"plugins":[{"name":"good","source":"./good"},{"name":"bad","source":"./bad"}]}`, "bad/SKILL.md": skillText})
	os.Symlink("../shared/a.md", filepath.Join(dir, "good", "a.md"))
	os.Symlink(filepath.Join(h.dir, "secret"), filepath.Join(dir, "bad", "s"))
	h.push("acme/links", nil)
	if _, err := h.Add(context.Background(), "acme/links", "good"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(filepath.Join(StoreDir(h.Home), "good", "plugin", "a.md")); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("%v %v", fi, err)
	}
	if _, err := h.Add(context.Background(), "acme/links", "bad"); err == nil || !strings.Contains(err.Error(), "仓库外面") {
		t.Errorf("bad: %v", err)
	}
	if _, err := os.Stat(filepath.Join(StoreDir(h.Home), "bad")); err == nil {
		t.Error("bad was kept")
	}
}

// 已装在 Claude Code、Codex 里的直接列出来，同名的以这里添加的为准；开关、点名和给每次运行的都对。
func TestInstalledPlugins(t *testing.T) {
	ctx := context.Background()
	h := newHub(t)
	home := h.Home
	at := filepath.Join(home, ".claude/plugins/cache/m/demo/1.2.0")
	put(t, at, demoPlugin())
	put(t, home, map[string]string{
		".claude/plugins/installed_plugins.json":             `{"version":2,"plugins":{"demo@m":[{"scope":"user","installPath":"` + at + `"}],"gone@m":[{"scope":"user","installPath":"/nowhere"}]}}`,
		".codex/plugins/cache/oai/pdf/1/skills/pdf/SKILL.md": skillText,
		".codex/plugins/cache/oai/tool/1/.mcp.json":          "{}",
		".claude/plugins/known_marketplaces.json":            `{"m":{"source":{"source":"github","repo":"acme/market"},"installLocation":"` + filepath.Join(home, "clone") + `"},"bad":{"source":{"source":"directory","path":"/x"},"installLocation":"/x"}}`,
		"clone/.claude-plugin/marketplace.json":              `{"plugins":[{"name":"near","source":"./near"}]}`,
		"clone/near/SKILL.md":                                skillText,
	})
	db, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	list, err := LoadPlugins(ctx, db, home)
	if err != nil || len(list) != 2 || list[0].From != "claude" || list[0].Source != "m" || list[1].Name != "pdf" || list[1].From != "codex" {
		t.Fatalf("%+v %v", list, err)
	}
	if Named(ctx, db, home, nil, "/plan") {
		t.Error("a skill of a plugin that is off is named")
	}
	if err := SetPlugins(ctx, db, []string{"demo"}, "claude", true, h.now()); err != nil {
		t.Fatal(err)
	}
	for w, want := range map[string]bool{"/plan": true, "/Demo:Plan": true, "/go": true, "/other:plan": false, "/pdf": false, "/help": false} {
		if Named(ctx, db, home, nil, w) != want {
			t.Errorf("%s named: %v", w, !want)
		}
	}
	set, err := ForRun(ctx, db, home, t.TempDir(), t.TempDir(), "claude")
	if err != nil || len(set.Plugins) != 1 || set.Plugins[0].Root == "" || len(set.Plugins[0].Skills) != 2 || !set.Any() || len(set.On) != 0 {
		t.Fatalf("%+v %v", set, err)
	}
	if p := set.NamedPrompt(false); !strings.Contains(p, "插件 demo：plan，在 "+set.Plugins[0].Root+"/skills/<名字>/SKILL.md") || strings.Contains(p, "check") {
		t.Errorf("prompt %s", p)
	}
	if p := set.NamedPrompt(true); !strings.Contains(p, "check（") || !strings.Contains(p, "plan，在") {
		t.Errorf("prompt %s", p)
	}
	if set, _ = ForRun(ctx, db, home, t.TempDir(), t.TempDir(), "codex"); set.Any() || set.NamedPrompt(true)+set.AgentsPrompt() != "" {
		t.Errorf("codex got %+v", set)
	}
	// The files of a marketplace Claude Code has are used without a download.
	if m := h.Markets(); len(m) != 1 || m[0].Source != "acme/market" {
		t.Fatalf("markets %+v", m)
	}
	if l, err := h.Look(ctx, "acme/market"); err != nil || len(l.Items) != 1 || l.Items[0].Name != "near" {
		t.Errorf("%+v %v", l, err)
	}
}
