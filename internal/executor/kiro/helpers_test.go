package kiro

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
	"agentrelay/internal/guard/guardtest"
	"agentrelay/internal/policy"
)

// tenv is a synthetic task in a temp directory: the owner's home, the
// application data directory (with a space in its name) holding
// KIRO_HOME, the copy, inbox and objects, a temp dir, a repository .git,
// and a guard service whose Executable is the test binary.
type tenv struct {
	t                                        *testing.T
	root, home, appData, kiroHome, copy      string
	inbox, objects, tmp, gitDir, ws, outside string
	steering, skills, log                    string
	srv                                      *guard.Server
	exe                                      *Executor
	req                                      executor.Request
	kind                                     executor.WorkspaceKind
	judge                                    *guardtest.Judge
	mu                                       sync.Mutex
	steps                                    []string
	outputs                                  int
	started                                  int
}

func newEnv(t *testing.T, kind executor.WorkspaceKind) *tenv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &tenv{t: t, root: root, kind: kind}
	e.home = filepath.Join(root, "home")
	e.appData = filepath.Join(root, "app data")
	e.kiroHome = filepath.Join(e.appData, "kiro-home")
	e.inbox = filepath.Join(e.appData, "inbox", "1")
	e.tmp = filepath.Join(root, "tmp")
	e.ws = filepath.Join(root, "ws")
	e.outside = filepath.Join(root, "outside")
	e.steering = filepath.Join(root, "src", "steering")
	e.skills = filepath.Join(root, "src", "skills")
	e.log = filepath.Join(root, "fake.log")
	if kind == executor.WorkspaceGit {
		e.copy = filepath.Join(e.appData, "worktrees", "1")
		e.objects = filepath.Join(e.appData, "objects", "1")
		e.gitDir = filepath.Join(e.ws, ".git")
	} else {
		e.copy = filepath.Join(e.appData, "copies", "1", "files")
	}
	for _, d := range []string{e.home, e.kiroHome, e.copy, e.inbox, e.tmp, e.ws, e.outside, executor.CacheDir(e.appData)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if e.objects != "" {
		os.MkdirAll(e.objects, 0o700)
		os.MkdirAll(e.gitDir, 0o700)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sockDir, err := os.MkdirTemp("", "krg") // socket paths are limited to 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(sockDir) })
	e.srv, err = guard.Listen(filepath.Join(sockDir, "guard.sock"), guard.Options{Executable: bin})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.srv.Close() })
	e.exe = &Executor{
		Bin: bin, KiroHome: e.kiroHome, Guard: e.srv,
		RepoGitDir:  func(int64) (string, error) { return e.gitDir, nil },
		SteeringDir: e.steering, SkillsDir: e.skills,
	}
	e.req = executor.Request{
		Task: 1, Run: 7, CopyPath: e.copy, Kind: kind, Inbox: e.inbox,
		Prompt: "PROMPT-MARKER do the task",
		Env:    executor.Env{Path: "/usr/bin:/bin", Home: e.home, User: "tester", TmpDir: e.tmp, DataDir: e.appData, ObjectDir: e.objects},
	}
	pk := policy.WorkspaceGit
	if kind == executor.WorkspacePlain {
		pk = policy.WorkspacePlain
	}
	p, err := policy.New(policy.Env{
		Home: e.home, AppDataDir: e.appData, TempDir: e.tmp, CacheDir: executor.CacheDir(e.appData),
		WorkspaceKind: pk, Workspace: e.ws, DefaultBranch: "main",
		Copy: e.copy, Inbox: e.inbox, Objects: e.objects,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.judge = &guardtest.Judge{Policy: p}
	return e
}

// vars are the fixture placeholders.
func (e *tenv) vars() map[string]string {
	return map[string]string{
		"{{COPY}}": e.copy, "{{INBOX}}": e.inbox, "{{APPDATA}}": e.appData, "{{KIRO_HOME}}": e.kiroHome,
		"{{TMP}}": e.tmp, "{{SYSTMP}}": e.tmp, "{{OUTSIDE}}": e.outside,
	}
}

// script writes the fake kiro-cli's script.
func (e *tenv) script(s fakeScript) {
	e.t.Helper()
	if s.Version == "" {
		s.Version = "kiro-cli 3.8.2"
	}
	if s.Stream != "" && !filepath.IsAbs(s.Stream) {
		abs, err := filepath.Abs(filepath.Join("testdata", s.Stream))
		if err != nil {
			e.t.Fatal(err)
		}
		s.Stream = abs
	}
	if s.Vars == nil {
		s.Vars = e.vars()
	}
	s.Log = e.log
	b, _ := json.Marshal(s)
	if err := os.WriteFile(filepath.Join(e.kiroHome, "fake.json"), b, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// hookFixture is a recorded hook input from the guard's testdata.
func hookFixture(t *testing.T, name string) json.RawMessage {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "guard", "testdata", "hook-"+name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// callbacks record steps and outputs and judge with the env's judge.
func (e *tenv) callbacks() executor.Callbacks {
	return executor.Callbacks{
		Started: func(int, time.Time) error { e.mu.Lock(); e.started++; e.mu.Unlock(); return nil },
		Step:    func(s executor.Step) { e.mu.Lock(); e.steps = append(e.steps, s.Text); e.mu.Unlock() },
		Output:  func() { e.mu.Lock(); e.outputs++; e.mu.Unlock() },
		Judge:   e.judge.Judge,
	}
}

// run runs the executor once.
func (e *tenv) run() Report {
	e.t.Helper()
	rep, err := e.exe.RunReport(context.Background(), e.req, e.callbacks())
	if err != nil {
		e.t.Fatalf("RunReport: %v", err)
	}
	return rep
}

// chats returns the fake's records of chat runs.
func (e *tenv) chats() []fakeRecord {
	var out []fakeRecord
	for _, r := range readRecords(e.t, e.log) {
		if len(r.Args) > 0 && r.Args[0] == "chat" {
			out = append(out, r)
		}
	}
	return out
}

// hooks returns the fake's records of hook calls.
func (e *tenv) hooks() []fakeRecord {
	var out []fakeRecord
	for _, r := range readRecords(e.t, e.log) {
		if r.HookExit != nil {
			out = append(out, r)
		}
	}
	return out
}
