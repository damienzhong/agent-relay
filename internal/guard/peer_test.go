package guard_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
	"agentrelay/internal/proc"
)

// chain runs hookCmd under /bin/sh with the hook input on stdin, the way
// kiro-cli runs hook commands (kiro-cli → node → /bin/sh -c). The shell is
// registered as the run's kiro-cli unless registered is a different
// process. It returns the exit code and stderr of hookCmd.
type chain struct {
	t       *testing.T
	s       *guard.Server
	logs    *logBuf
	judged  atomic.Int32
	verdict executor.Verdict
}

func newChain(t *testing.T) *chain {
	s, logs := startServer(t)
	return &chain{t: t, s: s, logs: logs, verdict: executor.Accept}
}

func (c *chain) judge(context.Context, executor.ActionRequest) executor.Judgement {
	c.judged.Add(1)
	return executor.Judgement{Verdict: c.verdict}
}

func (c *chain) run(hookCmd string, input []byte, env []string, registered *guard.Process) (int, string) {
	t := c.t
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// "; exit $?" keeps the shell as the parent instead of exec'ing.
	cmd := exec.Command("/bin/sh", "-c", hookCmd+"; exit $?")
	cmd.Env = append([]string{
		"PATH=/usr/bin:/bin", clientEnv + "=1", "GUARD_BIN=" + bin,
		guard.EnvSocket + "=" + c.s.Path(), guard.EnvTask + "=1", guard.EnvRun + "=7",
	}, env...)
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinR, devnull, &stderr
	g, err := proc.Start(cmd)
	stdinR.Close()
	if err != nil {
		t.Fatal(err)
	}
	p := guard.Process{PID: g.Pid(), Start: g.StartedAt()}
	if registered != nil {
		p = *registered
	}
	unreg, err := c.s.Register(guard.Run{Task: 1, Key: "7", Process: p, Judge: c.judge})
	if err != nil {
		t.Fatal(err)
	}
	defer unreg()
	// The input is written only now, so the hook connects after Register,
	// as kiro-cli gets its prompt only after the run is registered.
	if _, err := stdinW.Write(input); err != nil {
		t.Fatal(err)
	}
	stdinW.Close()
	if exit := g.Wait(); !exit.Clean() {
		t.Fatalf("processes left: %v", exit.Survivors)
	}
	return cmd.ProcessState.ExitCode(), strings.TrimSpace(stderr.String())
}

// The peer checks of design「macOS 分发及启动」: only AgentRelay's own
// executable, outside any sandbox, under the run's kiro-cli, is answered.
func TestPeerChecks(t *testing.T) {
	l := newLayout(t)
	in := l.fixture(t, "read_file")

	t.Run("hook under the run's kiro-cli is answered", func(t *testing.T) {
		c := newChain(t)
		if code, stderr := c.run(`"$GUARD_BIN"`, in, nil, nil); code != guard.ExitAllow || stderr != "" {
			t.Fatalf("exit %d, %q", code, stderr)
		}
		c.verdict = executor.Decline
		if code, stderr := c.run(`"$GUARD_BIN"`, in, nil, nil); code != guard.ExitBlock || !strings.Contains(stderr, "这一步不能做") {
			t.Fatalf("decline: exit %d, %q", code, stderr)
		}
		if n := c.judged.Load(); n != 2 {
			t.Fatalf("judged %d calls; want 2", n)
		}
	})

	t.Run("other executable is refused", func(t *testing.T) {
		c := newChain(t)
		bin, _ := os.Executable()
		other := filepath.Join(t.TempDir(), "agentrelay")
		copyFile(t, bin, other)
		code, stderr := c.run(`"$OTHER_BIN"`, in, []string{"OTHER_BIN=" + other}, nil)
		c.refused(code, stderr, "reason=executable")
	})

	t.Run("sandboxed process is refused", func(t *testing.T) {
		c := newChain(t)
		code, stderr := c.run(`/usr/bin/sandbox-exec -p '(version 1)(allow default)' "$GUARD_BIN"`, in, nil, nil)
		c.refused(code, stderr, "reason=sandboxed")
	})

	t.Run("process outside the run is refused", func(t *testing.T) {
		c := newChain(t)
		other := exec.Command("/bin/sleep", "30")
		g, err := proc.Start(other)
		if err != nil {
			t.Fatal(err)
		}
		defer g.Stop(0)
		code, stderr := c.run(`"$GUARD_BIN"`, in, nil, &guard.Process{PID: g.Pid(), Start: g.StartedAt()})
		c.refused(code, stderr, "reason=not_under_run")
	})

	t.Run("reused PID with another start time is refused", func(t *testing.T) {
		c := newChain(t)
		// The test process is an ancestor, but registered with a start
		// time it does not have.
		p := self(t)
		p.Start = p.Start.Add(-1e9)
		code, stderr := c.run(`"$GUARD_BIN"`, in, nil, &p)
		c.refused(code, stderr, "reason=not_under_run")
	})
}

func (c *chain) refused(code int, stderr, reason string) {
	c.t.Helper()
	if code != guard.ExitBlock || stderr != guard.MsgRefused {
		c.t.Fatalf("exit %d, %q; want refused", code, stderr)
	}
	if n := c.judged.Load(); n != 0 {
		c.t.Fatalf("judge called %d times for a refused peer", n)
	}
	if log := c.logs.String(); !strings.Contains(log, reason) {
		c.t.Fatalf("log %q lacks %s", log, reason)
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}
