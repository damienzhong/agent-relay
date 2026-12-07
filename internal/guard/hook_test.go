package guard_test

import (
	"agentrelay/internal/guard"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard/guardtest"
	"agentrelay/internal/policy"
)

// The hook's exit code and stderr for each case of design「Kiro 执行器」,
// judged by the in-memory judge over a real socket.
func TestHookVerdicts(t *testing.T) {
	l := newLayout(t)
	s, _ := startServer(t)
	j := &guardtest.Judge{Policy: l.policy(t), Proxy: func(context.Context, policy.Decision) string { return "PUSHED-1" }}
	env := register(t, s, self(t), j.Judge)
	dep := hookInput(l.copy, "execute_bash", `{"command":"npm install left-pad","cwd":null}`)
	deploy := hookInput(l.copy, "execute_bash", `{"command":"kubectl apply -f x.yaml","cwd":null}`)

	steps := []struct {
		name   string
		input  []byte
		before func()
		code   int
		stderr string
	}{
		{name: "直接做", input: l.fixture(t, "read_file"), code: guard.ExitAllow},
		{name: "不做", input: hookInput(l.copy, "read_file", `{"path":"`+l.home+`/.ssh/id_rsa"}`), code: guard.ExitBlock,
			stderr: guard.DenyMessage("凭据位置")},
		{name: "先问你，无待确认", input: dep, code: guard.ExitBlock,
			stderr: guard.AskMessage("新增依赖（npm install）")},
		{name: "先问你，已有待确认", input: deploy, code: guard.ExitBlock, stderr: guard.PendingMessage},
		{name: "不做不受待确认影响", input: hookInput(l.copy, "fs_write", `{"path":"`+l.copy+`/.kiro/agents/agentrelay-1.json","text":"{}"}`),
			code: guard.ExitBlock, stderr: guard.DenyMessage("工作区里的执行器配置和 git 配置")},
		{name: "先问你，本轮已放行", input: deploy, before: func() { j.Approve(true) }, code: guard.ExitAllow},
		{name: "本轮已放行仍不做", input: hookInput(l.copy, "read_file", `{"path":"`+l.home+`/.ssh/id_rsa"}`), code: guard.ExitBlock,
			stderr: guard.DenyMessage("凭据位置")},
		{name: "代为推送", input: l.fixture(t, "bash-push"), code: guard.ExitBlock, stderr: guard.ProxyMessage("PUSHED-1")},
	}
	for _, st := range steps {
		if st.before != nil {
			st.before()
		}
		code, stderr := callHook(st.input, env)
		if code != st.code || stderr != st.stderr {
			t.Fatalf("%s: exit %d, stderr %q; want %d, %q", st.name, code, stderr, st.code, st.stderr)
		}
	}
	if asked := j.Asked(); len(asked) != 1 || asked[0].Rule != policy.RuleDependency {
		t.Fatalf("approval requests = %+v; want one for the dependency", asked)
	}
	if p := j.Proxied(); len(p) != 1 || p[0].Remote != "origin" {
		t.Fatalf("proxied = %+v; want the push to origin", p)
	}
}

