package task

import (
	"errors"
	"testing"
)

func TestFinishRunRoundOutcome(t *testing.T) {
	cases := []struct {
		in     FinishInput
		state  string
		reason string
	}{
		{FinishInput{State: RunSucceeded, Credits: 0.25}, RoundDone, ""},
		{FinishInput{State: RunFailed, ErrorCode: "exit_1"}, RoundNotDone, ReasonFailed},
		{FinishInput{State: RunTimedOut}, RoundNotDone, ReasonTimedOut},
		{FinishInput{State: RunCancelled}, RoundNotDone, ReasonCancelled},
		{FinishInput{State: RunInterrupted}, RoundNotDone, ReasonInterrupted},
		{FinishInput{State: RunFailed, NeedsOwner: true}, RoundNeedsOwner, ""},
		{FinishInput{State: RunPausedForApproval}, RoundNotDone, ReasonFailed}, // paused without asking
	}
	e := newEnv(t)
	for _, c := range cases {
		in := e.running(t, Kiro)
		got, err := e.s.FinishRun(e.ctx, in.RunID, c.in)
		if err != nil {
			t.Fatal(err)
		}
		if got.RoundState != c.state || got.RoundReason != c.reason {
			t.Fatalf("%+v: got %+v", c.in, got)
		}
		row := e.str(t, `SELECT state || '/' || COALESCE(reason, '') || '/' || COALESCE(prompt, '<nil>') || '/' || credits FROM round WHERE id=?`, in.RoundID)
		if want := c.state + "/" + c.reason + "/<nil>/" + map[bool]string{true: "0.25", false: "0.0"}[c.in.Credits > 0]; row != want {
			t.Fatalf("%+v: round row %s, want %s", c.in, row, want)
		}
		if s := e.str(t, `SELECT state FROM run WHERE id=?`, in.RunID); s != string(c.in.State) {
			t.Fatalf("run state %s", s)
		}
		if _, err := e.s.FinishRun(e.ctx, in.RunID, c.in); !errors.Is(err, ErrConflict) {
			t.Fatalf("second finish: %v", err)
		}
	}
	if _, err := e.s.FinishRun(e.ctx, 1, FinishInput{State: "running"}); err == nil {
		t.Fatal("non-final state accepted")
	}
	codex := e.running(t, Codex)
	if _, err := e.s.FinishRun(e.ctx, codex.RunID, FinishInput{State: RunPausedForApproval}); err == nil {
		t.Fatal("Codex run paused for approval")
	}
}

// A round that ends while its approval is still pending (the executor did
// not wait) expires the approval, so a late click cannot grant anything.
func TestRoundEndExpiresPendingApproval(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	id := e.askNew(t, in.RunID)
	e.finish(t, in.RunID, RunSucceeded)
	if s := e.str(t, `SELECT state || '/' || source FROM approval WHERE id=?`, id); s != "expired/stop" {
		t.Fatalf("approval %s", s)
	}
	d, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton})
	if err != nil || d.Applied {
		t.Fatalf("late click: %+v %v", d, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM round WHERE id=? AND grant_approval_id IS NULL`, in.RoundID); n != 1 {
		t.Fatal("ended round got a grant")
	}
}

func TestPendingRunsListsUnclaimedRuns(t *testing.T) {
	e := newEnv(t)
	a, b := e.newTask(t, Kiro), e.newTask(t, Codex)
	e.claim(t, a.RunID)
	got, err := e.s.PendingRuns(e.ctx)
	if err != nil || len(got) != 1 || got[0].RunID != b.RunID || got[0].Kind != RunKindStart || got[0].TaskID != b.TaskID {
		t.Fatalf("%+v %v", got, err)
	}
}
