package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixture is a synthetic machine laid out under t.TempDir(). On macOS the
// temp dir is under /var, a symlink to /private/var, so every lookup also
// exercises symlink resolution.
type fixture struct {
	root, home, appData, ws, wt, other, tmp, cache string
	env                                            Env
	p                                              *Policy
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{root: root, home: root + "/home"}
	f.appData = f.home + "/Library/Application Support/AgentRelay"
	f.ws = f.home + "/project/app"
	f.wt = f.appData + "/worktrees/7"
	f.other = f.appData + "/worktrees/8"
	f.tmp = root + "/tmp"
	f.cache = f.home + "/Library/Caches/go-build"
	for _, d := range []string{
		f.home + "/.ssh", f.home + "/.aws/sso/cache", f.home + "/.codex", f.home + "/.config/gh",
		f.ws + "/.git/worktrees/7", f.wt + "/.kiro/agents", f.wt + "/internal", f.other + "/.kiro/agents",
		f.tmp, f.cache, root + "/Applications/AgentRelay.app/Contents/MacOS",
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{f.home + "/.ssh/id_rsa", f.wt + "/main.go", f.appData + "/agentrelay.db"} {
		if err := os.WriteFile(file, []byte("synthetic\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.env = Env{
		Home:          f.home,
		AppDataDir:    f.appData,
		AppBundle:     root + "/Applications/AgentRelay.app",
		Workspace:     f.ws,
		DefaultBranch: "main",
		Worktree:      f.wt,
		CacheDirs:     []string{f.cache, f.home + "/go/pkg/mod"},
		TempDir:       f.tmp,
	}
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.p = p
	return f
}

// expand replaces placeholders in a test string: {home} {ws} {wt} {other}
// {tmp} {cache} {app} {bundle}.
func (f *fixture) expand(s string) string {
	return strings.NewReplacer(
		"{home}", f.home, "{ws}", f.ws, "{wt}", f.wt, "{other}", f.other, "{tmp}", f.tmp,
		"{cache}", f.cache, "{app}", f.appData, "{bundle}", f.env.AppBundle,
	).Replace(s)
}

// tc is one table-driven case. cwd defaults to the worktree.
type tc struct {
	name string
	kind Kind
	in   string // command, or one path (placeholders expanded)
	cwd  string
	raw  string
	want Level
	rule string // optional: expected rule ID
}

func (f *fixture) action(c tc) Action {
	a := Action{Executor: "test", Kind: c.kind, Cwd: f.expand(c.cwd), RawTool: c.raw}
	if a.Cwd == "" {
		a.Cwd = f.wt
	}
	switch c.kind {
	case KindCommand:
		a.Command = f.expand(c.in)
	case KindTool:
	default:
		if c.in != "" {
			a.Paths = []string{f.expand(c.in)}
		}
	}
	return a
}

func run(t *testing.T, f *fixture, cases []tc) {
	t.Helper()
	for _, c := range cases {
		if c.kind == "" {
			c.kind = KindCommand
		}
		got := f.p.Decide(f.action(c))
		if got.Level != c.want || (c.rule != "" && got.Rule != c.rule) {
			t.Errorf("%s: %s %q => %v %s (%s), want %v %s", c.name, c.kind, c.in, got.Level, got.Rule, got.Target, c.want, c.rule)
		}
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
