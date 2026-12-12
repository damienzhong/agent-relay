package task

import (
	"errors"
	"testing"
	"time"
)

func (e *env) ask(t *testing.T, runID int64) Requested {
	t.Helper()
	r, err := e.s.RequestApproval(e.ctx, ApprovalInput{RunID: runID, RuleID: "push.proxy", Summary: "git push", Proxied: true})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) askNew(t *testing.T, runID int64) int64 {
	t.Helper()
	r := e.ask(t, runID)
	if r.Granted || r.Busy || r.ApprovalID == 0 {
		t.Fatalf("want a new approval, got %+v", r)
	}
	return r.ApprovalID
}

func TestRequestApprovalWaitsWithoutExpiry(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	r := e.ask(t, in.RunID)
	if s := e.roundState(t, in.RoundID); s != RoundWaitingApproval {
		t.Fatalf("round %s", s)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM approval WHERE id=? AND expires_at=?`, r.ApprovalID, NoExpiry); n != 1 {
		t.Fatal("expires_at is not NoExpiry")
	}
	if s := e.str(t, `SELECT proxied || '/' || rule_id FROM approval WHERE id=?`, r.ApprovalID); s != "1/push.proxy" {
		t.Fatalf("approval row %s", s)
	}
	if _, err := e.s.RequestApproval(e.ctx, ApprovalInput{RunID: e.newTask(t, Codex).RunID}); !errors.Is(err, ErrConflict) {
		t.Fatalf("approval on pending run: %v", err)
	}
	for _, d := range []Decision{Approved, Expired} {
		if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: r.ApprovalID, Decision: d, Source: SourceTimeout}); err == nil {
			t.Fatalf("a timeout decided %s", d)
		}
	}
	if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type='approval_requested' AND rule_id='push.proxy'`); n != 1 {
		t.Fatalf("approval_requested audits=%d", n)
	}
}

// Guard: one round has at most one pending approval. Concurrent "ask first"
// actions (Codex main thread and a sub-agent) create one approval; the rest
// are Busy and wait. After a decline the next one creates a new approval.
// Kiro sees Busy too and is told to end the round.
func TestOnePendingApprovalPerRound(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	results := make([]Requested, 5)
	errs := parallel(5, func(i int) error {
		var err error
		results[i], err = e.s.RequestApproval(e.ctx, ApprovalInput{RunID: in.RunID, RuleID: "deps.add", ExecutorRequestID: "rpc"})
		return err
	})
	created, busy := 0, 0
	var id int64
	for i, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
		if results[i].Busy {
			busy++
		} else {
			created++
			id = results[i].ApprovalID
		}
	}
	if created != 1 || busy != 4 {
		t.Fatalf("created=%d busy=%d", created, busy)
	}
	for _, r := range results {
		if r.ApprovalID != id {
			t.Fatalf("busy result points at %d, want %d", r.ApprovalID, id)
		}
	}
	if n := e.count(t, `SELECT COUNT(*) FROM approval WHERE round_id=?`, in.RoundID); n != 1 {
		t.Fatalf("approvals=%d", n)
	}
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Declined, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	if next := e.askNew(t, in.RunID); next == id {
		t.Fatal("decline reused the approval")
	}
	kiro := e.running(t, Kiro)
	first := e.askNew(t, kiro.RunID)
	if r := e.ask(t, kiro.RunID); !r.Busy || r.ApprovalID != first {
		t.Fatalf("Kiro second ask: %+v", r)
	}
}

type contender struct {
	name string
	call func() (applied bool, err error)
}

func decider(e *env, id int64, d Decision, src Source, key string) func() (bool, error) {
	return func() (bool, error) {
		r, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: d, Source: src, DedupKey: key})
		return r.Applied, err
	}
}

func stopper(e *env, in Intake) func() (bool, error) {
	return func() (bool, error) {
		r, err := e.s.Stop(e.ctx, StopInput{DedupKey: newKey(), BindingID: bindingOf(e, in.TaskID), TaskID: in.TaskID})
		return len(r.ExpiredApprovals) == 1, err
	}
}

