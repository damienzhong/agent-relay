package setup

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/store"
	"agentrelay/internal/task"
)

type logBuf struct {
	mu    sync.Mutex
	lines []string
}

func (l *logBuf) logf(format string, args ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
	l.mu.Unlock()
}

func (l *logBuf) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// fixture is a setup service on synthetic data: temporary directories, a
// fresh database, fake kiro-cli and codex scripts, a fake login shell,
// GUI, keychain, channel and verifier.
type fixture struct {
	t       *testing.T
	root    string
	data    string
	home    string
	bin     string
	cli     string // state of the fake CLIs
	db      *sql.DB
	tasks   *task.Store
	clock   *clock
	gui     *fakeGUI
	secrets *fakeSecrets
	ch      *fakeChannel
	ver     *fakeVerifier
	logs    *logBuf
	cfg     Config
	svc     *Service
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustDir(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// kiroScript is a fake kiro-cli: version, whoami against a state file,
// login (records whether it ran on a terminal) and the model list.
func kiroScript(state, version string) string {
	return fmt.Sprintf(`case "$1" in
--version) echo "kiro-cli %[2]s" ;;
whoami) if [ -f %[1]q/kiro-logged-in ]; then echo "Logged in as tester@example.invalid"; exit 0; fi; echo "Not logged in"; exit 1 ;;
login) if [ -t 0 ] && [ -t 1 ]; then echo tty > %[1]q/kiro-login-terminal; else echo pipe > %[1]q/kiro-login-terminal; fi
  echo "Opening auth portal and logging in..."; touch %[1]q/kiro-logged-in ;;
chat) echo '[{"model_name":"Claude Haiku 5.5","model_id":"claude-haiku-5.5","description":"fast"},{"model_name":"bad","model_id":"--evil"}]' ;;
*) exit 3 ;;
esac
`, state, version)
}

func codexScript(state, version string) string {
	return fmt.Sprintf(`case "$1" in
--version) echo "codex-cli %[2]s" ;;
login) if [ "$2" = status ]; then if [ -f %[1]q/codex-logged-in ]; then echo "Logged in using ChatGPT"; exit 0; fi; echo "Not logged in"; exit 1; fi
  touch %[1]q/codex-logged-in ;;
*) exit 3 ;;
esac
`, state, version)
}

func newFixture(t *testing.T, mods ...func(*fixture)) *fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, root: root, data: filepath.Join(root, "app data"), home: filepath.Join(root, "home"),
		bin: filepath.Join(root, "bin"), cli: filepath.Join(root, "cli-state"), clock: newClock(),
		gui:     &fakeGUI{app: AppStatus{Path: "/Applications/AgentRelay.app", InApplications: true, Admin: true}, loginItem: LoginItemEnabled},
		secrets: &fakeSecrets{}, ch: newFakeChannel("lark"), ver: &fakeVerifier{}, logs: &logBuf{}}
	mustDir(t, f.data, f.home, f.bin, f.cli, filepath.Join(root, "tmp"))
	writeScript(t, filepath.Join(f.bin, "kiro-cli"), kiroScript(f.cli, "3.8.2"))
	writeScript(t, filepath.Join(f.bin, "codex"), codexScript(f.cli, "0.174.0"))
	writeScript(t, filepath.Join(f.bin, "fakesh"), fmt.Sprintf(`echo "profile noise"
PATH=%q; LANG="zh_CN.UTF-8"; export PATH LANG
eval "$2"
`, f.bin+":/usr/bin:/bin"))
	writeScript(t, filepath.Join(f.bin, "xcode-select-missing"), "echo 'xcode-select: error: unable to get active developer directory' >&2; exit 2\n")
	writeScript(t, filepath.Join(f.bin, "xcode-select-ok"), "echo /Library/Developer/CommandLineTools\n")
	f.db, err = store.Open(filepath.Join(root, "agentrelay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Close() })
	f.tasks = task.New(f.db, f.clock.Now)
	f.cfg = Config{DB: f.db, Tasks: f.tasks, DataDir: f.data, Home: f.home, User: "tester", TmpDir: filepath.Join(root, "tmp"),
		Shell: filepath.Join(f.bin, "fakesh"), GUI: f.gui, Secrets: f.secrets, Channels: []ChannelProvider{f.ch}, Verifier: f.ver,
		Locations:   map[string][]string{Kiro: {filepath.Join(f.bin, "kiro-cli")}, Codex: {filepath.Join(f.bin, "codex")}},
		Install:     map[string]InstallSource{},
		XcodeSelect: filepath.Join(f.bin, "xcode-select-missing"),
		Now:         f.clock.Now, Logf: f.logs.logf, PollInterval: time.Hour}
	for _, m := range mods {
		m(f)
	}
	f.start()
	return f
}

func (f *fixture) start() {
	f.t.Helper()
	svc, err := New(f.cfg)
	if err != nil {
		f.t.Fatal(err)
	}
	f.svc = svc
	f.t.Cleanup(func() { svc.Close() })
}

// reopen closes the service and starts a new one on the same data, as a
// restart of the background does.
func (f *fixture) reopen() {
	f.t.Helper()
	f.svc.Close()
	f.start()
}

func (f *fixture) login(exec string, in bool) {
	f.t.Helper()
	p := filepath.Join(f.cli, exec+"-logged-in")
	if in {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			f.t.Fatal(err)
		}
		return
	}
	os.Remove(p)
}

// wait waits for the background checks.
func (f *fixture) wait() {
	f.t.Helper()
	if !f.svc.idle(20 * time.Second) {
		f.t.Fatal("checks still running")
	}
}

func (f *fixture) do(a ActionRequest) {
	f.t.Helper()
	if err := f.svc.Do(context.Background(), a); err != nil {
		f.t.Fatalf("%+v: %v", a, err)
	}
	f.wait()
}

func (f *fixture) view() View {
	f.t.Helper()
	v, err := f.svc.View(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

// settled views until no check runs (views start checks of their own).
func (f *fixture) settled() View {
	f.t.Helper()
	for i := 0; i < 50; i++ {
		v := f.view()
		f.wait()
		if !v.Busy {
			return f.view()
		}
	}
	f.t.Fatal("view never settled")
	return View{}
}

func findStep(v View, key string) *StepView {
	for _, g := range v.Stages {
		for i := range g.Steps {
			if g.Steps[i].Key == key {
				return &g.Steps[i]
			}
		}
	}
	return nil
}

func (f *fixture) step(key string) StepView {
	f.t.Helper()
	s := findStep(f.settled(), key)
	if s == nil {
		// The steps the three screens fold in (the welcome, the AI stage's
		// choice and model, the folder stage) keep their views and checks.
		s = f.innerStep(key)
	}
	if s == nil {
		f.t.Fatalf("no step %s", key)
	}
	return *s
}

// innerStep finds key among the steps of the earlier five stages.
func (f *fixture) innerStep(key string) *StepView {
	f.t.Helper()
	ctx := context.Background()
	for i := 0; i < 50; i++ {
		var found *StepView
		busy := false
		for _, st := range stageOrder {
			steps, _, err := f.svc.stageSteps(ctx, st, f.svc.flow())
			if err != nil {
				f.t.Fatal(err)
			}
			for j := range steps {
				busy = busy || steps[j].Running
				if steps[j].Key == key && found == nil {
					found = &steps[j]
				}
			}
		}
		f.wait()
		if !busy || found == nil {
			return found
		}
	}
	return nil
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRow(q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// plainFolder makes a small synthetic folder.
func (f *fixture) plainFolder(name string) string {
	f.t.Helper()
	dir := filepath.Join(f.root, name)
	mustDir(f.t, dir)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("synthetic\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return dir
}

// walkToWorkspace does the welcome page, the chat stage with the fake
// channel and the AI stage with Kiro, leaving the folder step.
func (f *fixture) walkToWorkspace() {
	f.t.Helper()
	f.login(Kiro, true)
	f.confirmEnv("lark", Kiro, f.plainFolder("work"))
	f.do(ActionRequest{Action: "ack", Step: stepModel, Args: map[string]string{"model": "claude-haiku-5.5", "effort": "high"}})
	f.do(ActionRequest{Action: "check", Step: stepLogin})
	if err := f.svc.Credentials(context.Background(), "lark/cred", map[string]string{"app_id": "app_synthetic", "app_secret": "sk-synthetic-SECRET-9f3a"}); err != nil {
		f.t.Fatal(err)
	}
	f.do(ActionRequest{Action: "check", Step: "lark/code"})
	f.ch.sendCode()
	f.do(ActionRequest{Action: "check", Step: "lark/code"})
	f.do(ActionRequest{Action: "act", Step: "lark/code", Value: "yes"})
	f.settled()
}

// confirmEnv is the first screen's 「下一步」 with the chat app, the AI
// helper and the folder.
func (f *fixture) confirmEnv(channel, exec, folder string) {
	f.t.Helper()
	f.do(ActionRequest{Action: "check", Step: stepAI})
	f.do(ActionRequest{Action: "act", Step: stepEnv, Value: "confirm",
		Args: map[string]string{"channel": channel, "executor": exec, "folder": folder}})
}

// addFolder picks and adds a folder through the fake panel.
func (f *fixture) addFolder(dir string) {
	f.t.Helper()
	f.gui.set(func(g *fakeGUI) { g.folder = dir })
	f.do(ActionRequest{Action: "act", Step: stepPick, Value: "pick"})
	f.do(ActionRequest{Action: "act", Step: stepPick, Value: "add", Args: map[string]string{"name": filepath.Base(dir)}})
}
