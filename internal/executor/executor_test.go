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
	if j := cb.OnJudge(context.Background(), executor.ActionRequest{}); j != (executor.Judgement{Verdict: executor.Decline}) {
		t.Fatalf("judgement = %+v, want a plain decline", j)
	}
	if err := cb.OnStarted(1, time.Now()); err != nil {
		t.Fatal(err)
	}
	cb.OnStep(executor.Step{Text: "x"})
	cb.OnOutput()
}

// A verdict the executors do not know is a decline, and only a decline
// can pause the round.
func TestJudgementIsNormalized(t *testing.T) {
	for _, c := range []struct {
		in, want executor.Judgement
	}{
		{executor.Judgement{Verdict: "allow", Message: "m"}, executor.Judgement{Verdict: executor.Decline, Message: "m"}},
		{executor.Judgement{}, executor.Judgement{Verdict: executor.Decline}},
		{executor.Judgement{Verdict: executor.Accept, Paused: true}, executor.Judgement{Verdict: executor.Accept}},
		{executor.Judgement{Verdict: executor.Cancel, Paused: true, Message: "m"}, executor.Judgement{Verdict: executor.Cancel, Message: "m"}},
		{executor.Judgement{Verdict: executor.Decline, Paused: true, Message: "m"}, executor.Judgement{Verdict: executor.Decline, Paused: true, Message: "m"}},
	} {
		cb := executor.Callbacks{Judge: func(context.Context, executor.ActionRequest) executor.Judgement { return c.in }}
		if got := cb.OnJudge(context.Background(), executor.ActionRequest{}); got != c.want {
			t.Errorf("OnJudge(%+v) = %+v, want %+v", c.in, got, c.want)
		}
	}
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
// anything Plan does not cover.
func TestScriptSeesCallbacks(t *testing.T) {
	e := executortest.New("fake")
	e.Script = func(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		if cb.OnJudge(ctx, executor.ActionRequest{RequestID: "7"}).Verdict == executor.Accept {
			return executor.Result{Outcome: executor.Succeeded, SessionID: req.SessionID}, nil
		}
		return executor.Result{Outcome: executor.PausedForApproval}, nil
	}
	var pid int
	res, err := e.Run(context.Background(), executor.Request{Task: 3, SessionID: "s1"}, executor.Callbacks{
		Started: func(p int, _ time.Time) error { pid = p; return nil },
		Judge: func(context.Context, executor.ActionRequest) executor.Judgement {
			return executor.Judgement{Verdict: executor.Accept}
		},
	})
	if err != nil || res.Outcome != executor.Succeeded || res.SessionID != "s1" || pid != executortest.FakePID {
		t.Fatalf("res = %+v, err = %v, pid = %d", res, err, pid)
	}
}
