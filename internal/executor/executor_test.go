package executor_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/executortest"
)

// Without a judge an action must fail closed.
func TestMissingJudgeDeclines(t *testing.T) {
	var cb executor.Callbacks
	if v := cb.OnJudge(context.Background(), executor.ActionRequest{}); v != executor.Decline {
		t.Fatalf("verdict = %s, want decline", v)
	}
	if err := cb.OnStarted(1, time.Now()); err != nil {
		t.Fatal(err)
	}
	cb.OnStep(executor.Step{Text: "x"})
}

// A lost claim reported from Started stops the run before any work.
func TestStartedErrorAbortsRun(t *testing.T) {
	e := executortest.New("fake")
	ran := false
	e.Script = func(context.Context, executor.Request, executor.Callbacks) (executor.Result, error) {
		ran = true
		return executor.Result{Outcome: executor.Succeeded}, nil
	}
	lost := errors.New("claim lost")
	_, err := e.Run(context.Background(), executor.Request{Task: 1}, executor.Callbacks{
		Started: func(int, time.Time) error { return lost },
	})
	if !errors.Is(err, lost) || ran {
		t.Fatalf("err = %v, script ran = %v", err, ran)
	}
}

// The fake hands its callbacks to Script, so scheduler tests can drive
// judgements and pauses.
func TestScriptSeesCallbacks(t *testing.T) {
	e := executortest.New("fake")
	e.Script = func(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		if cb.OnJudge(ctx, executor.ActionRequest{RequestID: "7"}) == executor.Accept {
			return executor.Result{Outcome: executor.Succeeded, SessionID: req.SessionID}, nil
		}
		return executor.Result{Outcome: executor.PausedForApproval}, nil
	}
	var pid int
	res, err := e.Run(context.Background(), executor.Request{Task: 3, SessionID: "s1"}, executor.Callbacks{
		Started: func(p int, _ time.Time) error { pid = p; return nil },
		Judge:   func(context.Context, executor.ActionRequest) executor.Verdict { return executor.Accept },
	})
	if err != nil || res.Outcome != executor.Succeeded || res.SessionID != "s1" || pid != executortest.FakePID {
		t.Fatalf("res = %+v, err = %v, pid = %d", res, err, pid)
	}
}
