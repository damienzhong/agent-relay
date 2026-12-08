package app_test

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
	"agentrelay/internal/executor"
	"agentrelay/internal/executor/executortest"
	"agentrelay/internal/proc"
)

// shortDir is a fresh directory with a short path: socket paths are
// limited to 104 bytes and t.TempDir() paths can be longer.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "app")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// instance is a background running in the test process.
type instance struct {
	dir    string
	done   chan error
	cancel context.CancelFunc
	logs   *logBuf
}

type logBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func start(t *testing.T, opts app.Options) *instance {
	t.Helper()
	if opts.DataDir == "" {
		opts.DataDir = filepath.Join(shortDir(t), "data")
	}
	logs := &logBuf{}
	if opts.Log == nil {
		opts.Log = log.New(logs, "", 0)
	}
	ready := make(chan struct{})
	opts.Ready = func() { close(ready) }
	ctx, cancel := context.WithCancel(context.Background())
	in := &instance{dir: opts.DataDir, done: make(chan error, 1), cancel: cancel, logs: logs}
	go func() { in.done <- app.Run(ctx, opts) }()
	select {
	case <-ready:
	case err := <-in.done:
		t.Fatalf("Run: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("background not ready")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-in.done:
		case <-time.After(60 * time.Second):
			t.Error("background did not stop")
		}
	})
	return in
}

// wait returns Run's result.
func (in *instance) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-in.done:
		in.done <- err // for the cleanup
		return err
	case <-time.After(60 * time.Second):
		t.Fatal("background did not stop")
		return nil
	}
}

func call(t *testing.T, dir string, req control.Request) (control.Reply, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return control.Call(ctx, app.ControlSocket(dir), req)
}

func TestSingleInstance(t *testing.T) {
	in := start(t, app.Options{Version: "v-test"})
	err := app.Run(context.Background(), app.Options{DataDir: in.dir})
	var already *app.AlreadyRunningError
	if !errors.As(err, &already) || already.PID != os.Getpid() {
		t.Fatalf("second Run = %v; want AlreadyRunningError with pid %d", err, os.Getpid())
	}
	// The second instance left the first one's sockets alone.
	if r, err := call(t, in.dir, control.Request{Op: control.OpPing}); err != nil || r.Version != "v-test" {
		t.Fatalf("ping after the second Run = %+v, %v", r, err)
	}
	if _, err := call(t, in.dir, control.Request{Op: control.OpStop}); err != nil {
		t.Fatal(err)
	}
	if err := in.wait(t); err != nil {
		t.Fatalf("Run after stop = %v", err)
	}
	// The lock went with it.
	again := start(t, app.Options{DataDir: in.dir})
	if _, err := call(t, again.dir, control.Request{Op: control.OpPing}); err != nil {
		t.Fatal(err)
	}
}

