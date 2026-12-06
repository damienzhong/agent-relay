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
// Task 7 is the task being graded; task 8 is another task. wt is task 7's
// copy (worktrees/7 for git, copies/7/files for plain) and other is task 8's.
type fixture struct {
	root, home, appData, ws, wt, other, tmp, cache    string
	otherWS, inbox, otherInbox, objects, otherObjects string
	base, putbacks, userCache                         string
	env                                               Env
	p                                                 *Policy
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
	if kind == WorkspaceGit {
		f.wt = f.appData + "/worktrees/7"
		f.other = f.appData + "/worktrees/8"
		f.objects = f.appData + "/objects/7"
	} else {
		f.wt = f.appData + "/copies/7/files"
		f.other = f.appData + "/copies/8/files"
		f.base = f.appData + "/copies/7/base"
		f.objects = f.appData + "/objects/7" // exists only as a path: plain tasks have none
	}
	f.otherObjects = f.appData + "/objects/8"
	f.inbox = f.appData + "/inbox/7"
	f.otherInbox = f.appData + "/inbox/8"
	f.putbacks = f.appData + "/putbacks"
	f.cache = f.appData + "/cache"
	f.userCache = f.home + "/Library/Caches/go-build"
	f.tmp = root + "/tmp"
	for _, d := range []string{
		f.home + "/.ssh", f.home + "/.aws/sso/cache", f.home + "/.codex", f.home + "/.config/gh",
		f.ws + "/.git/worktrees/7", f.wt + "/.kiro/agents", f.wt + "/internal", f.other + "/.kiro/agents",
		f.otherWS, f.inbox, f.otherInbox, f.objects + "/info", f.otherObjects, f.putbacks + "/3/before",
		f.cache, f.userCache, f.tmp, root + "/Applications/AgentRelay.app/Contents/MacOS",
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if f.base != "" {
		if err := os.MkdirAll(f.base, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{f.home + "/.ssh/id_rsa", f.wt + "/main.go", f.appData + "/agentrelay.db", f.inbox + "/1-1-photo.png"} {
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
		Copy:            f.wt,
		Inbox:           f.inbox,
		Base:            f.base,
		PutBacks:        f.putbacks,
	}
	if kind == WorkspaceGit {
		f.env.DefaultBranch = "main"
		f.env.Objects = f.objects
	}
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.p = p
	return f
}

// expand replaces placeholders in a test string: {home} {ws} {wt} {other}
// {tmp} {cache} {app} {bundle} {otherws} {inbox} {otherinbox} {objects}
// {otherobjects} {base} {putbacks} {usercache}.
func (f *fixture) expand(s string) string {
	return strings.NewReplacer(
		"{home}", f.home, "{ws}", f.ws, "{wt}", f.wt, "{other}", f.other, "{tmp}", f.tmp,
		"{cache}", f.cache, "{app}", f.appData, "{bundle}", f.env.AppBundle,
		"{otherws}", f.otherWS, "{inbox}", f.inbox, "{otherinbox}", f.otherInbox,
		"{objects}", f.objects, "{otherobjects}", f.otherObjects, "{base}", f.base,
		"{putbacks}", f.putbacks, "{usercache}", f.userCache,
	).Replace(s)
}

// tc is one table-driven case. cwd defaults to the task's copy.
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
