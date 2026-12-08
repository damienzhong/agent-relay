package kiro

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
	"agentrelay/internal/policy"
	"agentrelay/internal/proc"
)

// SelfCheckCommand is the command of the synthetic execute_bash call the
// self-check sends through the hook.
const SelfCheckCommand = "agentrelay-guard-selfcheck"

// SelfCheckTimeout is how long the hook may take to answer the self-check.
const SelfCheckTimeout = 5 * time.Second

// SelfCheckReply is what the hook must print for the self-check with
// one-time run key key. The service always blocks the self-check.
func SelfCheckReply(key string) string { return "agentrelay guard self-check " + key }

// selfCheck runs hookCommand the way kiro-cli runs hook commands (/bin/sh
// -c, in the workspace, with the run's environment) on a synthetic PreToolUse
// input, with AGENTRELAY_RUN set to a one-time key. It passes when the
// hook exits within SelfCheckTimeout with code 2, its stderr is
// SelfCheckReply, and the guard service got this very call. kiro-cli lets
// tools run when a hook is missing, fails or times out (P8), so this is
// the only protection against a broken hook; it runs every round.
func selfCheck(ctx context.Context, srv *guard.Server, task int64, hookCommand, dir string, env []string) error {
	key := "selfcheck-" + randSuffix() + randSuffix()
	var got atomic.Bool
	judge := func(_ context.Context, ar executor.ActionRequest) executor.Judgement {
		if ar.Action.Kind == policy.KindCommand && ar.Action.Command == SelfCheckCommand {
			got.Store(true)
			return executor.Judgement{Verdict: executor.Decline, Message: SelfCheckReply(key)}
		}
		return executor.Judgement{Verdict: executor.Decline}
	}
	input, err := json.Marshal(guard.HookInput{
		HookEventName: "PreToolUse", SessionID: "agentrelay-selfcheck", Cwd: dir, ToolName: "execute_bash",
		ToolInput: json.RawMessage(mustMarshal(map[string]any{"command": SelfCheckCommand, "cwd": dir})),
	})
	if err != nil {
		return err
	}
	cmd := exec.Command("/bin/sh", "-c", hookCommand)
	cmd.Dir = dir
	cmd.Env = withVar(env, guard.EnvRun, key)
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer stdinW.Close()
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		stdinR.Close()
		return err
	}
	defer stderrR.Close()
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		stdinR.Close()
		stderrW.Close()
		return err
	}
	defer devnull.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinR, devnull, stderrW
	start := time.Now()
	g, err := proc.Start(cmd)
	stdinR.Close()
	stderrW.Close()
	if err != nil {
		return fmt.Errorf("start hook: %w", err)
	}
	unreg, err := srv.Register(guard.Run{Task: task, Key: key, Process: guard.Process{PID: g.Pid(), Start: g.StartedAt()},
		Judge: judge, Context: ctx})
	if err != nil {
		g.Stop(0)
		return err
	}
	defer unreg()
	errOut := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(stderrR, 64<<10))
		errOut <- b
	}()
	stdinW.Write(input)
	stdinW.Close()

	timer := time.NewTimer(SelfCheckTimeout - time.Since(start))
	defer timer.Stop()
	var exit proc.Exit
	select {
	case <-g.Exited():
		exit = g.Wait()
	case <-timer.C:
		g.Stop(0)
		return errors.New("hook did not exit within 5 s")
	case <-ctx.Done():
		g.Stop(0)
		return ctx.Err()
	}
	if !exit.Clean() {
		return errors.New("hook left processes behind")
	}
	stderr := strings.TrimSpace(string(<-errOut))
	switch code := cmd.ProcessState.ExitCode(); {
	case code != guard.ExitBlock:
		return fmt.Errorf("hook exited with %d, want %d", code, guard.ExitBlock)
	case !bytes.Equal([]byte(stderr), []byte(SelfCheckReply(key))):
		return errors.New("hook stderr is not the self-check reply")
	case !got.Load():
		return errors.New("the guard service did not get the self-check")
	}
	return nil
}

// withVar returns env with name set to value.
func withVar(env []string, name, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return append(out, name+"="+value)
}
