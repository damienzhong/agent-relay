package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
	"agentrelay/internal/doctor"
	"agentrelay/internal/launchd"
)

// shortDir is a fresh directory with a short path: socket paths are
// limited to 104 bytes and t.TempDir() paths can be longer.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cmd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "data")
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *syncBuf) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b.Reset()
}

// fakeLaunchctl stands in for /bin/launchctl: print says whether the agent
// is loaded and from which definition and program, kickstart runs
// onKickstart the way launchd would start the background, and bootstrap
// loads it (and starts it: RunAtLoad) unless refuse is set.
type fakeLaunchctl struct {
	mu            sync.Mutex
	loaded        bool
	path, program string
	refuse        bool
	calls         [][]string
	onKickstart   func()
}

func (f *fakeLaunchctl) run(_ context.Context, args ...string) ([]byte, int, error) {
	f.mu.Lock()
	f.calls = append(f.calls, args)
	if args[0] == "bootstrap" && !f.loaded && !f.refuse {
		f.loaded = true
		f.mu.Unlock()
		if f.onKickstart != nil {
			f.onKickstart()
		}
		return nil, 0, nil
	}
	loaded, kick, out := f.loaded, f.onKickstart, "\tpath = "+f.path+"\n\tprogram = "+f.program+"\n"
	f.mu.Unlock()
	switch {
	case args[0] == "bootstrap":
		return []byte("Bootstrap failed: 5: Input/output error"), 5, nil
	case !loaded:
		return []byte("Could not find service \"" + launchd.Label + "\" in domain for user gui: 501"), 113, nil
	case args[0] == "print":
		return []byte(out), 0, nil
	case args[0] == "kickstart" && kick != nil:
		kick()
	}
	return nil, 0, nil
}

func (f *fakeLaunchctl) log() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var lines []string
	for _, c := range f.calls {
		lines = append(lines, strings.Join(c, " "))
	}
	return strings.Join(lines, "\n")
}

type harness struct {
	c        *cli
	out, err *syncBuf
	lc       *fakeLaunchctl
	dir      string
	mu       sync.Mutex
	opened   []string
}

func newHarness(t *testing.T) *harness {
	h := &harness{out: &syncBuf{}, err: &syncBuf{}, lc: &fakeLaunchctl{}, dir: shortDir(t)}
	home := t.TempDir()
	h.lc.path = filepath.Join(filepath.Dir(h.dir), launchd.PlistName)
	h.c = &cli{
		stdout: h.out, stderr: h.err, stdin: strings.NewReader(""),
		getenv: func(k string) string {
			if k == app.EnvDataDir {
				return h.dir
			}
			if k == "HOME" {
				return home // never the owner's ~/.kiro
			}
			return ""
		},
		launchctl: h.lc.run, uid: os.Getuid(), agentPlist: h.lc.path,
		open: func(url string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.opened = append(h.opened, url)
			return nil
		},
		executable:  os.Executable,
		serve:       app.Run,
		signals:     func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) },
		startWait:   30 * time.Second,
		stopWait:    60 * time.Second,
		stopPoll:    20 * time.Millisecond,
		stopRefresh: time.Minute,
	}
	return h
}

// daemon runs a background in the test process until stopped or the test
// ends.
func (h *harness) daemon(t *testing.T, opts app.Options) <-chan error {
	t.Helper()
	opts.DataDir = h.dir
	if opts.Version == "" {
		opts.Version = "v-test"
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx, opts) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(60 * time.Second):
			t.Error("background did not stop")
		}
	})
	return done
}

func (h *harness) ping(t *testing.T) (control.Reply, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return control.Call(ctx, app.ControlSocket(h.dir), control.Request{Op: control.OpPing})
}