func bindingOf(e *env, taskID int64) int64 {
	var b int64
	e.db.QueryRow(`SELECT binding_id FROM task WHERE id=?`, taskID).Scan(&b)
	return b
}

// race runs all contenders at once and returns the names that applied.
func race(t *testing.T, cs []contender) []string {
	t.Helper()
	applied := make([]bool, len(cs))
	errs := parallel(len(cs), func(i int) error {
		var err error
		applied[i], err = cs[i].call()
		return err
	})
	var won []string
	for i, err := range errs {
		if err != nil {
			t.Fatalf("%s: %v", cs[i].name, err)
		}
		if applied[i] {
			won = append(won, cs[i].name)
		}
	}
	return won
}

// Guard (Codex): two button clicks, a duplicate callback, a reply and a
// stop arrive at once; exactly one applies and the executor
// gets at most one reply (none when the stop won).
func TestCodexConcurrentDecisionsApplyOnceAndReplyOnce(t *testing.T) {
	for iter := 0; iter < 5; iter++ {
		e := newEnv(t)
		in := e.running(t, Codex)
		id := e.askNew(t, in.RunID)
		k1, k2 := newKey(), newKey()
		won := race(t, []contender{
			{"approve", decider(e, id, Approved, SourceButton, k1)},
			{"approve-dup", decider(e, id, Approved, SourceButton, k1)},
			{"decline", decider(e, id, Declined, SourceButton, k2)},
			{"reply", decider(e, id, Approved, SourceReply, "")},
			{"stop", stopper(e, in)},
		})
		if len(won) != 1 {
			t.Fatalf("applied by %v, want exactly one", won)
		}
		wantReplies := 1
		if won[0] == "stop" {
			wantReplies = 0
		}
		if n := e.count(t, `SELECT COUNT(*) FROM approval WHERE id=? AND state<>'pending' AND decided_at IS NOT NULL`, id); n != 1 {
			t.Fatal("approval not decided")
		}
		if n := e.count(t, `SELECT COUNT(*) FROM inbound_event WHERE dedup_key IN (?, ?)`, k1, k2); n != 2 {
			t.Fatalf("decision events=%d", n)
		}
		if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type='approval_decided'`); n != 1 {
			t.Fatalf("approval_decided audits=%d", n)
		}
		takes := make([]bool, 5)
		parallel(5, func(i int) error {
			var err error
			_, takes[i], err = e.s.TakeReply(e.ctx, id)
			return err
		})
		got := 0
		for _, ok := range takes {
			if ok {
				got++
			}
		}
		if got != wantReplies {
			t.Fatalf("winner %s: replies taken %d times, want %d", won[0], got, wantReplies)
		}
	}
}

// Guard (Kiro): decisions and a stop racing after the run paused produce at
// most one continuation run (none when the stop won).
func TestKiroConcurrentDecisionsOneContinuation(t *testing.T) {
	for iter := 0; iter < 5; iter++ {
		e := newEnv(t)
		in := e.running(t, Kiro)
		id := e.askNew(t, in.RunID)
		if f := e.finish(t, in.RunID, RunPausedForApproval); f.RoundState != RoundWaitingApproval || f.ContinueRunID != 0 {
			t.Fatalf("paused: %+v", f)
		}
		k := newKey()
		won := race(t, []contender{
			{"approve", decider(e, id, Approved, SourceButton, k)},
			{"approve-dup", decider(e, id, Approved, SourceButton, k)},
			{"decline", decider(e, id, Declined, SourceReply, newKey())},
			{"stop", stopper(e, in)},
		})
		if len(won) != 1 {
			t.Fatalf("applied by %v", won)
		}
		want := 1
		if won[0] == "stop" {
			want = 0
		}
		if n := e.count(t, `SELECT COUNT(*) FROM run WHERE approval_id=? AND kind='approval_continue'`, id); n != want {
			t.Fatalf("winner %s: continuation runs=%d, want %d", won[0], n, want)
		}
		if want == 0 {
			if n := e.count(t, `SELECT COUNT(*) FROM run WHERE task_id=? AND state IN ('pending', 'running')`, in.TaskID); n != 0 {
				t.Fatalf("live runs after stop: %d", n)
			}
		}
		if _, ok, _ := e.s.TakeReply(e.ctx, id); ok {
			t.Fatal("Kiro decision must not queue a Codex reply")
		}
	}
}

// Order A: the Kiro run pauses first, then the owner decides.
func TestKiroPauseThenDecision(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	id := e.askNew(t, in.RunID)
	e.finish(t, in.RunID, RunPausedForApproval)
	d, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Declined, Source: SourceReply})
	if err != nil || !d.Applied || d.ContinueRunID == 0 {
		t.Fatalf("%+v err=%v", d, err)
	}
	if s := e.roundState(t, in.RoundID); s != RoundRunning {
		t.Fatalf("round %s", s)
	}
	e.claim(t, d.ContinueRunID)
	if g, _ := e.s.RoundGrant(e.ctx, d.ContinueRunID); g != 0 {
		t.Fatal("a decline granted the round")
	}
}

// Order B: the owner decides while the Kiro run is still running; the
// continuation is inserted when the run ends paused_for_approval.
func TestKiroDecisionBeforePause(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	id := e.askNew(t, in.RunID)
	d, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton})
	if err != nil || !d.Applied || d.ContinueRunID != 0 {
		t.Fatalf("decide while running: %+v err=%v", d, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM run WHERE approval_id=?`, id); n != 0 {
		t.Fatal("continuation inserted beside the running run")
	}
	f := e.finish(t, in.RunID, RunPausedForApproval)
	if f.ContinueRunID == 0 || f.RoundState != RoundRunning {
		t.Fatalf("finish paused: %+v", f)
	}
	e.claim(t, f.ContinueRunID)
	if n := e.count(t, `SELECT COUNT(*) FROM run WHERE approval_id=?`, id); n != 1 {
		t.Fatalf("continuation runs=%d", n)
	}
}

