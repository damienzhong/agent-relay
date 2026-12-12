package task

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func allValid(PendingCheck) bool { return true }

// Guard: after a restart, in-progress rounds go back to the queue once,
// ahead of the task's other queued rounds, with the restart note and no
// round grant; their old approvals cannot be decided; a second restart
// during the replay ends the round not_done(interrupted). A Kiro round
// paused for its approval is left waiting: the owner's answer after the
// restart continues it.
func TestRecoverReplaysOnceAheadOfQueued(t *testing.T) {
	e := newEnv(t)
	codex := e.running(t, Codex)
	codexApproval := e.askNew(t, codex.RunID)
	if err := e.s.EnterApprovalWait(e.ctx, codex.RunID); err != nil {
		t.Fatal(err)
	}
	queued := e.followUp(t, codex.TaskID)
	kiro := e.running(t, Kiro)
	kiroApproval := e.askNew(t, kiro.RunID)
	e.finish(t, kiro.RunID, RunPausedForApproval)
	granted := e.running(t, Kiro)
	gid := e.askNew(t, granted.RunID)
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: gid, Decision: Approved, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	done := e.running(t, Codex)
	e.finish(t, done.RunID, RunSucceeded)
	fresh := e.newTask(t, Codex)

	// The restarted process opens a fresh Store on the same database.
	s2 := New(e.db, e.clock.Now)
	rec, err := s2.Recover(e.ctx, allValid)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.Interrupted, []int64{codex.RunID, granted.RunID}) ||
		!reflect.DeepEqual(rec.ExpiredApprovals, []int64{codexApproval}) ||
		!reflect.DeepEqual(rec.Requeued, []int64{codex.RoundID, granted.RoundID}) ||
		len(rec.NotDone) != 0 || len(rec.InvalidConfig) != 0 {
		t.Fatalf("%+v", rec)
	}
	if len(rec.Runs) != 3 || rec.Runs[0] != fresh.RunID {
		t.Fatalf("runs to start %v", rec.Runs)
	}
	for _, r := range []Intake{codex, granted} {
		row := e.str(t, `SELECT state || '/' || replay_count || '/' || COALESCE(grant_approval_id, 0) FROM round WHERE id=?`, r.RoundID)
		if row != "accepted/1/0" {
			t.Fatalf("round %d: %s", r.RoundID, row)
		}
		if p := e.str(t, `SELECT prompt FROM round WHERE id=?`, r.RoundID); !strings.HasPrefix(p, ReplayNote+"\n\n") || !strings.HasSuffix(p, "synthetic prompt") {
			t.Fatalf("replay prompt %q", p)
		}
		if k := e.str(t, `SELECT kind FROM run WHERE round_id=? AND state='pending'`, r.RoundID); k != RunKindReplay {
			t.Fatalf("replay run kind %s", k)
		}
	}
	if s := e.roundState(t, queued.RoundID); s != RoundQueued {
		t.Fatalf("queued round jumped ahead of the replay: %s", s)
	}
	if s := e.roundState(t, done.RoundID); s != RoundDone {
		t.Fatalf("finished round changed: %s", s)
	}
	if s := e.roundState(t, kiro.RoundID); s != RoundWaitingApproval {
		t.Fatalf("paused Kiro round after restart: %s", s)
	}
	d, err := s2.Decide(e.ctx, DecideInput{ApprovalID: codexApproval, Decision: Approved, Source: SourceButton, DedupKey: newKey()})
	if err != nil || d.Applied || d.State != Expired || d.Source != SourceRestart {
		t.Fatalf("Codex click after restart: %+v err=%v", d, err)
	}
	d, err = s2.Decide(e.ctx, DecideInput{ApprovalID: kiroApproval, Decision: Approved, Source: SourceButton, DedupKey: newKey()})
	if err != nil || !d.Applied || d.ContinueRunID == 0 {
		t.Fatalf("Kiro click after restart: %+v err=%v", d, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM run WHERE approval_id IS NOT NULL`); n != 1 {
		t.Fatalf("continuations after restart: %d, want the Kiro one", n)
	}
	if _, ok, _ := s2.TakeReply(e.ctx, codexApproval); ok {
		t.Fatal("reply queued after restart")
	}
	for _, id := range rec.Interrupted {
		if err := s2.Claim(e.ctx, id, 7, e.clock.Now()); !errors.Is(err, ErrConflict) {
			t.Fatalf("interrupted run %d restarted: %v", id, err)
		}
	}
	// The replay of the granted round asks again.
	replay := e.pendingRunOf(t, granted.RoundID)
	e.claim(t, replay)
	if g, _ := s2.RoundGrant(e.ctx, replay); g != 0 {
		t.Fatalf("replay kept grant %d", g)
	}
	if r := e.ask(t, replay); r.Granted {
		t.Fatal("replayed round still granted")
	}
	// The Codex replay runs before the queued follow-up.
	codexReplay := e.pendingRunOf(t, codex.RoundID)
	e.claim(t, codexReplay)
	if f := e.finish(t, codexReplay, RunSucceeded); f.Next.RoundID != queued.RoundID {
		t.Fatalf("after the replay: %+v", f)
	}
	// A second restart during a replay: not_done(interrupted), no third run.
	rec2, err := New(e.db, e.clock.Now).Recover(e.ctx, allValid)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec2.NotDone, []int64{granted.RoundID}) || len(rec2.Requeued) != 0 {
		t.Fatalf("second recover: %+v", rec2)
	}
	if s := e.roundState(t, granted.RoundID); s != "not_done/interrupted" {
		t.Fatalf("round after second restart: %s", s)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM run WHERE round_id=?`, granted.RoundID); n != 2 {
		t.Fatalf("runs of the round=%d, want 2 (original and one replay)", n)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type='round_requeued'`); n != 2 {
		t.Fatalf("round_requeued audits=%d", n)
	}
}

// Guard: a pending run whose binding or executor config is no longer valid
// is cancelled and its round ends not_done(invalid_config); the queued round
// behind it is checked the same way.
func TestRecoverInvalidConfigPendingRun(t *testing.T) {
	e := newEnv(t)
	busy := e.running(t, Kiro)
	behind := e.followUp(t, busy.TaskID)
	e.finish(t, busy.RunID, RunSucceeded) // behind is accepted with a pending run
	queued := e.followUp(t, busy.TaskID)
	ok := e.newTask(t, Codex)
	var asked []PendingCheck
	rec, err := e.s.Recover(e.ctx, func(c PendingCheck) bool {
		asked = append(asked, c)
		return c.Executor != Kiro
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.InvalidConfig, []int64{behind.RoundID, queued.RoundID}) || !reflect.DeepEqual(rec.Runs, []int64{ok.RunID}) {
		t.Fatalf("%+v", rec)
	}
	for _, id := range []int64{behind.RoundID, queued.RoundID} {
		if s := e.roundState(t, id); s != "not_done/invalid_config" {
			t.Fatalf("round %d: %s", id, s)
		}
	}
	if n := e.count(t, `SELECT COUNT(*) FROM run WHERE task_id=? AND state='pending'`, busy.TaskID); n != 0 {
		t.Fatal("invalid run left pending")
	}
	if len(asked) != 3 || asked[0].BindingID != larkKiro || asked[0].ExecutorConfigVersion != 1 {
		t.Fatalf("checks %+v", asked)
	}
}

// Guard: a push running at the restart is recorded unknown, is not run
// again, and the replay prompt says so.
func TestRecoverProxyActionUnknown(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	id := e.askNew(t, in.RunID)
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	proxy, err := e.s.StartProxy(e.ctx, ProxyInput{ApprovalID: id, Kind: ProxyPush, Remote: "origin", Branch: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := e.s.Recover(e.ctx, allValid)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.UnknownProxies, []int64{proxy}) {
		t.Fatalf("%+v", rec)
	}
	if s := e.str(t, `SELECT state FROM proxy_action WHERE id=?`, proxy); s != ProxyUnknown {
		t.Fatalf("proxy %s", s)
	}
	if err := e.s.FinishProxy(e.ctx, proxy, true, ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("late result for an unknown push: %v", err)
	}
	if _, err := e.s.StartProxy(e.ctx, ProxyInput{ApprovalID: id, Kind: ProxyPush, Remote: "origin", Branch: "feature"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("push again with the pre-restart approval: %v", err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM proxy_action`); n != 1 {
		t.Fatalf("proxy actions=%d", n)
	}
	if p := e.str(t, `SELECT prompt FROM round WHERE id=?`, in.RoundID); !strings.HasPrefix(p, ReplayNote+ReplayUnknownPush) {
		t.Fatalf("replay prompt %q", p)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type='proxy_executed' AND decision='unknown'`); n != 1 {
		t.Fatalf("proxy audits=%d", n)
	}
}

func TestProxyActionLifecycle(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	id := e.askNew(t, in.RunID)
	if _, err := e.s.StartProxy(e.ctx, ProxyInput{ApprovalID: id, Kind: ProxyPR, Remote: "origin", Branch: "feature"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("proxy before approval: %v", err)
	}
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceReply}); err != nil {
		t.Fatal(err)
	}
	p, err := e.s.StartProxy(e.ctx, ProxyInput{ApprovalID: id, Kind: ProxyPR, Remote: "origin", Branch: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.FinishProxy(e.ctx, p, false, "non_fast_forward"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.FinishProxy(e.ctx, p, true, ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("second result: %v", err)
	}
	if s := e.str(t, `SELECT state || '/' || result FROM proxy_action WHERE id=?`, p); s != "failed/non_fast_forward" {
		t.Fatalf("proxy %s", s)
	}
	if _, err := e.s.StartProxy(e.ctx, ProxyInput{ApprovalID: id, Kind: "deploy"}); err == nil {
		t.Fatal("invalid kind accepted")
	}
}

// A stop in progress at the restart is finished, not replayed.
func TestRecoverFinishesStopInProgress(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	e.stop(t, in)
	rec, err := e.s.Recover(e.ctx, allValid)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.Stopped, []int64{in.RoundID}) || len(rec.Requeued) != 0 {
		t.Fatalf("%+v", rec)
	}
	if s := e.roundState(t, in.RoundID); s != "not_done/cancelled" {
		t.Fatalf("round %s", s)
	}
	again, err := e.s.Recover(e.ctx, allValid)
	if err != nil || len(again.Interrupted)+len(again.Requeued)+len(again.Stopped)+len(again.Runs) != 0 {
		t.Fatalf("second recover: %+v %v", again, err)
	}
}
