package executortest_test

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/executortest"
)

func action(id string) executor.ActionRequest { return executor.ActionRequest{RequestID: id} }

// judgeBy answers each action by its RequestID.
func judgeBy(answers map[string]executor.Judgement) func(context.Context, executor.ActionRequest) executor.Judgement {
	return func(_ context.Context, req executor.ActionRequest) executor.Judgement { return answers[req.RequestID] }
}

func TestDefaultPlan(t *testing.T) {
	e := executortest.New("kiro")
	var outputs atomic.Int32
	var steps []string
	res, err := e.Run(context.Background(), executor.Request{Task: 4, Prompt: "read README"}, executor.Callbacks{
		Output: func() { outputs.Add(1) },
		Step:   func(s executor.Step) { steps = append(steps, s.Text) },
	})
	want := executor.Result{Outcome: executor.Succeeded, Reply: "kiro: read README", SessionID: "kiro-session-4"}
	if err != nil || !reflect.DeepEqual(res, want) {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if outputs.Load() != 1 || !reflect.DeepEqual(steps, []string{"reading"}) {
		t.Fatalf("outputs = %d, steps = %v", outputs.Load(), steps)
	}
}

// Accept and Decline go on, a Paused decline ends the run the Kiro way,
// and the fake records what each action got, messages included.
func TestPlanPausesForApproval(t *testing.T) {
	e := executortest.New("kiro")
	e.Plan.Actions = []executor.ActionRequest{action("ok"), action("deny"), action("ask"), action("never")}
	answers := map[string]executor.Judgement{
		"ok":   {Verdict: executor.Accept},
		"deny": {Verdict: executor.Decline, Message: "这一步不能做"},
		"ask":  {Verdict: executor.Decline, Paused: true, Message: "这一步要主人确认"},
	}
	res, err := e.Run(context.Background(), executor.Request{Task: 1, SessionID: "s"}, executor.Callbacks{Judge: judgeBy(answers)})
	if err != nil || res.Outcome != executor.PausedForApproval || res.SessionID != "s" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	want := []executor.Judgement{answers["ok"], answers["deny"], answers["ask"]}
	if got := e.Judged(); !reflect.DeepEqual(got, want) {
		t.Fatalf("judged = %+v", got)
	}
}

func TestPlanCancelVerdictStops(t *testing.T) {
	e := executortest.New("codex")
	e.Plan.Actions = []executor.ActionRequest{action("stop"), action("never")}
	res, _ := e.Run(context.Background(), executor.Request{}, executor.Callbacks{
		Judge: judgeBy(map[string]executor.Judgement{"stop": {Verdict: executor.Cancel}}),
	})
	if res.Outcome != executor.Cancelled || len(e.Judged()) != 1 {
		t.Fatalf("res = %+v, judged = %+v", res, e.Judged())
	}
}

// Without a judge the fake's actions are declined and the run goes on.
func TestPlanWithoutJudge(t *testing.T) {
	e := executortest.New("codex")
	e.Plan.Actions = []executor.ActionRequest{action("a")}
	res, _ := e.Run(context.Background(), executor.Request{}, executor.Callbacks{})
	if res.Outcome != executor.Succeeded || !reflect.DeepEqual(e.Judged(), []executor.Judgement{{Verdict: executor.Decline}}) {
		t.Fatalf("res = %+v, judged = %+v", res, e.Judged())
	}
}

// A blocked run holds until it is cancelled; a judge that blocks (Codex
// "ask first") holds it the same way.
func TestPlanBlocksUntilCancelled(t *testing.T) {
	for _, blockInJudge := range []bool{false, true} {
		e := executortest.New("codex")
		e.Plan.Block = !blockInJudge
		started := make(chan struct{})
		cb := executor.Callbacks{Started: func(int, time.Time) error { close(started); return nil }}
		if blockInJudge {
			e.Plan.Actions = []executor.ActionRequest{action("ask")}
			cb.Judge = func(ctx context.Context, _ executor.ActionRequest) executor.Judgement {
				<-ctx.Done()
				return executor.Judgement{Verdict: executor.Cancel}
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan executor.Result, 1)
		go func() {
			res, _ := e.Run(ctx, executor.Request{}, cb)
			done <- res
		}()
		<-started
		select {
		case res := <-done:
			t.Fatalf("returned before cancel: %+v", res)
		case <-time.After(100 * time.Millisecond):
		}
		cancel()
		if res := <-done; res.Outcome != executor.Cancelled {
			t.Fatalf("block in judge %v: res = %+v", blockInJudge, res)
		}
	}
}

// Result fields come back as set; Err means no work was done.
func TestPlanResultAndErr(t *testing.T) {
	e := executortest.New("kiro")
	e.Plan.Steps = []string{}
	e.Plan.Result = executor.Result{
		Outcome:     executor.Failed,
		Reply:       "r",
		Test:        &executor.TestResult{Command: "go test", ExitCode: 1},
		ErrorCode:   "e",
		NeedsOwner:  executor.LoginExpired,
		Credits:     0.25,
		Undelivered: []string{"m"},
	}
	var outputs int
	res, err := e.Run(context.Background(), executor.Request{Task: 2}, executor.Callbacks{Output: func() { outputs++ }})
	want := e.Plan.Result
	want.SessionID = "kiro-session-2"
	if err != nil || !reflect.DeepEqual(res, want) || outputs != 0 {
		t.Fatalf("res = %+v, err = %v, outputs = %d", res, err, outputs)
	}

	boom := errors.New("boom")
	e.Plan = executortest.Plan{Err: boom}
	if _, err := e.Run(context.Background(), executor.Request{}, executor.Callbacks{}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if n := len(e.Requests()); n != 2 {
		t.Fatalf("recorded %d requests", n)
	}
}
