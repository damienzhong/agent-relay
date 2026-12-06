package task

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestStopPendingRunEndsRoundAtOnce(t *testing.T) {
	e := newEnv(t)
	in := e.newTask(t, Codex)
	res, err := e.s.Stop(e.ctx, in.TaskID, ReasonCancelled)
	if err != nil || !res.RoundEnded || len(res.RunsToCancel) != 0 || res.Branch != in.Branch {
		t.Fatalf("%+v err=%v", res, err)
	}
	if s := e.str(t, `SELECT state FROM run WHERE id=?`, in.RunID); s != "cancelled" {
		t.Fatalf("run %s", s)
	}
	if s := e.str(t, `SELECT state || '/' || reason FROM round WHERE id=?`, in.RoundID); s != "not_done/cancelled" {
		t.Fatalf("round %s", s)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM task WHERE id=? AND cancel_requested_at IS NOT NULL`, in.TaskID); n != 1 {
		t.Fatal("cancel_requested_at not written")
	}
	if err := e.s.Claim(e.ctx, in.RunID, 1, e.clock.Now()); !errors.Is(err, ErrConflict) {
		t.Fatalf("claim after stop: %v", err)
	}
	if _, err := e.s.Stop(e.ctx, in.TaskID, ReasonCancelled); !errors.Is(err, ErrNoActiveRound) {
		t.Fatalf("second stop: %v", err)
	}
}

func TestStopRunningRunWaitsForExecutor(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	id := e.ask(t, in.RunID, "fp")
	res, err := e.s.Stop(e.ctx, in.TaskID, ReasonCancelled)
	if err != nil || res.RoundEnded || !reflect.DeepEqual(res.RunsToCancel, []int64{in.RunID}) ||
		!reflect.DeepEqual(res.ExpiredApprovals, []int64{id}) {
		t.Fatalf("%+v err=%v", res, err)
	}
	if s := e.str(t, `SELECT state || '/' || source FROM approval WHERE id=?`, id); s != "expired/stop" {
		t.Fatalf("approval %s", s)
	}
	if _, err := e.s.RequestApproval(e.ctx, ApprovalInput{RunID: in.RunID, Fingerprint: "fp2"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("approval while stopping: %v", err)
	}
	// The executor reports whatever the killed process looked like; the
	// round records the stop.
	f := e.finish(t, in.RunID, RunFailed)
	if f.RoundState != RoundNotDone || f.RoundReason != ReasonCancelled {
		t.Fatalf("%+v", f)
	}
	// Follow-up after a stop starts a new round and clears the stop marker.
	out, err := e.s.FollowUp(e.ctx, FollowUpInput{DedupKey: newKey(), TaskID: in.TaskID, Prompt: "again"})
	if err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM task WHERE id=? AND cancel_requested_at IS NULL`, in.TaskID); n != 1 {
		t.Fatal("cancel_requested_at not cleared")
	}
	if err := e.s.Claim(e.ctx, out.RunID, 2, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestStopKiroPausedEndsRoundAtOnce(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	id := e.ask(t, in.RunID, "fp")
	e.finish(t, in.RunID, RunPausedForApproval)
	res, err := e.s.Stop(e.ctx, in.TaskID, ReasonCancelled)
	if err != nil || !res.RoundEnded || len(res.RunsToCancel) != 0 {
		t.Fatalf("%+v err=%v", res, err)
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
	id := e.ask(t, in.RunID, "fp")
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Stop(e.ctx, in.TaskID, ReasonCancelled); err != nil {
		t.Fatal(err)
	}
	f := e.finish(t, in.RunID, RunPausedForApproval)
	if f.ContinueRunID != 0 || f.RoundState != RoundNotDone || f.RoundReason != ReasonCancelled {
		t.Fatalf("%+v", f)
	}
}

func TestStopTimedOut(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	if _, err := e.s.Stop(e.ctx, in.TaskID, ReasonTimedOut); err != nil {
		t.Fatal(err)
	}
	if f := e.finish(t, in.RunID, RunCancelled); f.RoundReason != ReasonTimedOut {
		t.Fatalf("%+v", f)
	}
	if _, err := e.s.Stop(e.ctx, in.TaskID, "failed"); err == nil {
		t.Fatal("invalid reason accepted")
	}
}

func (e *env) elapsed(t *testing.T, roundID int64) time.Duration {
	t.Helper()
	d, err := e.s.Elapsed(e.ctx, roundID)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (e *env) overLimit(t *testing.T) []int64 {
	t.Helper()
	ids, err := e.s.RoundsOverLimit(e.ctx, RunLimit)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// Guard: run 20 minutes, wait 40 minutes for approval, run 5 more: 25
// minutes of run time, not over the limit.
func TestClockExcludesApprovalWaitCodex(t *testing.T) {
	e := newEnv(t)
	in := e.newTask(t, Codex)
	e.clock.Advance(3 * time.Minute) // accepted, not yet running: not counted
	if err := e.s.Claim(e.ctx, in.RunID, 1, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(20 * time.Minute)
	id := e.ask(t, in.RunID, "fp")
	e.clock.Advance(40 * time.Minute)
	if got := e.elapsed(t, in.RoundID); got != 20*time.Minute {
		t.Fatalf("elapsed while waiting %v", got)
	}
	if ids := e.overLimit(t); len(ids) != 0 {
		t.Fatalf("over limit while waiting: %v", ids)
	}
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(5 * time.Minute)
	if got := e.elapsed(t, in.RoundID); got != 25*time.Minute {
		t.Fatalf("elapsed %v, want 25m", got)
	}
	if ids := e.overLimit(t); len(ids) != 0 {
		t.Fatalf("timed out after 25m of run time: %v", ids)
	}
	e.clock.Advance(6 * time.Minute)
	if ids := e.overLimit(t); !reflect.DeepEqual(ids, []int64{in.RoundID}) {
		t.Fatalf("31m of run time not reported: %v", ids)
	}
	e.finish(t, in.RunID, RunSucceeded)
	if got := e.elapsed(t, in.RoundID); got != 31*time.Minute {
		t.Fatalf("final elapsed %v", got)
	}
	if ids := e.overLimit(t); len(ids) != 0 {
		t.Fatalf("ended round reported: %v", ids)
	}
}

func TestClockExcludesApprovalWaitKiro(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	e.clock.Advance(20 * time.Minute)
	id := e.ask(t, in.RunID, "fp")
	e.clock.Advance(1 * time.Minute)
	e.finish(t, in.RunID, RunPausedForApproval)
	e.clock.Advance(39 * time.Minute)
	d, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.Claim(e.ctx, d.ContinueRunID, 2, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(5 * time.Minute)
	if got := e.elapsed(t, in.RoundID); got != 25*time.Minute {
		t.Fatalf("elapsed %v, want 25m", got)
	}
	if ids := e.overLimit(t); len(ids) != 0 {
		t.Fatalf("timed out: %v", ids)
	}
}

// Guard: after a restart running runs are interrupted and never restarted,
// old approvals cannot be decided, and pending runs start once.
func TestRecoverAfterRestart(t *testing.T) {
	e := newEnv(t)
	codex := e.running(t, Codex)
	codexApproval := e.ask(t, codex.RunID, "fp")
	kiro := e.running(t, Kiro)
	kiroApproval := e.ask(t, kiro.RunID, "fp")
	e.finish(t, kiro.RunID, RunPausedForApproval)
	plain := e.running(t, Kiro)
	queued := e.newTask(t, Codex)
	done := e.running(t, Codex)
	e.finish(t, done.RunID, RunSucceeded)

	// The restarted process opens a fresh Store on the same database.
	s2 := New(e.db, e.clock.Now)
	rec, err := s2.Recover(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.Interrupted, []int64{codex.RunID, plain.RunID}) ||
		!reflect.DeepEqual(rec.ExpiredApprovals, []int64{codexApproval, kiroApproval}) ||
		!reflect.DeepEqual(rec.PendingRuns, []int64{queued.RunID}) {
		t.Fatalf("%+v", rec)
	}
	for _, r := range []Intake{codex, kiro, plain} {
		if s := e.str(t, `SELECT state || '/' || reason FROM round WHERE id=?`, r.RoundID); s != "not_done/interrupted" {
			t.Fatalf("round %d: %s", r.RoundID, s)
		}
	}
	if s := e.str(t, `SELECT state FROM round WHERE id=?`, done.RoundID); s != RoundDone {
		t.Fatalf("finished round changed: %s", s)
	}
	for _, id := range []int64{codexApproval, kiroApproval} {
		d, err := s2.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton, DedupKey: newKey()})
		if err != nil || d.Applied || d.State != Expired || d.Source != SourceRestart {
			t.Fatalf("click after restart: %+v err=%v", d, err)
		}
	}
	if n := e.count(t, `SELECT COUNT(*) FROM run WHERE approval_id IS NOT NULL`); n != 0 {
		t.Fatal("continuation started after restart")
	}
	if _, ok, _ := s2.TakeReply(e.ctx, codexApproval); ok {
		t.Fatal("reply queued after restart")
	}
	for _, id := range rec.Interrupted {
		if err := s2.Claim(e.ctx, id, 7, e.clock.Now()); !errors.Is(err, ErrConflict) {
			t.Fatalf("interrupted run %d restarted: %v", id, err)
		}
	}
	// Recover is idempotent before the pending run starts.
	again, err := s2.Recover(e.ctx)
	if err != nil || len(again.Interrupted) != 0 || len(again.ExpiredApprovals) != 0 ||
		!reflect.DeepEqual(again.PendingRuns, []int64{queued.RunID}) {
		t.Fatalf("second recover: %+v err=%v", again, err)
	}
	errs := parallel(4, func(i int) error { return s2.Claim(e.ctx, queued.RunID, 100+i, e.clock.Now()) })
	started := 0
	for _, err := range errs {
		if err == nil {
			started++
		} else if !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	}
	if started != 1 {
		t.Fatalf("pending run started %d times", started)
	}
	// Interrupted tasks continue with a follow-up.
	if _, err := s2.FollowUp(e.ctx, FollowUpInput{DedupKey: newKey(), TaskID: codex.TaskID, Prompt: "continue"}); err != nil {
		t.Fatal(err)
	}
}