// Both orders racing: decision and pause commit concurrently, still one
// continuation run.
func TestKiroDecisionRacesPause(t *testing.T) {
	for iter := 0; iter < 10; iter++ {
		e := newEnv(t)
		in := e.running(t, Kiro)
		id := e.askNew(t, in.RunID)
		errs := parallel(2, func(i int) error {
			if i == 0 {
				_, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton})
				return err
			}
			_, err := e.s.FinishRun(e.ctx, in.RunID, FinishInput{State: RunPausedForApproval})
			return err
		})
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		if n := e.count(t, `SELECT COUNT(*) FROM run WHERE approval_id=? AND state='pending'`, id); n != 1 {
			t.Fatalf("iteration %d: continuation runs=%d", iter, n)
		}
	}
}

// Guard: the same callback delivered twice decides once.
func TestDuplicateCallbackDecidesOnce(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	id := e.askNew(t, in.RunID)
	key := newKey()
	first, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton, DedupKey: key})
	if err != nil || !first.Applied {
		t.Fatalf("%+v err=%v", first, err)
	}
	if _, ok, _ := e.s.TakeReply(e.ctx, id); !ok {
		t.Fatal("no reply queued")
	}
	again, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton, DedupKey: key})
	if err != nil || again.Applied || !again.Duplicate || again.State != Approved || again.Source != SourceButton {
		t.Fatalf("redelivery: %+v err=%v", again, err)
	}
	if _, ok, _ := e.s.TakeReply(e.ctx, id); ok {
		t.Fatal("redelivered callback queued a second reply")
	}
	late, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Declined, Source: SourceReply, DedupKey: newKey()})
	if err != nil || late.Applied || late.State != Approved {
		t.Fatalf("late decision: %+v err=%v", late, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM inbound_event WHERE dedup_key=?`, key); n != 1 {
		t.Fatalf("events=%d", n)
	}
}

// Guard: the grant written by an approval lets the rest of this round's
// "ask first" actions through (Codex in the same turn, Kiro in the
// continuation run), and nothing in the next round.
func TestRoundGrantOnlyThisRound(t *testing.T) {
	e := newEnv(t)
	codex := e.running(t, Codex)
	id := e.askNew(t, codex.RunID)
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	if g, err := e.s.RoundGrant(e.ctx, codex.RunID); err != nil || g != id {
		t.Fatalf("grant %d err=%v", g, err)
	}
	if r := e.ask(t, codex.RunID); !r.Granted || r.ApprovalID != id {
		t.Fatalf("second ask in the approved round: %+v", r)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM approval WHERE round_id=?`, codex.RoundID); n != 1 {
		t.Fatalf("approvals=%d", n)
	}
	next := e.followUp(t, codex.TaskID)
	e.finish(t, codex.RunID, RunSucceeded)
	e.claim(t, e.pendingRunOf(t, next.RoundID))
	run := e.pendingOrRunning(t, next.RoundID)
	if g, _ := e.s.RoundGrant(e.ctx, run); g != 0 {
		t.Fatalf("next round inherited grant %d", g)
	}
	e.askNew(t, run)

	kiro := e.running(t, Kiro)
	kid := e.askNew(t, kiro.RunID)
	e.finish(t, kiro.RunID, RunPausedForApproval)
	d, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: kid, Decision: Approved, Source: SourceReply})
	if err != nil {
		t.Fatal(err)
	}
	e.claim(t, d.ContinueRunID)
	if r := e.ask(t, d.ContinueRunID); !r.Granted || r.ApprovalID != kid {
		t.Fatalf("Kiro continuation ask: %+v", r)
	}
	// A declined approval grants nothing: the next ask in that round asks again.
	other := e.running(t, Codex)
	did := e.askNew(t, other.RunID)
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: did, Decision: Declined, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	if r := e.ask(t, other.RunID); r.Granted || r.Busy {
		t.Fatalf("ask after decline: %+v", r)
	}
}

