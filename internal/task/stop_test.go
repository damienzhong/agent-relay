package task

import (
	"errors"
	"reflect"
	"testing"
)

func (e *env) stop(t *testing.T, in Intake) StopResult {
	t.Helper()
	res, err := e.s.Stop(e.ctx, StopInput{DedupKey: newKey(), BindingID: bindingOf(e, in.TaskID), TaskID: in.TaskID})
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	return res
}

func TestStopPendingRunEndsRoundAtOnce(t *testing.T) {
	e := newEnv(t)
	in := e.newTask(t, Codex)
	res := e.stop(t, in)
	if !res.RoundEnded || len(res.RunsToCancel) != 0 || res.Branch != in.Branch || res.Number != in.Number {
		t.Fatalf("%+v", res)
	}
	if s := e.str(t, `SELECT state FROM run WHERE id=?`, in.RunID); s != "cancelled" {
		t.Fatalf("run %s", s)
	}
	if s := e.roundState(t, in.RoundID); s != "not_done/cancelled" {
		t.Fatalf("round %s", s)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM task WHERE id=? AND cancel_requested_at IS NOT NULL`, in.TaskID); n != 1 {
		t.Fatal("cancel_requested_at not written")
	}
	if err := e.s.Claim(e.ctx, in.RunID, 1, e.clock.Now()); !errors.Is(err, ErrConflict) {
		t.Fatalf("claim after stop: %v", err)
	}
	if _, err := e.s.Stop(e.ctx, StopInput{BindingID: dingCodex, TaskID: in.TaskID}); !errors.Is(err, ErrNothingToStop) {
		t.Fatalf("second stop: %v", err)
	}
}

// Guard: a stop also ends the task's queued rounds as not_done(cancelled),
// and nothing starts afterwards.
func TestStopCancelsQueuedRoundsAndStartsNothing(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	q1, q2 := e.followUp(t, in.TaskID), e.followUp(t, in.TaskID)
	res := e.stop(t, in)
	if res.CancelledQueued != 2 || res.RoundEnded || !reflect.DeepEqual(res.RunsToCancel, []int64{in.RunID}) {
		t.Fatalf("%+v", res)
	}
	// The executor reports whatever the killed process looked like.
	f := e.finish(t, in.RunID, RunFailed)
	if f.RoundState != RoundNotDone || f.RoundReason != ReasonCancelled || f.Next.RoundID != 0 {
		t.Fatalf("%+v", f)
	}
	if s := e.str(t, `SELECT state FROM run WHERE id=?`, in.RunID); s != "cancelled" {
		t.Fatalf("run recorded as %s", s)
	}
	for _, id := range []int64{in.RoundID, q1.RoundID, q2.RoundID} {
		if s := e.roundState(t, id); s != "not_done/cancelled" {
			t.Fatalf("round %d: %s", id, s)
		}
		if p := e.str(t, `SELECT prompt FROM round WHERE id=?`, id); p != "" {
			t.Fatalf("round %d kept its prompt", id)
		}
	}
	if n := e.count(t, `SELECT COUNT(*) FROM run WHERE task_id=? AND state IN ('pending', 'running')`, in.TaskID); n != 0 {
		t.Fatalf("live runs after stop: %d", n)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM run WHERE task_id=?`, in.TaskID); n != 1 {
		t.Fatalf("runs=%d, a queued round started", n)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type='task_stopped'`); n != 1 {
		t.Fatalf("task_stopped audits=%d", n)
	}
	// Only queued rounds left (line was paused when the round ended): stop
	// cancels them too.
	e.finishFollowUpWhilePaused(t, in.TaskID)
}

func (e *env) finishFollowUpWhilePaused(t *testing.T, taskID int64) {
	t.Helper()
	f := e.followUp(t, taskID)
	e.claim(t, f.RunID)
	q := e.followUp(t, taskID)
	if _, err := e.s.PauseLine(e.ctx, lineKiro, PauseVersionUnverified); err != nil {
		t.Fatal(err)
	}
	e.finish(t, f.RunID, RunSucceeded)
	res, err := e.s.Stop(e.ctx, StopInput{BindingID: larkKiro, TaskID: taskID})
	if err != nil || res.CancelledQueued != 1 || res.RoundID != 0 {
		t.Fatalf("stop with only queued rounds: %+v %v", res, err)
	}
	if s := e.roundState(t, q.RoundID); s != "not_done/cancelled" {
		t.Fatalf("queued round %s", s)
	}
}

func TestStopRunningRunWaitsForExecutor(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	id := e.askNew(t, in.RunID)
	res := e.stop(t, in)
	if res.RoundEnded || !reflect.DeepEqual(res.RunsToCancel, []int64{in.RunID}) || !reflect.DeepEqual(res.ExpiredApprovals, []int64{id}) {
		t.Fatalf("%+v", res)
	}
	if s := e.str(t, `SELECT state || '/' || source FROM approval WHERE id=?`, id); s != "expired/stop" {
		t.Fatalf("approval %s", s)
	}
	if _, err := e.s.RequestApproval(e.ctx, ApprovalInput{RunID: in.RunID}); !errors.Is(err, ErrConflict) {
		t.Fatalf("approval while stopping: %v", err)
	}
	// Even a run that finished on its own records the stop.
	if f := e.finish(t, in.RunID, RunSucceeded); f.RoundState != RoundNotDone || f.RoundReason != ReasonCancelled {
		t.Fatalf("%+v", f)
	}
	// A follow-up after the stop starts a new round and clears the marker.
	out := e.followUp(t, in.TaskID)
	if out.RoundState != RoundAccepted {
		t.Fatalf("follow-up after stop: %+v", out)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM task WHERE id=? AND cancel_requested_at IS NULL`, in.TaskID); n != 1 {
		t.Fatal("cancel_requested_at not cleared")
	}
	e.claim(t, out.RunID)
}