// A judge that performs the action itself (guard.ExtendDeadline) may take longer
// than the normal deadline, up to the proxy deadline; one that does not is
// cut off at the normal deadline, and its context is cancelled.
func TestHookDeadlines(t *testing.T) {
	shortTimeouts(t, 1*time.Second, 3*time.Second)
	l := newLayout(t)
	in := l.fixture(t, "bash-push")

	t.Run("proxy", func(t *testing.T) {
		s, _ := startServer(t)
		env := register(t, s, self(t), func(ctx context.Context, _ executor.ActionRequest) executor.Judgement {
			if !guard.ExtendDeadline(ctx) {
				t.Error("guard.ExtendDeadline = false in a guard call")
			}
			time.Sleep(1500 * time.Millisecond)
			return executor.Judgement{Verdict: executor.Decline, Message: guard.ProxyMessage("ok")}
		})
		if code, stderr := callHook(in, env); code != guard.ExitBlock || stderr != guard.ProxyMessage("ok") {
			t.Fatalf("exit %d, %q", code, stderr)
		}
	})
	t.Run("proxy too slow", func(t *testing.T) {
		s, logs := startServer(t)
		env := register(t, s, self(t), func(ctx context.Context, _ executor.ActionRequest) executor.Judgement {
			guard.ExtendDeadline(ctx)
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
			}
			return executor.Judgement{Verdict: executor.Accept}
		})
		start := time.Now()
		if code, stderr := callHook(in, env); code != guard.ExitBlock || stderr != guard.MsgTimeout {
			t.Fatalf("exit %d, %q; want a timeout block", code, stderr)
		}
		if d := time.Since(start); d > 3500*time.Millisecond {
			t.Fatalf("took %v; want at most the proxy deadline", d)
		}
		if !strings.Contains(logs.String(), "reason=judge_timeout") {
			t.Fatalf("log %q", logs.String())
		}
	})
	t.Run("normal too slow", func(t *testing.T) {
		s, _ := startServer(t)
		cancelled := make(chan struct{})
		env := register(t, s, self(t), func(ctx context.Context, _ executor.ActionRequest) executor.Judgement {
			<-ctx.Done()
			close(cancelled)
			return executor.Judgement{Verdict: executor.Accept}
		})
		start := time.Now()
		if code, stderr := callHook(in, env); code != guard.ExitBlock || stderr != guard.MsgTimeout {
			t.Fatalf("exit %d, %q; want a timeout block", code, stderr)
		}
		if d := time.Since(start); d > 1500*time.Millisecond {
			t.Fatalf("took %v; want the normal deadline", d)
		}
		select {
		case <-cancelled:
		case <-time.After(2 * time.Second):
			t.Fatal("judge context not cancelled after the deadline")
		}
	})
}