// The data directory is 0700 (an existing wider one is tightened), the
// sockets, the database and the secret file 0600 (a wider secret file is
// tightened too); after a stop the sockets are gone.
func TestFilePermissions(t *testing.T) {
	dir := filepath.Join(shortDir(t), "data")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	secrets := filepath.Join(dir, "secrets.json")
	if err := os.WriteFile(secrets, []byte(`{"agentrelay.lark/cli_synthetic":"synthetic"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	in := start(t, app.Options{DataDir: dir})
	mode := func(path string) os.FileMode {
		t.Helper()
		fi, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode()
	}
	if m := mode(dir); !m.IsDir() || m.Perm() != 0o700 {
		t.Errorf("data directory %v; want 0700", m)
	}
	for _, sock := range []string{app.ControlSocket(dir), app.GuardSocket(dir)} {
		if m := mode(sock); m&os.ModeSocket == 0 || m.Perm() != 0o600 {
			t.Errorf("%s: %v; want a socket with 0600", filepath.Base(sock), m)
		}
	}
	for _, f := range []string{app.DatabasePath(dir), app.LockPath(dir), secrets} {
		if m := mode(f); m.Perm() != 0o600 {
			t.Errorf("%s: %v; want 0600", filepath.Base(f), m)
		}
	}
	if p := app.CheckFiles(dir); len(p) != 0 {
		t.Errorf("CheckFiles = %q", p)
	}
	if _, err := call(t, dir, control.Request{Op: control.OpStop}); err != nil {
		t.Fatal(err)
	}
	if err := in.wait(t); err != nil {
		t.Fatal(err)
	}
	for _, sock := range []string{app.ControlSocket(dir), app.GuardSocket(dir)} {
		if _, err := os.Lstat(sock); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left after stop: %v", filepath.Base(sock), err)
		}
	}
	// CheckFiles reports a widened socket and directory.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if p := app.CheckFiles(dir); len(p) != 1 || !strings.Contains(p[0], "0755") {
		t.Errorf("CheckFiles on 0755 = %q", p)
	}
	if err := os.Chmod(secrets, 0o644); err != nil {
		t.Fatal(err)
	}
	if p := app.CheckFiles(dir); len(p) != 2 || !strings.Contains(p[1], "secrets.json") || !strings.Contains(p[1], "0644") {
		t.Errorf("CheckFiles on a 0644 secret file = %q", p)
	}
}

func TestStatusTicketAndPlaceholderPage(t *testing.T) {
	sched := newScheduler()
	in := start(t, app.Options{Version: "v-test", Build: func(app.Deps) (app.Components, error) {
		return app.Components{Scheduler: sched}, nil
	}})
	r, err := call(t, in.dir, control.Request{Op: control.OpStatus})
	if err != nil {
		t.Fatal(err)
	}
	st := r.Status
	if st.PID != os.Getpid() || st.State != control.StateRunning || st.DataDir != in.dir || st.Version != "v-test" ||
		len(st.Tasks) != 1 || st.Tasks[0].Number != 42 || st.Lines == nil {
		t.Fatalf("status = %+v", st)
	}
	r, err = call(t, in.dir, control.Request{Op: control.OpTicket})
	if err != nil || !strings.HasPrefix(r.URL, "http://127.0.0.1:") || !strings.Contains(r.URL, "/setup#") {
		t.Fatalf("ticket = %+v, %v", r, err)
	}
	resp, err := http.Get(strings.Split(r.URL, "#")[0])
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "引导页") {
		t.Fatalf("placeholder page: %d %q", resp.StatusCode, body)
	}
	// ide-notify reaches the default handler, which only logs the size.
	if _, err := call(t, in.dir, control.Request{Op: control.OpIDENotify, Event: []byte(`{"session_id":"sess_x"}`)}); err != nil {
		t.Fatal(err)
	}
	if logs := in.logs.String(); !strings.Contains(logs, "ide-notify: 23 bytes") || strings.Contains(logs, "sess_x") {
		t.Fatalf("log %q", logs)
	}
}

func TestBuildGetsDeps(t *testing.T) {
	var deps app.Deps
	in := start(t, app.Options{Build: func(d app.Deps) (app.Components, error) {
		deps = d
		return app.Components{}, nil
	}})
	var version int
	if err := deps.DB.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version < 1 {
		t.Fatalf("database not migrated: %d, %v", version, err)
	}
	exe, _ := os.Executable()
	exe, _ = filepath.EvalSymlinks(exe)
	if deps.DataDir != in.dir || deps.Executable != exe || deps.Guard.Path() != app.GuardSocket(in.dir) ||
		deps.Guard.Executable() != exe || deps.GUI == nil || deps.Log == nil {
		t.Fatalf("deps = %+v", deps)
	}
}

func TestGUIRequestStartsTheApp(t *testing.T) {
	launched := make(chan struct{}, 4)
	var gui *control.GUIQueue
	in := start(t, app.Options{
		LaunchGUI: func() error { launched <- struct{}{}; return nil },
		Build: func(d app.Deps) (app.Components, error) {
			gui = d.GUI
			return app.Components{}, nil
		},
	})
	done := make(chan error, 1)
	go func() {
		_, err := gui.Submit(context.Background(), control.GUINotificationPermission, nil)
		done <- err
	}()
	select {
	case <-launched:
	case <-time.After(10 * time.Second):
		t.Fatal("GUI not launched for a request")
	}
	r, err := call(t, in.dir, control.Request{Op: control.OpGUINext, WaitMS: 10000})
	if err != nil || r.Request == nil || r.Request.Kind != control.GUINotificationPermission {
		t.Fatalf("gui-next = %+v, %v", r, err)
	}
	if _, err := call(t, in.dir, control.Request{Op: control.OpGUIResult, ID: r.Request.ID, Result: []byte(`{"granted":false}`)}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestDefaultGUILauncherNeedsTheBundle(t *testing.T) {
	var gui *control.GUIQueue
	start(t, app.Options{Build: func(d app.Deps) (app.Components, error) {
		gui = d.GUI
		return app.Components{}, nil
	}})
	// The test binary is not inside AgentRelay.app, so nothing is opened.
	_, err := gui.Submit(context.Background(), control.GUIPickFolder, nil)
	var ge *control.GUIError
	if !errors.As(err, &ge) || ge.Code != control.GUIUnavailable {
		t.Fatalf("Submit = %v; want gui_unavailable", err)
	}
}

func TestAppBundle(t *testing.T) {
	for exe, want := range map[string]string{
		"/Applications/AgentRelay.app/Contents/MacOS/agentrelay":     "/Applications/AgentRelay.app",
		"/Users/a b/Applications/X.app/Contents/MacOS/agentrelay":    "/Users/a b/Applications/X.app",
		"/Users/someone/go/bin/agentrelay":                           "",
		"/tmp/Contents/MacOS/agentrelay":                             "",
		"/Applications/AgentRelay.app/Contents/Resources/agentrelay": "",
	} {
		got, ok := app.AppBundle(exe)
		if got != want || ok != (want != "") {
			t.Errorf("AppBundle(%q) = %q, %v; want %q", exe, got, ok, want)
		}
	}
}

// scheduler is a minimal scheduler around the executortest fixture: each
// run starts a real process and, once cancelled, stops it and reports
// after a delay, so the test can see whether the background waits.
type scheduler struct {
	ex     *executortest.Executor
	mu     sync.Mutex
	open   bool
	cancel []context.CancelFunc
	runs   sync.WaitGroup
	events []string
	result []executor.Result
	pids   chan int
	// ignoreCancel makes runs ignore cancellation until release closes.
	ignoreCancel bool
	release      chan struct{}
}

func newScheduler() *scheduler {
	s := &scheduler{open: true, pids: make(chan int, 8), release: make(chan struct{})}
	s.ex = executortest.New("fixture")
	s.ex.Script = func(ctx context.Context, _ executor.Request, _ executor.Callbacks) (executor.Result, error) {
		g, err := proc.Start(newSleep())
		if err != nil {
			return executor.Result{}, err
		}
		s.pids <- g.Pid()
		if s.ignoreCancel {
			<-s.release
		} else {
			<-ctx.Done()
		}
		exit := g.Stop(proc.Grace)
		time.Sleep(300 * time.Millisecond) // reporting takes a while; the background must wait
		if !exit.Clean() {
			return executor.Result{Outcome: executor.Interrupted}, nil
		}
		return executor.Result{Outcome: executor.Cancelled}, nil
	}
	return s
}

func (s *scheduler) record(e string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

func (s *scheduler) log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.events...)
}

// startRun starts one run unless intake has stopped.
func (s *scheduler) startRun() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open {
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = append(s.cancel, cancel)
	s.runs.Add(1)
	go func() {
		defer s.runs.Done()
		res, _ := s.ex.Run(ctx, executor.Request{Task: 42, Prompt: "p"}, executor.Callbacks{})
		s.mu.Lock()
		s.result = append(s.result, res)
		s.events = append(s.events, "run_returned")
		s.mu.Unlock()
	}()
	return true
}

func (s *scheduler) Run(ctx context.Context) error {
	<-ctx.Done()
	s.record("run_ctx_done")
	return nil
}

func (s *scheduler) StopIntake() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.open = false
	s.events = append(s.events, "stop_intake")
}

func (s *scheduler) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.events = append(s.events, "shutdown")
	if s.open {
		s.events = append(s.events, "shutdown_before_stop_intake")
	}
	for _, c := range s.cancel {
		c()
	}
	s.mu.Unlock()
	if s.startRun() {
		s.record("late_run_started")
	}
	done := make(chan struct{})
	go func() { s.runs.Wait(); close(done) }()
	select {
	case <-done:
		s.record("shutdown_done")
		return nil
	case <-ctx.Done():
		s.record("shutdown_deadline")
		return ctx.Err()
	}
}

func (s *scheduler) Tasks(context.Context) ([]control.Task, error) {
	return []control.Task{{Number: 42, State: "running"}}, nil
}

// channels records when its Run is cancelled.
type channels struct {
	stopped func()
}

func (c channels) Run(ctx context.Context) error {
	<-ctx.Done()
	c.stopped()
	return nil
}

func (channels) Lines(context.Context) ([]control.Line, error) { return nil, nil }

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// The guard test of task 14: on stop, intake stops first, the running
// task's run is cancelled and its process reaped before the background
// stops the channels and returns.
func TestStopReapsRunsBeforeExit(t *testing.T) {
	sched := newScheduler()
	in := start(t, app.Options{Build: func(app.Deps) (app.Components, error) {
		return app.Components{Scheduler: sched, Channels: channels{stopped: func() { sched.record("channels_stopped") }}}, nil
	}})
	if !sched.startRun() {
		t.Fatal("run not started")
	}
	pid := <-sched.pids
	if !alive(pid) {
		t.Fatal("run's process not running")
	}
	if r, err := call(t, in.dir, control.Request{Op: control.OpStop}); err != nil || r.State != control.StateStopping {
		t.Fatalf("stop = %+v, %v", r, err)
	}
	if err := in.wait(t); err != nil {
		t.Fatalf("Run = %v", err)
	}
	if alive(pid) {
		t.Fatalf("run's process %d still alive after the background returned", pid)
	}
	want := []string{"stop_intake", "shutdown", "run_returned", "shutdown_done"}
	got := sched.log()
	if len(got) < len(want)+2 || strings.Join(got[:len(want)], ",") != strings.Join(want, ",") {
		t.Fatalf("events %q; want %q, then the channels and the scheduler loop stopping", got, want)
	}
	rest := strings.Join(got[len(want):], ",")
	if !strings.Contains(rest, "channels_stopped") || !strings.Contains(rest, "run_ctx_done") {
		t.Fatalf("events %q", got)
	}
	if res := sched.result; len(res) != 1 || res[0].Outcome != executor.Cancelled {
		t.Fatalf("results %+v; want one cancelled run", res)
	}
}

// When runs outlast the deadline the background still exits, after the
// deadline plus a short grace, and says so.
func TestStopDeadline(t *testing.T) {
	sched := newScheduler()
	sched.ignoreCancel = true
	in := start(t, app.Options{StopTimeout: 500 * time.Millisecond, Build: func(app.Deps) (app.Components, error) {
		return app.Components{Scheduler: sched}, nil
	}})
	defer close(sched.release)
	if !sched.startRun() {
		t.Fatal("run not started")
	}
	<-sched.pids
	began := time.Now()
	in.cancel() // SIGTERM
	err := in.wait(t)
	if !errors.Is(err, app.ErrStopTimeout) {
		t.Fatalf("Run = %v; want ErrStopTimeout", err)
	}
	if d := time.Since(began); d < 500*time.Millisecond || d > 10*time.Second {
		t.Fatalf("stopped after %s", d)
	}
	if got := strings.Join(sched.log(), ","); !strings.Contains(got, "shutdown_deadline") {
		t.Fatalf("events %q", got)
	}
}

// A component that fails stops the background, along the same path.
func TestComponentFailureStops(t *testing.T) {
	sched := newScheduler()
	dir := filepath.Join(shortDir(t), "data")
	err := app.Run(context.Background(), app.Options{DataDir: dir, Build: func(app.Deps) (app.Components, error) {
		return app.Components{Scheduler: sched, Ops: failingOps{}}, nil
	}})
	if err == nil || !strings.Contains(err.Error(), "ops") {
		t.Fatalf("Run = %v; want the ops failure", err)
	}
	if got := strings.Join(sched.log(), ","); !strings.HasPrefix(got, "stop_intake,shutdown") {
		t.Fatalf("events %q", got)
	}
}

type failingOps struct{}

func (failingOps) Run(context.Context) error { return errors.New("dependency check broke") }

func newSleep() *exec.Cmd { return exec.Command("/bin/sleep", "300") }