// The guard test of task 14: repeating start and stop has no side
// effects. launchctl is a fake; its kickstart starts the background the way
// launchd would.
func TestStartStopAreIdempotent(t *testing.T) {
	h := newHarness(t)
	h.lc.loaded = true
	h.lc.onKickstart = func() { h.daemon(t, app.Options{}) }
	target := "gui/" + strconv.Itoa(os.Getuid()) + "/" + launchd.Label

	if code := h.c.run("start", nil); code != 0 {
		t.Fatalf("start = %d: %s %s", code, h.out, h.err)
	}
	if got, want := h.lc.log(), "print "+target+"\nkickstart "+target; got != want {
		t.Fatalf("launchctl calls:\n%s\nwant:\n%s", got, want)
	}
	first, err := h.ping(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.out.String(), "后台已启动（pid "+strconv.Itoa(first.PID)+"）") {
		t.Fatalf("start printed %q", h.out)
	}

	// start again: the running background is left alone, launchctl is not
	// called.
	h.out.Reset()
	if code := h.c.run("start", nil); code != 0 || !strings.Contains(h.out.String(), "后台已在运行") {
		t.Fatalf("second start = %d: %q %q", code, h.out, h.err)
	}
	if got := strings.Count(h.lc.log(), "\n") + 1; got != 2 {
		t.Fatalf("second start called launchctl: %s", h.lc.log())
	}
	if again, err := h.ping(t); err != nil || again.PID != first.PID {
		t.Fatalf("background after the second start: %+v, %v", again, err)
	}

	h.out.Reset()
	if code := h.c.run("stop", nil); code != 0 || !strings.Contains(h.out.String(), "后台已停止") {
		t.Fatalf("stop = %d: %q %q", code, h.out, h.err)
	}
	if _, err := h.ping(t); !errors.Is(err, control.ErrNotRunning) {
		t.Fatalf("ping after stop: %v", err)
	}
	h.out.Reset()
	if code := h.c.run("stop", nil); code != 0 || !strings.Contains(h.out.String(), "后台没有在运行") {
		t.Fatalf("second stop = %d: %q %q", code, h.out, h.err)
	}
	if got := strings.Count(h.lc.log(), "\n") + 1; got != 2 {
		t.Fatalf("stop called launchctl: %s", h.lc.log())
	}

	// No definition yet: start says to open the app and does not call
	// launchctl again.
	h.lc.mu.Lock()
	h.lc.loaded, h.lc.calls = false, nil
	h.lc.mu.Unlock()
	h.err.Reset()
	if code := h.c.run("start", nil); code != 1 || !strings.Contains(h.err.String(), "双击 AgentRelay.app") {
		t.Fatalf("start when not registered = %d: %q", code, h.err)
	}
	if got := h.lc.log(); got != "print "+target {
		t.Fatalf("launchctl calls when not registered: %s", got)
	}
	// The definition is there but not loaded: start loads it, which
	// starts the background.
	if err := os.WriteFile(h.lc.path, []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.lc.mu.Lock()
	h.lc.calls = nil
	h.lc.mu.Unlock()
	h.out.Reset()
	if code := h.c.run("start", nil); code != 0 || !strings.Contains(h.out.String(), "后台已启动") {
		t.Fatalf("start with an unloaded definition = %d: %q %q", code, h.out, h.err)
	}
	if got, want := h.lc.log(), "print "+target+"\nbootstrap gui/"+strconv.Itoa(os.Getuid())+" "+h.lc.path; got != want {
		t.Fatalf("launchctl calls:\n%s\nwant:\n%s", got, want)
	}
	if code := h.c.run("stop", nil); code != 0 {
		t.Fatalf("stop = %d: %q", code, h.err)
	}
	// launchd refuses it (turned off in Login Items): start says where to
	// turn it on.
	h.lc.mu.Lock()
	h.lc.loaded, h.lc.refuse = false, true
	h.lc.mu.Unlock()
	h.err.Reset()
	if code := h.c.run("start", nil); code != 1 || !strings.Contains(h.err.String(), "登录项") || !strings.Contains(h.err.String(), "Input/output error") {
		t.Fatalf("start when refused = %d: %q", code, h.err)
	}
}

func TestSetupPrintsAndOpensTheAddress(t *testing.T) {
	h := newHarness(t)
	ready := make(chan struct{})
	h.daemon(t, app.Options{Ready: func() { close(ready) }})
	<-ready
	if code := h.c.run("setup", []string{"--no-open"}); code != 0 {
		t.Fatalf("setup = %d: %s %s", code, h.out, h.err)
	}
	out := h.out.String()
	i := strings.Index(out, "引导页：http://127.0.0.1:")
	if i < 0 || !strings.Contains(out[i:], "/setup#") {
		t.Fatalf("setup printed %q", out)
	}
	if len(h.opened) != 0 {
		t.Fatalf("--no-open opened %q", h.opened)
	}
	if code := h.c.run("setup", nil); code != 0 || len(h.opened) != 1 || !strings.HasPrefix(h.opened[0], "http://127.0.0.1:") {
		t.Fatalf("setup = %d, opened %q", code, h.opened)
	}
	// Each call gets a new ticket.
	lines := strings.Split(strings.TrimSpace(h.out.String()), "\n")
	if a, b := lines[1], lines[len(lines)-1]; a == b {
		t.Fatalf("same address twice: %s", a)
	}
}

func TestStatus(t *testing.T) {
	h := newHarness(t)
	if code := h.c.run("status", nil); code != 3 || !strings.Contains(h.out.String(), "后台没有运行") {
		t.Fatalf("status without a background = %d: %q", code, h.out)
	}
	ready := make(chan struct{})
	h.daemon(t, app.Options{Ready: func() { close(ready) }})
	<-ready
	h.out.Reset()
	if code := h.c.run("status", []string{"--data-dir", h.dir}); code != 0 {
		t.Fatalf("status = %d: %s", code, h.err)
	}
	out := h.out.String()
	for _, want := range []string{"后台：正在运行（pid " + strconv.Itoa(os.Getpid()) + "，版本 v-test", "数据目录：" + h.dir, "线路：还没有配置", "任务：没有正在做"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
}

func TestDoctor(t *testing.T) {
	h := newHarness(t)
	ready := make(chan struct{})
	h.daemon(t, app.Options{Ready: func() { close(ready) }})
	<-ready
	code := h.c.run("doctor", nil)
	out := h.out.String()
	for _, want := range []string{"✓ 后台：正在运行", "✓ 数据库：能打开", "✗ 登录项：后台还没有添加为后台项目", "! 应用位置：这个 agentrelay 不在 AgentRelay.app 里", "✓ 文件权限：数据目录 0700"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	if code != 1 {
		t.Errorf("doctor = %d; want 1 (login item missing)", code)
	}
	// The definition is written but launchd does not load it.
	if err := os.WriteFile(h.lc.path, []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.out.Reset()
	if code := h.c.run("doctor", nil); code != 1 || !strings.Contains(h.out.String(), "✗ 登录项：后台项目没有加载，可能在「系统设置 → 通用 → 登录项」里被关掉了") {
		t.Errorf("doctor with an unloaded definition = %d:\n%s", code, h.out)
	}
	// Still the SMAppService job of an earlier version.
	h.lc.mu.Lock()
	h.lc.loaded, h.lc.path = true, "(submitted by smd.76006)"
	h.lc.mu.Unlock()
	h.out.Reset()
	if code := h.c.run("doctor", nil); code != 0 || !strings.Contains(h.out.String(), "! 登录项：后台还是旧版本的注册方式") {
		t.Errorf("doctor with an SMAppService job = %d:\n%s", code, h.out)
	}
	h.lc.mu.Lock()
	h.lc.path, h.lc.program = h.c.agentPlist, "/Applications/AgentRelay.app/Contents/MacOS/agentrelay"
	h.lc.mu.Unlock()
	h.out.Reset()
	if code := h.c.run("doctor", nil); code != 0 || !strings.Contains(h.out.String(), "✓ 登录项：已加载（"+launchd.Label+"，/Applications/AgentRelay.app/Contents/MacOS/agentrelay）") {
		t.Errorf("doctor with the login item = %d:\n%s", code, h.out)
	}
	// Loaded for another copy of the app than the one doctor runs from.
	bundle := filepath.Join(filepath.Dir(h.dir), "AgentRelay.app")
	exe := filepath.Join(bundle, "Contents", "MacOS", "agentrelay")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	h.c.executable = func() (string, error) { return exe, nil }
	h.out.Reset()
	if code := h.c.run("doctor", nil); code != 0 || !strings.Contains(h.out.String(), "! 登录项：后台项目启动的是 /Applications/AgentRelay.app/Contents/MacOS/agentrelay，不是这个应用里的 agentrelay") {
		t.Errorf("doctor for another copy = %d:\n%s", code, h.out)
	}
	h.c.executable = os.Executable
	// A widened socket is reported.
	if err := os.Chmod(app.ControlSocket(h.dir), 0o666); err != nil {
		t.Fatal(err)
	}
	h.out.Reset()
	if code := h.c.run("doctor", nil); code != 1 || !strings.Contains(h.out.String(), "control.sock 权限为 0666，应为 0600") {
		t.Errorf("doctor with a widened socket = %d:\n%s", code, h.out)
	}
}

func TestLocationFinding(t *testing.T) {
	home := "/Users/someone"
	for _, c := range []struct{ exe, level, text string }{
		{"/Applications/AgentRelay.app/Contents/MacOS/agentrelay", "ok", "/Applications/AgentRelay.app"},
		{home + "/Applications/AgentRelay.app/Contents/MacOS/agentrelay", "ok", home + "/Applications/AgentRelay.app"},
		{"/private/var/folders/xy/abc/T/AppTranslocation/0A1B/d/AgentRelay.app/Contents/MacOS/agentrelay", "fail", "临时隔离位置"},
		{home + "/Downloads/Agent Relay 2/AgentRelay.app/Contents/MacOS/agentrelay", "warn", "不是推荐的位置"},
		{home + "/go/bin/agentrelay", "warn", "开发构建"},
	} {
		if f := doctor.LocationFinding(c.exe, home, app.AppBundle); f.Level != c.level || !strings.Contains(f.Text, c.text) {
			t.Errorf("%s: %+v; want %s with %q", c.exe, f, c.level, c.text)
		}
	}
}

// startServe starts `agentrelay serve --foreground` as its own process.
func startServe(t *testing.T, dir string) (*exec.Cmd, *syncBuf, <-chan error) {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "serve", "--foreground", "--data-dir", dir)
	// A home of its own: serve writes into the home (the IDE push's
	// global hook in ~/.kiro/hooks), and this binary is deleted after the
	// test (on 12-17 the real hook was left pointing at it).
	cmd.Env = []string{mainEnv + "=1", "PATH=/usr/bin:/bin", "HOME=" + t.TempDir()}
	stderr := &syncBuf{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1) // for the test
	exited := make(chan struct{})
	go func() {
		done <- cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(60 * time.Second):
			cmd.Process.Kill()
			<-exited
		}
	})
	return cmd, stderr, done
}

// serve in its own processes: a second one exits and names the first; the
// first stops on `agentrelay stop`, which waits until the process is gone,
// and on SIGTERM.
func TestServeProcesses(t *testing.T) {
	h := newHarness(t)
	first, _, firstDone := startServe(t, h.dir)
	r, err := h.c.waitReady(h.dir)
	if err != nil || r.PID != first.Process.Pid {
		t.Fatalf("first serve: %+v, %v", r, err)
	}

	second, stderr, secondDone := startServe(t, h.dir)
	select {
	case err := <-secondDone:
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			t.Fatalf("second serve exited with %v; want status 1", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("second serve still running")
	}
	if want := "已有后台实例在运行（pid " + strconv.Itoa(first.Process.Pid) + "）"; !strings.Contains(stderr.String(), want) {
		t.Fatalf("second serve said %q; want %q", stderr, want)
	}
	if r, err := h.ping(t); err != nil || r.PID != first.Process.Pid {
		t.Fatalf("first serve after the second: %+v, %v (second was %d)", r, err, second.Process.Pid)
	}

	if code := h.c.run("stop", nil); code != 0 {
		t.Fatalf("stop = %d: %s %s", code, h.out, h.err)
	}
	// stop returned once the process was gone; Wait has reaped it.
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatalf("serve exited with %v; want 0", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stop returned before the serve process exited")
	}

	// SIGTERM, as launchd sends it, stops it the same way.
	third, _, thirdDone := startServe(t, h.dir)
	if _, err := h.c.waitReady(h.dir); err != nil {
		t.Fatal(err)
	}
	third.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-thirdDone:
		if err != nil {
			t.Fatalf("serve after SIGTERM exited with %v; want 0", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("serve did not stop on SIGTERM")
	}
	for _, sock := range []string{app.ControlSocket(h.dir), app.GuardSocket(h.dir)} {
		if _, err := os.Lstat(sock); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left after SIGTERM: %v", filepath.Base(sock), err)
		}
	}
}

// `agentrelay ide-notify` run by a hook outside AgentRelay's executors
// hands its stdin to the background; without a background it still exits
// 0, so the IDE never sees a failing hook.
func TestIDENotify(t *testing.T) {
	h := newHarness(t)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	hook := func() (int, string) {
		cmd := exec.Command(bin, "ide-notify")
		cmd.Env = []string{mainEnv + "=1", "PATH=/usr/bin:/bin", app.EnvDataDir + "=" + h.dir}
		cmd.Stdin = strings.NewReader(`{"hook_event_name":"Stop","session_id":"sess_synthetic"}`)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), stderr.String()
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0, stderr.String()
	}
	if code, stderr := hook(); code != 0 || !strings.Contains(stderr, "not running") {
		t.Fatalf("ide-notify without a background: %d %q", code, stderr)
	}

	got := make(chan string, 1)
	ready := make(chan struct{})
	h.daemon(t, app.Options{Ready: func() { close(ready) }, Build: func(app.Deps) (app.Components, error) {
		return app.Components{IDENotify: func(_ context.Context, event []byte, _ bool) error {
			got <- string(event)
			return nil
		}}, nil
	}})
	<-ready
	if code, stderr := hook(); code != 0 || stderr != "" {
		t.Fatalf("ide-notify: %d %q", code, stderr)
	}
	select {
	case e := <-got:
		if e != `{"hook_event_name":"Stop","session_id":"sess_synthetic"}` {
			t.Fatalf("event %q", e)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("event did not reach the background")
	}
}
