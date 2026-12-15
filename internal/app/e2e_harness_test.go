package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/executor"
	"agentrelay/internal/im"
	"agentrelay/internal/im/devchat"
	"agentrelay/internal/setup"
	"agentrelay/internal/store"
)

// memSecrets is the keychain of the tests: nothing reaches the login
// keychain.
type memSecrets struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *memSecrets) Get(service, account string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[service+"/"+account]
	if !ok {
		return "", fmt.Errorf("no secret %s/%s", service, account)
	}
	return v, nil
}

func (s *memSecrets) Set(service, account, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]string{}
	}
	s.m[service+"/"+account] = value
	return nil
}

func (s *memSecrets) Delete(service, account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, service+"/"+account)
	return nil
}

// passVerifier passes every real-run verification (the setup flow is not
// what these tests drive).
type passVerifier struct{}

func (passVerifier) Verify(_ context.Context, req setup.VerifyRequest) (setup.VerifyResult, error) {
	var r setup.VerifyResult
	for _, l := range setup.VerifyLabels(req.Executor) {
		r.Items = append(r.Items, setup.Item{ID: l[0], Label: l[1], Status: setup.Pass})
	}
	return r, nil
}

// backend is AgentRelay in-process: app.Run with the real assembly, devchat
// as the channel and the scripted executors, on synthetic repositories in
// t.TempDir().
type backend struct {
	t       *testing.T // the current step's
	rt      *testing.T // the test that owns the backend
	stopSet bool
	style   im.ID       // lark or dingtalk: the bound devchat style
	exec    executor.ID // kiro or codex: the line's executor
	ai      *scriptedAI // the line's executor
	execs   []executor.Executor
	dir     string // the application data directory
	root    string
	home    string
	repo    string // git workspace with origin = bare
	bare    string
	notes   string // plain workspace
	bin     string // the workspaces' PATH: git only
	git     string
	secrets *memSecrets
	logs    *logWriter

	wait   time.Duration // how long eventually waits; 0 is 20 seconds
	asm    app.Assembly  // the real-executor tests set it; empty is the fixtures'
	exe    string        // Options.Executable; empty is the test binary
	sys    *app.System
	api    string
	cancel context.CancelFunc
	done   chan error
}

type logWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logWriter) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// newBackend makes the synthetic workspaces, binds the devchat style to a
// line with the executor and starts the background.
func newBackend(t *testing.T, style im.ID, ex executor.ID) *backend {
	t.Helper()
	b := prepareBackend(t, style, ex)
	b.seed()
	b.start()
	return b
}

// prepareBackend makes the synthetic repository with its bare remote and
// the plain folder.
func prepareBackend(t *testing.T, style im.ID, ex executor.ID) *backend {
	t.Helper()
	b := &backend{t: t, rt: t, style: style, exec: ex, secrets: &memSecrets{}, logs: &logWriter{}}
	b.dir = t.TempDir()
	if n := len(app.ControlSocket(b.dir)); n > 103 {
		t.Fatalf("control.sock path is %d bytes; use a shorter test name", n)
	}
	// An install from before new installs turned the round grant off: the
	// flows below (ask_grant) run with it on.
	if err := os.WriteFile(filepath.Join(b.dir, "setup-state.json"), []byte(`{"settings":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b.root, b.home, b.bin = root, filepath.Join(root, "home"), filepath.Join(root, "bin")
	b.repo, b.bare, b.notes = filepath.Join(root, "repo"), filepath.Join(root, "remote.git"), filepath.Join(root, "notes")
	for _, d := range []string{b.home, b.bin, b.notes} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if b.git, err = exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	if err := os.Symlink(b.git, filepath.Join(b.bin, "git")); err != nil {
		t.Fatal(err)
	}
	b.gitRun(root, "init", "-q", "-b", "main", b.repo)
	b.write(filepath.Join(b.repo, "a.txt"), "1\n")
	b.gitRun(b.repo, "add", "a.txt")
	b.gitRun(b.repo, "commit", "-q", "-m", "init")
	b.gitRun(root, "init", "-q", "--bare", b.bare)
	b.gitRun(b.repo, "remote", "add", "origin", b.bare)
	b.gitRun(b.repo, "push", "-q", "origin", "main")
	b.write(filepath.Join(b.notes, "周报.md"), "第一版\n")
	b.write(filepath.Join(b.notes, "keep.txt"), "keep\n")
	b.ai = newAI(ex)
	other := executor.ID("codex")
	if ex == "codex" {
		other = "kiro"
	}
	b.execs = []executor.Executor{b.ai, newAI(other)}
	return b
}

// gitEnv keeps the test's git away from the real user's configuration.
func (b *backend) gitEnv() []string {
	return []string{"PATH=/usr/bin:/bin", "HOME=" + b.home, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Relay Test",
		"GIT_AUTHOR_EMAIL=relay-test@example.invalid", "GIT_COMMITTER_NAME=Relay Test", "GIT_COMMITTER_EMAIL=relay-test@example.invalid"}
}

func (b *backend) gitRun(dir string, args ...string) string {
	b.t.Helper()
	cmd := exec.Command(b.git, append([]string{"-C", dir}, args...)...)
	cmd.Env = b.gitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		b.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (b *backend) write(path, content string) {
	b.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

// seed writes what the setup page would: the devchat binding, both
// executor profiles verified for both kinds, the line and the two
// workspaces (the git one first, so it is the chat's current one).
func (b *backend) seed() {
	b.t.Helper()
	db, err := store.Open(app.DatabasePath(b.dir))
	if err != nil {
		b.t.Fatal(err)
	}
	defer db.Close()
	id := devchat.Identities[b.style]
	// The CLIs the profiles name exist and print a verified version, so
	// the dependency check (ops) leaves the line active; the runs go to
	// the scripted fixtures.
	kiroCLI, codexCLI := filepath.Join(b.root, "cli", "kiro-cli"), filepath.Join(b.root, "cli", "codex")
	b.write(kiroCLI, "#!/bin/sh\necho 'kiro-cli 3.8.2'\n")
	b.write(codexCLI, "#!/bin/sh\necho 'codex-cli 0.174.0'\n")
	for _, p := range []string{kiroCLI, codexCLI} {
		if err := os.Chmod(p, 0o755); err != nil {
			b.t.Fatal(err)
		}
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, created_at)
			VALUES (1, ?, 'devchat', ?, 'agentrelay.devchat/x', ?, ?, ?, 0)`, []any{string(b.style), id.AppID, id.Tenant, id.OwnerID, id.ChatID}},
		{`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, login_state, git_run_check, plain_run_check, updated_at)
			VALUES (1, 'kiro', ?, '3.8.2', ?, 'passed', 'passed', 'passed', 0),
			       (2, 'codex', ?, '0.174.0', ?, 'passed', 'passed', 'passed', 0)`,
			[]any{kiroCLI, filepath.Join(b.root, "kiro-home"), codexCLI, filepath.Join(b.home, ".codex")}},
		{`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, verify_state, line_state, updated_at)
			VALUES (1, 1, ?, 1, 'verified', 'active', 0)`, []any{map[executor.ID]int{"kiro": 1, "codex": 2}[b.exec]}},
		{`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
			VALUES (1, ?1, 'repo', '', 'plain', 'plain', '', 0), (2, ?1, 'notes', '', 'plain', 'plain', '', 1)`, []any{string(b.exec)}},
		{`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, login_path, added_at)
			VALUES (1, 0, ?1, 'git', 'main', ?3, 0), (2, 0, ?2, 'plain', NULL, ?3, 1)`, []any{b.repo, b.notes, b.bin}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			b.t.Fatalf("%s: %v", q.sql, err)
		}
	}
}

