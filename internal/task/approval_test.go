package task

import (
	"errors"
	"testing"
	"time"
)

func (e *env) ask(t *testing.T, runID int64, fp string) int64 {
	t.Helper()
	id, err := e.s.RequestApproval(e.ctx, ApprovalInput{RunID: runID, Fingerprint: fp, RuleID: "git.push", Summary: "git push"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *env) finish(t *testing.T, runID int64, st RunState) Finished {
	t.Helper()
	f, err := e.s.FinishRun(e.ctx, runID, FinishInput{State: st})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestRequestApprovalWaitsAndExpiresIn30Minutes(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	id := e.ask(t, in.RunID, "fp")
	if s := e.str(t, `SELECT state FROM round WHERE id=?`, in.RoundID); s != RoundWaitingApproval {
		t.Fatalf("round %s", s)
	}
	want := e.clock.Now().Add(30 * time.Minute).UnixMilli()
	if n := e.count(t, `SELECT expires_at FROM approval WHERE id=?`, id); int64(n) != want {
		t.Fatalf("expires_at=%d want %d", n, want)
	}
	if _, err := e.s.RequestApproval(e.ctx, ApprovalInput{RunID: e.newTask(t, Codex).RunID, Fingerprint: "fp"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("approval on pending run: %v", err)
	}
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceTimeout}); err == nil {
		t.Fatal("timeout may only expire")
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

func stopper(e *env, taskID int64) func() (bool, error) {
	return func() (bool, error) {
		r, err := e.s.Stop(e.ctx, taskID, ReasonCancelled)
		return len(r.ExpiredApprovals) == 1, err
	}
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

// Guard (Codex): button x2, a duplicate callback, a reply, the timeout and a
// stop arrive at once; exactly one applies and the executor gets at most
// one reply (none when the stop won).
func TestCodexConcurrentDecisionsApplyOnceAndReplyOnce(t *testing.T) {
	for iter := 0; iter < 5; iter++ {
		e := newEnv(t)
		in := e.running(t, Codex)
		id := e.ask(t, in.RunID, "fp")
		k1, k2 := newKey(), newKey()
		won := race(t, []contender{
			{"approve", decider(e, id, Approved, SourceButton, k1)},
			{"approve-dup", decider(e, id, Approved, SourceButton, k1)},
			{"decline", decider(e, id, Declined, SourceButton, k2)},
			{"reply", decider(e, id, Approved, SourceReply, "")},
			{"timeout", decider(e, id, Expired, SourceTimeout, "")},
			{"stop", stopper(e, in.TaskID)},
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
		id := e.ask(t, in.RunID, "fp")
		if f := e.finish(t, in.RunID, RunPausedForApproval); f.RoundState != RoundWaitingApproval || f.ContinueRunID != 0 {
			t.Fatalf("paused: %+v", f)
		}
		k := newKey()
		won := race(t, []contender{
			{"approve", decider(e, id, Approved, SourceButton, k)},
			{"approve-dup", decider(e, id, Approved, SourceButton, k)},
			{"decline", decider(e, id, Declined, SourceReply, newKey())},
			{"timeout", decider(e, id, Expired, SourceTimeout, "")},
			{"stop", stopper(e, in.TaskID)},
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
		if n := e.count(t, `SELECT COUNT(*) FROM run WHERE task_id=? AND state IN ('pending', 'running')`, in.TaskID); n != 0 {
			t.Fatalf("live runs after stop: %d", n)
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
	id := e.ask(t, in.RunID, "fp")
	e.finish(t, in.RunID, RunPausedForApproval)
	d, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Declined, Source: SourceReply})
	if err != nil || !d.Applied || d.ContinueRunID == 0 {
		t.Fatalf("%+v err=%v", d, err)
	}
	if s := e.str(t, `SELECT state FROM round WHERE id=?`, in.RoundID); s != RoundRunning {
		t.Fatalf("round %s", s)
	}
	if err := e.s.Claim(e.ctx, d.ContinueRunID, 99, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
}

// Order B: the owner decides while the Kiro run is still running; the
// continuation is inserted when the run ends paused_for_approval.
func TestKiroDecisionBeforePause(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	id := e.ask(t, in.RunID, "fp")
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
	if err := e.s.Claim(e.ctx, f.ContinueRunID, 99, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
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
		id := e.ask(t, in.RunID, "fp")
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
	id := e.ask(t, in.RunID, "fp")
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

// Guard: an approval lets the approved action through once; a different
// action is blocked and asks again.
func TestGrantUsedOnce(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	id := e.ask(t, in.RunID, "fp-push")
	e.finish(t, in.RunID, RunPausedForApproval)
	d, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton})
	if err != nil || !d.Applied {
		t.Fatal(d, err)
	}
	if err := e.s.Claim(e.ctx, d.ContinueRunID, 99, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if ok, _ := e.s.ConsumeGrant(e.ctx, in.TaskID, "fp-other"); ok {
		t.Fatal("different fingerprint passed")
	}
	oks := make([]bool, 8)
	parallel(8, func(i int) error {
		var err error
		oks[i], err = e.s.ConsumeGrant(e.ctx, in.TaskID, "fp-push")
		return err
	})
	used := 0
	for _, ok := range oks {
		if ok {
			used++
		}
	}
	if used != 1 {
		t.Fatalf("grant used %d times", used)
	}
	if ok, _ := e.s.ConsumeGrant(e.ctx, in.TaskID, "fp-push"); ok {
		t.Fatal("grant reused")
	}
	if _, err := e.s.RequestApproval(e.ctx, ApprovalInput{RunID: d.ContinueRunID, Fingerprint: "fp-other"}); err != nil {
		t.Fatalf("new approval for the other action: %v", err)
	}
	if s := e.str(t, `SELECT state FROM round WHERE id=?`, in.RoundID); s != RoundWaitingApproval {
		t.Fatalf("round %s", s)
	}
	// A declined approval grants nothing.
	other := e.running(t, Kiro)
	did := e.ask(t, other.RunID, "fp-x")
	e.finish(t, other.RunID, RunPausedForApproval)
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: did, Decision: Declined, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := e.s.ConsumeGrant(e.ctx, other.TaskID, "fp-x"); ok {
		t.Fatal("declined approval granted")
	}
}
