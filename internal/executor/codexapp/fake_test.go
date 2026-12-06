package codexapp

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"agentrelay/internal/executor"
)

// The fake app-server is this test binary started through a wrapper script
// named codex. It relays its stdin and stdout over a Unix socket to the
// test, which plays app-server; lines starting with "#" are control lines
// between the two (spawn a detached child, write raw bytes, exit).

func TestMain(m *testing.M) {
	if sock := os.Getenv("AGENTRELAY_FAKE_CODEX"); sock != "" {
		os.Exit(fakeCodexMain(sock))
	}
	os.Exit(m.Run())
}

func fakeCodexMain(sock string) int {
	args := os.Args[1:]
	for _, a := range args {
		if a == "--version" {
			fmt.Println("codex-cli " + os.Getenv("AGENTRELAY_FAKE_VERSION"))
			return 0
		}
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake codex:", err)
		return 3
	}
	var wmu sync.Mutex
	write := func(s string) {
		wmu.Lock()
		defer wmu.Unlock()
		_, _ = c.Write([]byte(s + "\n"))
	}
	wd, _ := os.Getwd()
	hello, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "args": args, "cwd": wd, "env": os.Environ()})
	write("#hello " + string(hello))
	var ignoreEOF atomic.Bool
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			write(sc.Text())
		}
		write("#stdin-eof")
		if !ignoreEOF.Load() {
			time.Sleep(20 * time.Millisecond)
			os.Exit(0)
		}
	}()
	r := bufio.NewReaderSize(c, 1<<20)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return 0
		}
		line = strings.TrimSuffix(line, "\n")
		if !strings.HasPrefix(line, "#") {
			os.Stdout.WriteString(line + "\n")
			continue
		}
		cmd, arg, _ := strings.Cut(line, " ")
		switch cmd {
		case "#spawn":
			ch := exec.Command("/bin/sleep", "300")
			ch.Args[0] = arg
			ch.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := ch.Start(); err != nil {
				write("#spawned 0")
				continue
			}
			write("#spawned " + strconv.Itoa(ch.Process.Pid))
		case "#raw":
			b, _ := base64.StdEncoding.DecodeString(arg)
			os.Stdout.Write(b)
		case "#overlong":
			// arg is the JSON before a padding string that makes the line
			// longer than MaxLine.
			os.Stdout.WriteString(arg + `"` + strings.Repeat("x", MaxLine+1) + `"}}` + "\n")
		case "#ignore-eof":
			ignoreEOF.Store(true)
		case "#exit":
			n, _ := strconv.Atoi(arg)
			os.Exit(n)
		}
	}
}

type fake struct {
	t     *testing.T
	ln    net.Listener
	bin   string
	procs chan *fakeProc
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func newFake(t *testing.T, version string) *fake {
	t.Helper()
	dir, err := os.MkdirTemp("", "arfx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "codex")
	script := fmt.Sprintf("#!/bin/sh\nAGENTRELAY_FAKE_CODEX=%s AGENTRELAY_FAKE_VERSION=%s exec %s \"$@\"\n", shq(sock), shq(version), shq(exe))
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	f := &fake{t: t, ln: ln, bin: bin, procs: make(chan *fakeProc, 8)}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.procs <- newFakeProc(t, c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return f
}

// next returns the next app-server process the executor started.
func (f *fake) next() *fakeProc {
	f.t.Helper()
	select {
	case p := <-f.procs:
		select {
		case <-p.ready:
		case <-time.After(20 * time.Second):
			f.t.Fatal("fake codex sent no hello")
		}
		return p
	case <-time.After(30 * time.Second):
		f.t.Fatal("the executor started no app-server")
		return nil
	}
}

// none asserts that no further app-server process starts within d.
func (f *fake) none(d time.Duration) {
	f.t.Helper()
	select {
	case <-f.procs:
		f.t.Fatal("unexpected app-server start")
	case <-time.After(d):
	}
}

type hello struct {
	Pid  int      `json:"pid"`
	Args []string `json:"args"`
	Cwd  string   `json:"cwd"`
	Env  []string `json:"env"`
}

type fakeProc struct {
	t       *testing.T
	c       net.Conn
	wmu     sync.Mutex
	hello   hello
	ready   chan struct{}
	in      chan string
	spawned chan int
	eof     chan struct{}
	gone    chan struct{}
}

func newFakeProc(t *testing.T, c net.Conn) *fakeProc {
	p := &fakeProc{t: t, c: c, ready: make(chan struct{}), in: make(chan string, 256), spawned: make(chan int, 4),
		eof: make(chan struct{}), gone: make(chan struct{})}
	go func() {
		defer close(p.gone)
		r := bufio.NewReaderSize(c, 1<<20)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSuffix(line, "\n")
			switch {
			case strings.HasPrefix(line, "#hello "):
				_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "#hello ")), &p.hello)
				close(p.ready)
			case line == "#stdin-eof":
				close(p.eof)
			case strings.HasPrefix(line, "#spawned "):
				n, _ := strconv.Atoi(strings.TrimPrefix(line, "#spawned "))
				p.spawned <- n
			default:
				p.in <- line
			}
		}
	}()
	return p
}

