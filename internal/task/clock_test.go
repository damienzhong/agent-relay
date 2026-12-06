package task

import (
	"reflect"
	"testing"
	"time"
)

func (e *env) active(t *testing.T, roundID int64) time.Duration {
	t.Helper()
	d, err := e.s.ActiveTime(e.ctx, roundID)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (e *env) timedOut(t *testing.T) []TimedOutRound {
	t.Helper()
	r, err := e.s.TimedOutRounds(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// output advances the clock by total in steps, with one output line after
// each step.
func (e *env) output(t *testing.T, runID int64, total, step time.Duration) {
	t.Helper()
	for d := time.Duration(0); d < total; d += step {
		e.clock.Advance(step)
		if err := e.s.RecordOutput(e.ctx, runID); err != nil {
			t.Fatal(err)
		}
	}
}

// Guard: five hours with steady output is not a timeout.
func TestClockSteadyOutputFiveHoursDoesNotTimeOut(t *testing.T) {
	e := newEnv(t)
	in := e.newTask(t, Kiro)
	e.clock.Advance(3 * time.Minute) // accepted, not yet running: not counted
	e.claim(t, in.RunID)
	e.output(t, in.RunID, 5*time.Hour, 10*time.Minute)
	if got := e.active(t, in.RoundID); got != 5*time.Hour {
		t.Fatalf("active %v, want 5h", got)
	}
	if r := e.timedOut(t); len(r) != 0 {
		t.Fatalf("timed out: %+v", r)
	}
}

// Guard: 31 minutes without output is a timeout.
func TestClockThirtyOneMinutesWithoutOutputTimesOut(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	e.output(t, in.RunID, 20*time.Minute, 5*time.Minute)
	e.clock.Advance(29 * time.Minute)
	if r := e.timedOut(t); len(r) != 0 {
		t.Fatalf("timed out after 29m of silence: %+v", r)
	}
	e.clock.Advance(2 * time.Minute)
	want := []TimedOutRound{{RoundID: in.RoundID, TaskID: in.TaskID, Kind: TimeoutNoOutput}}
	if r := e.timedOut(t); !reflect.DeepEqual(r, want) {
		t.Fatalf("got %+v, want %+v", r, want)
	}
	if _, err := e.s.TimeOut(e.ctx, in.RoundID); err != nil {
		t.Fatal(err)
	}
	if r := e.timedOut(t); len(r) != 0 {
		t.Fatalf("round being stopped listed again: %+v", r)
	}
	if f := e.finish(t, in.RunID, RunCancelled); f.RoundReason != ReasonTimedOut {
		t.Fatalf("%+v", f)
	}
}

// Guard: a Codex turn held on an approval for 40 minutes counts neither as
// run time nor as silence; the clock restarts when the wait ends.
func TestClockCodexApprovalWaitNotCounted(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	e.output(t, in.RunID, 20*time.Minute, 4*time.Minute)
	id := e.askNew(t, in.RunID)
	if err := e.s.EnterApprovalWait(e.ctx, in.RunID); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(40 * time.Minute)
	if err := e.s.RecordOutput(e.ctx, in.RunID); err != nil { // notifications while held do not restart it
		t.Fatal(err)
	}
	if got := e.active(t, in.RoundID); got != 20*time.Minute {
		t.Fatalf("active while waiting %v", got)
	}
	if r := e.timedOut(t); len(r) != 0 {
		t.Fatalf("timed out while waiting: %+v", r)
	}
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.LeaveApprovalWait(e.ctx, in.RunID); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(29 * time.Minute)
	if r := e.timedOut(t); len(r) != 0 {
		t.Fatalf("silence counted from before the wait: %+v", r)
	}
	if got := e.active(t, in.RoundID); got != 49*time.Minute {
		t.Fatalf("active %v, want 49m", got)
	}
	e.finish(t, in.RunID, RunSucceeded)
	e.clock.Advance(time.Hour)
	if got := e.active(t, in.RoundID); got != 49*time.Minute {
		t.Fatalf("ended round kept counting: %v", got)
	}
}

// Guard: steady output for 6 hours and 1 minute is a timeout.
func TestClockSixHoursOneMinuteTimesOut(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	e.output(t, in.RunID, 6*time.Hour, 10*time.Minute)
	if r := e.timedOut(t); len(r) != 0 {
		t.Fatalf("timed out at exactly 6h: %+v", r)
	}
	e.output(t, in.RunID, time.Minute, time.Minute)
	want := []TimedOutRound{{RoundID: in.RoundID, TaskID: in.TaskID, Kind: TimeoutTotal}}
	if r := e.timedOut(t); !reflect.DeepEqual(r, want) {
		t.Fatalf("got %+v, want %+v", r, want)
	}
}

// Kiro: after the approval request the model keeps running and that time
// counts (also for silence); between the paused run and the continuation
// nothing runs and nothing counts.
func TestClockKiroCountsUntilRunEnds(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	e.clock.Advance(10 * time.Minute)
	id := e.askNew(t, in.RunID)
	e.clock.Advance(2 * time.Minute)
	if got := e.active(t, in.RoundID); got != 12*time.Minute {
		t.Fatalf("active %v, want 12m", got)
	}
	e.finish(t, in.RunID, RunPausedForApproval)
	e.clock.Advance(45 * time.Minute)
	if r := e.timedOut(t); len(r) != 0 {
		t.Fatalf("timed out between runs: %+v", r)
	}
	d, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton})
	if err != nil {
		t.Fatal(err)
	}
	e.claim(t, d.ContinueRunID)
	e.clock.Advance(5 * time.Minute)
	if got := e.active(t, in.RoundID); got != 17*time.Minute {
		t.Fatalf("active %v, want 17m", got)
	}
	e.clock.Advance(26 * time.Minute)
	if r := e.timedOut(t); len(r) != 1 || r[0].Kind != TimeoutNoOutput {
		t.Fatalf("31m silence in the continuation: %+v", r)
	}
}