func (e *env) pendingRunOf(t *testing.T, roundID int64) int64 {
	t.Helper()
	return int64(e.count(t, `SELECT id FROM run WHERE round_id=? AND state='pending'`, roundID))
}

func (e *env) pendingOrRunning(t *testing.T, roundID int64) int64 {
	t.Helper()
	return int64(e.count(t, `SELECT id FROM run WHERE round_id=? AND state IN ('pending', 'running')`, roundID))
}

// An approval waiting an hour is claimed for its one reminder, with the
// approval card's message; decided approvals and ones already reminded
// are not.
func TestDueRemindersOnceAfterAnHour(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	id := e.askNew(t, in.RunID)
	other := e.running(t, Codex)
	decided := e.askNew(t, other.RunID)
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: decided, Decision: Declined, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(ReminderAfter - time.Minute)
	if due, err := e.s.DueReminders(e.ctx); err != nil || len(due) != 0 {
		t.Fatalf("before an hour: %+v, %v", due, err)
	}
	e.clock.Advance(2 * time.Minute)
	due, err := e.s.DueReminders(e.ctx)
	if err != nil || len(due) != 1 || due[0].ApprovalID != id || due[0].Number == 0 || due[0].BindingID == 0 || due[0].Since.IsZero() {
		t.Fatalf("after an hour: %+v, %v", due, err)
	}
	e.clock.Advance(5 * time.Hour)
	if due, err := e.s.DueReminders(e.ctx); err != nil || len(due) != 0 {
		t.Fatalf("reminded twice: %+v, %v", due, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM approval WHERE id=? AND state='pending'`, id); n != 1 {
		t.Fatal("the reminder decided the approval")
	}
}
