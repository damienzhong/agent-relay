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
//
// Task 7 is the task being graded, working directly in its workspace ws;
// task 8 is another task (only its inbox exists).
type fixture struct {
	root, home, appData, ws, tmp, cache string
	otherWS, inbox, otherInbox          string
	userCache                           string
	env                                 Env
	p                                   *Policy
}

func newFixture(t *testing.T) *fixture { return newKindFixture(t, WorkspaceGit) }

func newPlainFixture(t *testing.T) *fixture { return newKindFixture(t, WorkspacePlain) }

func newKindFixture(t *testing.T, kind WorkspaceKind) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{root: root, home: root + "/home"}
	f.appData = f.home + "/Library/Application Support/AgentRelay"
	f.ws = f.home + "/project/app"
	f.otherWS = f.home + "/project/lib"
	f.inbox = f.appData + "/inbox/7"
	f.otherInbox = f.appData + "/inbox/8"
	f.cache = f.appData + "/cache"
	f.userCache = f.home + "/Library/Caches/go-build"
	f.tmp = root + "/tmp"
	dirs := []string{
		f.home + "/.ssh", f.home + "/.aws/sso/cache", f.home + "/.codex", f.home + "/.config/gh",
		f.ws + "/.kiro/agents", f.ws + "/internal", f.otherWS, f.inbox, f.otherInbox,
		f.cache, f.userCache, f.tmp, root + "/Applications/AgentRelay.app/Contents/MacOS",
	}
	if kind == WorkspaceGit {
		dirs = append(dirs, f.ws+"/.git/hooks", f.ws+"/.git/refs/heads")
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{f.home + "/.ssh/id_rsa", f.ws + "/main.go", f.appData + "/agentrelay.db", f.inbox + "/1-1-photo.png"} {
		if err := os.WriteFile(file, []byte("synthetic\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.env = Env{
		Home:            f.home,
		AppDataDir:      f.appData,
		AppBundle:       root + "/Applications/AgentRelay.app",
		TempDir:         f.tmp,
		CacheDir:        f.cache,
		WorkspaceKind:   kind,
		Workspace:       f.ws,
		OtherWorkspaces: []string{f.otherWS},
		Inbox:           f.inbox,
	}
	if kind == WorkspaceGit {
		f.env.DefaultBranch = "main"
	}
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.p = p
	return f
}

// expand replaces placeholders in a test string: {home} {ws} {tmp} {cache}
// {app} {bundle} {otherws} {inbox} {otherinbox} {usercache}.
func (f *fixture) expand(s string) string {
	return strings.NewReplacer(
		"{home}", f.home, "{ws}", f.ws, "{tmp}", f.tmp,
		"{cache}", f.cache, "{app}", f.appData, "{bundle}", f.env.AppBundle,
		"{otherws}", f.otherWS, "{inbox}", f.inbox, "{otherinbox}", f.otherInbox,
		"{usercache}", f.userCache,
	).Replace(s)
}

// tc is one table-driven case. cwd defaults to the task's workspace.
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
		a.Cwd = f.ws
	}
	switch c.kind {
	case KindCommand, KindStdin:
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
