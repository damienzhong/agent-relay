package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
	"agentrelay/internal/proc"
)

// mainEnv makes the test binary run main() with its arguments, so the
// tests can run `agentrelay guard` as a real process.
const mainEnv = "AGENTRELAY_MAINTEST"

func TestMain(m *testing.M) {
	if os.Getenv(mainEnv) == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const hookInput = `{"session_id":"sess_00000000-0000-4000-8000-000000000001","hook_event_name":"PreToolUse","cwd":"/copy","tool_name":"read_file","tool_input":{"path":"/copy/a.txt","offset":null,"limit":null}}`

// runGuard runs `agentrelay guard` with input on stdin.
func runGuard(t *testing.T, env []string, input string) (int, string, string) {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "guard")
	cmd.Env = append([]string{mainEnv + "=1", "PATH=/usr/bin:/bin"}, env...)
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if _, ok := err.(*exec.ExitError); err != nil && !ok {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), stdout.String(), strings.TrimSpace(stderr.String())
}

func TestGuardBlocksWithoutService(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "guard.sock")
	env := []string{guard.EnvSocket + "=" + missing, guard.EnvTask + "=1", guard.EnvRun + "=7"}
	for name, input := range map[string]string{"no socket": hookInput, "no input": ""} {
		code, stdout, stderr := runGuard(t, env, input)
		if code != guard.ExitBlock || stdout != "" || !strings.Contains(stderr, "按拦截处理") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want a block", name, code, stdout, stderr)
		}
	}
}

// `agentrelay guard` asks guard.sock and exits as the judge says. The test
// process is the registered "kiro-cli": it is the hook's parent.
func TestGuardFollowsVerdict(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "grd")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(dir)
	s, err := guard.Listen(filepath.Join(dir, "guard.sock"), guard.Options{Executable: exe})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	start, err := proc.StartTime(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	verdict := make(chan executor.Judgement, 1)
	unreg, err := s.Register(guard.Run{Task: 3, Key: "9", Process: guard.Process{PID: os.Getpid(), Start: start},
		Judge: func(context.Context, executor.ActionRequest) executor.Judgement { return <-verdict }})
	if err != nil {
		t.Fatal(err)
	}
	defer unreg()
	env := []string{guard.EnvSocket + "=" + s.Path(), guard.EnvTask + "=3", guard.EnvRun + "=9"}

	verdict <- executor.Judgement{Verdict: executor.Accept}
	if code, stdout, stderr := runGuard(t, env, hookInput); code != guard.ExitAllow || stdout != "" || stderr != "" {
		t.Fatalf("accept: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	verdict <- executor.Judgement{Verdict: executor.Decline, Message: guard.DenyMessage("凭据位置")}
	if code, stdout, stderr := runGuard(t, env, hookInput); code != guard.ExitBlock || stdout != "" || stderr != guard.DenyMessage("凭据位置") {
		t.Fatalf("decline: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}