// send writes one app-server line.
func (p *fakeProc) send(line string) {
	p.t.Helper()
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if _, err := p.c.Write([]byte(line + "\n")); err != nil {
		p.t.Errorf("fake send: %v", err)
	}
}

func (p *fakeProc) sendf(format string, args ...any) { p.send(fmt.Sprintf(format, args...)) }

// recv returns the next client message.
func (p *fakeProc) recv() message {
	p.t.Helper()
	select {
	case line := <-p.in:
		var m message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			p.t.Fatalf("client sent %q: %v", line, err)
		}
		return m
	case <-time.After(20 * time.Second):
		p.t.Fatal("client sent nothing")
		return message{}
	}
}

// expect returns the next client message, which must have method.
func (p *fakeProc) expect(method string) message {
	p.t.Helper()
	m := p.recv()
	if m.Method != method {
		p.t.Fatalf("client sent %s %s (id %s, result %s), want %s", m.Method, m.Params, m.ID, m.Result, method)
	}
	return m
}

// expectReply returns the client's response to the server request id.
func (p *fakeProc) expectReply(id string) message {
	p.t.Helper()
	m := p.recv()
	if !m.isResponse() || string(m.ID) != id {
		p.t.Fatalf("client sent %s %s %s %s, want the reply to request %s", m.Method, m.ID, m.Params, m.Result, id)
	}
	return m
}

// quiet asserts that the client sends nothing for d.
func (p *fakeProc) quiet(d time.Duration) {
	p.t.Helper()
	select {
	case line := <-p.in:
		p.t.Fatalf("client sent %.200s, want nothing", line)
	case <-time.After(d):
	}
}

func (p *fakeProc) reply(req message, result string) {
	p.t.Helper()
	p.sendf(`{"id":%s,"result":%s}`, req.ID, result)
}

func (p *fakeProc) replyError(req message, code int, msg string) {
	p.t.Helper()
	b, _ := json.Marshal(msg)
	p.sendf(`{"id":%s,"error":{"code":%d,"message":%s}}`, req.ID, code, b)
}

func (p *fakeProc) control(cmd string) { p.send("#" + cmd) }

// waitEOF waits until the client closed app-server's stdin.
func (p *fakeProc) waitEOF() {
	p.t.Helper()
	select {
	case <-p.eof:
	case <-time.After(30 * time.Second):
		p.t.Fatal("client did not close stdin")
	}
}

// overrides returns the --config values the process got.
func (p *fakeProc) overrides() []string {
	var o []string
	for i, a := range p.hello.Args {
		if a == "--config" && i+1 < len(p.hello.Args) {
			o = append(o, p.hello.Args[i+1])
		}
	}
	return o
}

// testEnv is a task's directories in a temporary root, laid out like the
// recordings so their placeholders can be filled in.
type testEnv struct {
	t         *testing.T
	kind      executor.WorkspaceKind
	task      int64
	root      string
	copy      string
	data      string
	gitDir    string
	tmp       string
	home      string
	codexHome string
	inbox     string
	objects   string
}

func newTestEnv(t *testing.T, kind executor.WorkspaceKind) *testEnv {
	return newTestEnvN(t, kind, 1, "repo")
}

func newTestEnvN(t *testing.T, kind executor.WorkspaceKind, task int64, repo string) *testEnv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n := strconv.FormatInt(task, 10)
	e := &testEnv{t: t, kind: kind, task: task, root: root,
		data: filepath.Join(root, "data"), tmp: filepath.Join(root, "T"),
		home: filepath.Join(root, "home"), codexHome: filepath.Join(root, "home", ".codex")}
	e.inbox = filepath.Join(e.data, "inbox", n)
	if kind == executor.WorkspaceGit {
		e.copy = filepath.Join(e.data, "worktrees", n)
		e.gitDir = filepath.Join(root, repo, ".git")
		e.objects = filepath.Join(e.data, "objects", n)
	} else {
		e.copy = filepath.Join(e.data, "copies", n, "files")
	}
	for _, d := range []string{e.copy, e.tmp, e.home, e.codexHome, e.inbox, e.objects, e.gitDir, executor.CacheDir(e.data)} {
		if d != "" {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	return e
}

func (e *testEnv) vars() map[string]string {
	return map[string]string{"ROOT": e.root, "COPY": e.copy, "DATA": e.data, "GITDIR": e.gitDir,
		"TMP": e.tmp, "HOME": e.home, "CODEX_HOME": e.codexHome}
}

func (e *testEnv) request(session string) executor.Request {
	return executor.Request{
		Task: e.task, Run: 7, CopyPath: e.copy, Kind: e.kind, Inbox: e.inbox, SessionID: session,
		Prompt: "synthetic prompt",
		Env: executor.Env{Path: "/usr/bin:/bin", Home: e.home, User: "owner", TmpDir: e.tmp,
			DataDir: e.data, ObjectDir: e.objects},
	}
}

func (e *testEnv) executor(bin string) *Executor {
	return &Executor{
		Bin: bin, CodexHome: e.codexHome,
		GitDir: func(executor.Request) (string, error) { return e.gitDir, nil },
	}
}

func (e *testEnv) layout() layout {
	l, err := newLayout(e.request(""), e.gitDir)
	if err != nil {
		e.t.Fatal(err)
	}
	return l
}
