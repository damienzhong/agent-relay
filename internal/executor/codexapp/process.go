package codexapp

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"agentrelay/internal/proc"
)

// startProcess starts app-server in the workspace with the overrides.
func (r *run) startProcess(bin string, mcp []string) error {
	cmd := exec.Command(bin, append(args(r.entries, mcp), skillArgs(r.req.Skills)...)...)
	cmd.Dir = r.l.workspace
	cmd.Env = r.req.CodexEnv(r.e.codexHome(r.req))
	g, inW, outR, stderr, err := spawn(cmd)
	if err != nil {
		return err
	}
	r.g, r.stdin, r.stderr = g, inW, stderr
	r.processes++
	r.e.tap.printf("# process %d\n", r.processes)
	c := newConn(inW, r.e.tap)
	c.onRequest = func(m message) { r.onRequest(c, m) }
	c.onNotify = r.onNotify
	c.onMessage = r.output
	r.c = c
	go func() {
		c.read(outR)
		outR.Close()
	}()
	return nil
}

// spawn starts cmd with pipes. stdin, stdout and stderr are *os.File
// pipes, so waiting for the process never waits for a descendant that
// inherited one of them. The caller reads out until it ends.
func spawn(cmd *exec.Cmd) (g *proc.Group, in, out *os.File, stderr *tail, err error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, nil, nil, nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, nil, nil, nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	g, err = proc.Start(cmd)
	inR.Close()
	outW.Close()
	errW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		errR.Close()
		return nil, nil, nil, nil, err
	}
	stderr = &tail{max: 4096}
	go func() {
		_, _ = io.Copy(stderr, errR)
		errR.Close()
	}()
	return g, inW, outR, stderr, nil
}

// closeProcess closes stdin, gives app-server exitWait to exit on its own
// (it writes the thread's rollout on the way out), then stops the process
// group and reaps every recorded descendant.
func (r *run) closeProcess() proc.Exit {
	if r.g == nil {
		return proc.Exit{}
	}
	g := r.g
	r.g = nil
	r.stdin.Close()
	select {
	case <-g.Exited():
	case <-time.After(exitWait):
	}
	exit := g.Stop(proc.Grace)
	select {
	case <-r.c.done:
	case <-time.After(exitWait):
	}
	return exit
}

func (r *run) stderrText() string {
	if r.stderr == nil {
		return ""
	}
	return r.stderr.String()
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append([]byte(nil), t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(bytes.TrimSpace(t.b))
}