// start runs the background until stop.
func (b *backend) start() {
	b.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	b.done = make(chan error, 1)
	b.cancel = cancel
	asm := b.asm
	if asm.Home == "" {
		asm = app.Assembly{Home: b.home, User: "tester", Executors: b.execs, Verifier: passVerifier{}, Git: b.git,
			TickInterval: 100 * time.Millisecond}
	}
	asm.Dev, asm.Secrets, asm.Built = true, b.secrets, func(s *app.System) { b.sys = s }
	go func() {
		b.done <- app.Run(ctx, app.Options{DataDir: b.dir, Version: "e2e", Executable: b.exe, Log: log.New(b.logs, "", log.Lmicroseconds),
			Build: asm.Build, LaunchGUI: func() error { return fmt.Errorf("no GUI process in tests") },
			StopTimeout: 10 * time.Second, Ready: func() { close(ready) }})
	}()
	select {
	case <-ready:
	case err := <-b.done:
		b.t.Fatalf("background did not start: %v\n%s", err, b.logs)
	case <-time.After(30 * time.Second):
		b.t.Fatalf("background not ready\n%s", b.logs)
	}
	b.api = b.sys.Dev.URL()
	if !b.stopSet {
		b.rt.Cleanup(b.stop)
		b.stopSet = true
	}
}

// step runs fn as a subtest of the backend's test, on the same backend.
func (b *backend) step(name string, fn func()) {
	b.rt.Run(name, func(t *testing.T) {
		old := b.t
		b.t = t
		defer func() { b.t = old }()
		fn()
	})
}

// stop stops the background as SIGTERM does and waits for it.
func (b *backend) stop() {
	if b.cancel == nil {
		return
	}
	b.cancel()
	b.cancel = nil
	select {
	case err := <-b.done:
		if err != nil {
			b.t.Errorf("background stopped with %v", err)
		}
	case <-time.After(40 * time.Second):
		b.t.Errorf("background did not stop\n%s", b.logs)
	}
}

// restart stops the background and starts it again on the same data.
func (b *backend) restart() {
	b.t.Helper()
	b.stop()
	b.start()
}

func (b *backend) post(path string, body, out any) {
	b.t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := http.Post(b.api+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		b.t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		b.t.Fatalf("POST %s: %s %s", path, resp.Status, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			b.t.Fatalf("POST %s: %v", path, err)
		}
	}
}

func (b *backend) get(path string, out any) {
	b.t.Helper()
	resp, err := http.Get(b.api + path)
	if err != nil {
		b.t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		b.t.Fatalf("GET %s: %v", path, err)
	}
}