func TestStopKiroPausedEndsRoundAtOnce(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	id := e.askNew(t, in.RunID)
	e.finish(t, in.RunID, RunPausedForApproval)
	res := e.stop(t, in)
	if !res.RoundEnded || len(res.RunsToCancel) != 0 {
		t.Fatalf("%+v", res)
	}
	if d, _ := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton}); d.Applied || d.Source != SourceStop {
		t.Fatalf("decision after stop: %+v", d)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM run WHERE approval_id=?`, id); n != 0 {
		t.Fatal("continuation after stop")
	}
}

// Kiro decided while running, then stopped: the paused finish must not
// insert the continuation.
func TestStopAfterKiroDecisionBeforePause(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	id := e.askNew(t, in.RunID)
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	e.stop(t, in)
	f := e.finish(t, in.RunID, RunPausedForApproval)
	if f.ContinueRunID != 0 || f.RoundState != RoundNotDone || f.RoundReason != ReasonCancelled {
		t.Fatalf("%+v", f)
	}
}

func TestStopFromOtherChatOrRedeliveredIsIgnored(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	if _, err := e.s.Stop(e.ctx, StopInput{DedupKey: newKey(), BindingID: dingCodex, TaskID: in.TaskID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stop from another chat: %v", err)
	}
	if s := e.roundState(t, in.RoundID); s != RoundRunning {
		t.Fatalf("round %s", s)
	}
	key := newKey()
	if _, err := e.s.Stop(e.ctx, StopInput{DedupKey: key, BindingID: larkKiro, TaskID: in.TaskID}); err != nil {
		t.Fatal(err)
	}
	e.finish(t, in.RunID, RunCancelled)
	next := e.followUp(t, in.TaskID)
	res, err := e.s.Stop(e.ctx, StopInput{DedupKey: key, BindingID: larkKiro, TaskID: in.TaskID})
	if err != nil || !res.Duplicate {
		t.Fatalf("redelivered stop: %+v %v", res, err)
	}
	if s := e.roundState(t, next.RoundID); s != RoundAccepted {
		t.Fatalf("redelivered stop hit the new round: %s", s)
	}
}

// A timeout takes the stop path for the active round only; the next queued
// round is promoted when it ends.
func TestTimeOutKeepsQueuedRounds(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	q := e.followUp(t, in.TaskID)
	res, err := e.s.TimeOut(e.ctx, in.RoundID)
	if err != nil || !reflect.DeepEqual(res.RunsToCancel, []int64{in.RunID}) || res.CancelledQueued != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := e.s.TimeOut(e.ctx, in.RoundID); !errors.Is(err, ErrConflict) {
		t.Fatalf("second timeout: %v", err)
	}
	f := e.finish(t, in.RunID, RunCancelled)
	if f.RoundState != RoundNotDone || f.RoundReason != ReasonTimedOut || f.Next.RoundID != q.RoundID {
		t.Fatalf("%+v", f)
	}
	if s := e.str(t, `SELECT state FROM run WHERE id=?`, in.RunID); s != "timed_out" {
		t.Fatalf("run %s", s)
	}
}