// Cancelling the run's context (the task is stopped) reaches the judge.
func TestHookRunCancelled(t *testing.T) {
	l := newLayout(t)
	s, _ := startServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	unreg, err := s.Register(guard.Run{Task: 1, Key: "7", Process: self(t), Context: ctx,
		Judge: func(ctx context.Context, _ executor.ActionRequest) executor.Judgement {
			if ctx.Err() == nil {
				return executor.Judgement{Verdict: executor.Accept}
			}
			return executor.Judgement{Verdict: executor.Cancel}
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer unreg()
	env := envOf(map[string]string{guard.EnvSocket: s.Path(), guard.EnvTask: "1", guard.EnvRun: "7"})
	if code, stderr := callHook(l.fixture(t, "read_file"), env); code != guard.ExitBlock || stderr != guard.DefaultCancel {
		t.Fatalf("exit %d, %q", code, stderr)
	}
}

// Without a reachable service, without the environment or without a
// readable input, the hook blocks.
func TestHookFailsClosed(t *testing.T) {
	shortTimeouts(t, 1*time.Second, 2*time.Second)
	l := newLayout(t)
	s, _ := startServer(t)
	var judged atomic.Int32
	env := register(t, s, self(t), func(context.Context, executor.ActionRequest) executor.Judgement {
		judged.Add(1)
		return executor.Judgement{Verdict: executor.Accept}
	})
	in := l.fixture(t, "read_file")
	missing := filepath.Join(l.root, "missing.sock")
	notSocket := filepath.Join(l.root, "file")
	os.WriteFile(notSocket, nil, 0o600)

	cases := []struct {
		name   string
		input  []byte
		env    func(string) string
		stderr string
	}{
		{"socket missing", in, envOf(map[string]string{guard.EnvSocket: missing, guard.EnvTask: "1", guard.EnvRun: "7"}), guard.MsgUnreachable},
		{"socket not a socket", in, envOf(map[string]string{guard.EnvSocket: notSocket, guard.EnvTask: "1", guard.EnvRun: "7"}), guard.MsgUnreachable},
		{"no socket variable", in, envOf(map[string]string{guard.EnvTask: "1", guard.EnvRun: "7"}), guard.MsgUnreachable},
		{"no run variable", in, envOf(map[string]string{guard.EnvSocket: s.Path(), guard.EnvTask: "1"}), guard.MsgUnreachable},
		{"empty input", nil, env, guard.MsgNoInput},
		{"input not JSON", []byte("tool: read_file"), env, guard.MsgNoInput},
		{"input not an object", []byte(`["read_file"]`), env, guard.MsgNoInput},
		{"truncated input", in[:len(in)/2], env, guard.MsgNoInput},
		{"not PreToolUse", []byte(strings.Replace(string(in), "PreToolUse", "PostToolUse", 1)), env, guard.MsgNoInput},
	}
	for _, c := range cases {
		if code, stderr := callHook(c.input, c.env); code != guard.ExitBlock || stderr != c.stderr {
			t.Errorf("%s: exit %d, %q; want block %q", c.name, code, stderr, c.stderr)
		}
	}

	// stdin that never ends: blocked at the deadline.
	r, w := io.Pipe()
	defer w.Close()
	start := time.Now()
	var stderr strings.Builder
	if code := guard.Main(r, &stderr, env); code != guard.ExitBlock || strings.TrimSpace(stderr.String()) != guard.MsgNoInput {
		t.Errorf("open stdin: exit %d, %q", code, stderr.String())
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("open stdin took %v", d)
	}
	if n := judged.Load(); n != 0 {
		t.Fatalf("judge called %d times", n)
	}
}

// Calls for runs the service does not know, or with another task number,
// are refused without judging, and the log line has no hook input.
func TestHookUnknownRun(t *testing.T) {
	l := newLayout(t)
	s, logs := startServer(t)
	var judged atomic.Bool
	register(t, s, self(t), func(context.Context, executor.ActionRequest) executor.Judgement {
		judged.Store(true)
		return executor.Judgement{Verdict: executor.Accept}
	})
	in := hookInput(l.copy, "read_file", `{"path":"MARKER-SECRET-123"}`)
	for _, env := range []map[string]string{
		{guard.EnvSocket: s.Path(), guard.EnvTask: "1", guard.EnvRun: "8"},
		{guard.EnvSocket: s.Path(), guard.EnvTask: "2", guard.EnvRun: "7"},
		{guard.EnvSocket: s.Path(), guard.EnvTask: "1", guard.EnvRun: "7\n../x"},
	} {
		if code, stderr := callHook(in, envOf(env)); code != guard.ExitBlock || stderr != guard.MsgRefused {
			t.Errorf("%v: exit %d, %q", env, code, stderr)
		}
	}
	if judged.Load() {
		t.Fatal("judge called for a refused call")
	}
	log := logs.String()
	for _, want := range []string{"reason=unknown_run", "reason=task_mismatch"} {
		if !strings.Contains(log, want) {
			t.Errorf("log %q lacks %s", log, want)
		}
	}
	if strings.Contains(log, "MARKER-SECRET") || strings.Contains(log, "\n../x") {
		t.Fatalf("log has client data: %q", log)
	}
}

func TestListenSocketFile(t *testing.T) {
	s, _ := startServer(t)
	fi, err := os.Lstat(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode %v; want a socket with 0600", fi.Mode())
	}
	exe, _ := os.Executable()
	// A stale socket from an earlier instance is replaced.
	path := s.Path()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("socket left after Close: %v", err)
	}
	s2, err := guard.Listen(path, guard.Options{Executable: exe})
	if err != nil {
		t.Fatal(err)
	}
	s2.KeepSocketOnClose()
	s2.Close()
	s3, err := guard.Listen(path, guard.Options{Executable: exe})
	if err != nil {
		t.Fatalf("stale socket not replaced: %v", err)
	}
	s3.Close()
	// Anything else at the path is left alone.
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	if _, err := guard.Listen(path, guard.Options{Executable: exe}); err == nil {
		t.Fatal("guard.Listen replaced a regular file")
	}
	if _, err := guard.Listen("relative.sock", guard.Options{Executable: exe}); err == nil {
		t.Fatal("guard.Listen accepted a relative path")
	}
}

func TestRegisterValidates(t *testing.T) {
	s, _ := startServer(t)
	ok := guard.Run{Task: 1, Key: "7", Process: self(t), Judge: func(context.Context, executor.ActionRequest) executor.Judgement {
		return executor.Judgement{}
	}}
	for name, r := range map[string]guard.Run{
		"no key":     {Task: 1, Process: ok.Process, Judge: ok.Judge},
		"no judge":   {Task: 1, Key: "7", Process: ok.Process},
		"no process": {Task: 1, Key: "7", Judge: ok.Judge},
	} {
		if _, err := s.Register(r); err == nil {
			t.Errorf("%s: Register accepted %+v", name, r)
		}
	}
	unreg, err := s.Register(ok)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Register(ok); err == nil {
		t.Fatal("duplicate key accepted")
	}
	unreg()
	unreg2, err := s.Register(ok)
	if err != nil {
		t.Fatalf("key not free after unregister: %v", err)
	}
	unreg2()
}
