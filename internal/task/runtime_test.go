package task

import (
	"errors"
	"testing"
)

// TestFailPendingEndsRoundAndPromotes: a run whose copy could not be made
// never had a process; its round ends not_done(failed) and the next queued
// round is promoted, so the task is not stuck.
func TestFailPendingEndsRoundAndPromotes(t *testing.T) {
	e := newEnv(t)
	in := e.newTask(t, Kiro)
	q := e.followUp(t, in.TaskID)
	if q.RoundState != RoundQueued {
		t.Fatalf("follow-up = %+v", q)
	}
	f, err := e.s.FailPending(e.ctx, in.RunID, "copy_failed")
	if err != nil {
		t.Fatal(err)
	}
	if f.RoundState != RoundNotDone || f.RoundReason != ReasonFailed || f.Next.RoundID != q.RoundID || f.Next.RunID == 0 {
		t.Fatalf("finished = %+v", f)
	}
	if got := e.str(t, `SELECT state || '/' || error_code FROM run WHERE id=?`, in.RunID); got != "failed/copy_failed" {
		t.Errorf("run = %s", got)
	}
	if _, err := e.s.FailPending(e.ctx, in.RunID, "again"); !errors.Is(err, ErrConflict) {
		t.Errorf("second FailPending: %v", err)
	}
	e.claim(t, f.Next.RunID)
	if _, err := e.s.FailPending(e.ctx, f.Next.RunID, "x"); !errors.Is(err, ErrConflict) {
		t.Errorf("FailPending on a running run: %v", err)
	}
}

// TestRetryFreshKeepsRoundWithOneLiveRun: a resume failure starts a new
// session on the same round; the task never has two live runs and a stop
// in progress wins over the retry.
func TestRetryFreshKeepsRoundWithOneLiveRun(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	e.exec(t, `UPDATE task SET session_id='thread-1' WHERE id=?`, in.TaskID)
	next, err := e.s.RetryFresh(e.ctx, in.RunID, "resume_failed")
	if err != nil || next == 0 {
		t.Fatalf("retry: %d, %v", next, err)
	}
	if got := e.roundState(t, in.RoundID); got != RoundRunning {
		t.Errorf("round = %s", got)
	}
	if got := e.str(t, `SELECT COALESCE(session_id, '') FROM task WHERE id=?`, in.TaskID); got != "" {
		t.Errorf("session kept: %q", got)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM run WHERE task_id=? AND state IN ('pending', 'running')`, in.TaskID); n != 1 {
		t.Errorf("live runs = %d", n)
	}
	e.claim(t, next)
	if _, err := e.s.Stop(e.ctx, StopInput{DedupKey: newKey(), BindingID: dingCodex, TaskID: in.TaskID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.RetryFresh(e.ctx, next, "resume_failed"); !errors.Is(err, ErrConflict) {
		t.Errorf("retry after stop: %v", err)
	}
}

// TestRegisterCardLinksOnceAndResolvesQuotes: a round, approval or
// put-back has one card; a quoted platform message finds it with its
// object and task.
func TestRegisterCardLinksOnceAndResolvesQuotes(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	card := CardInput{Kind: CardTask, TaskID: in.TaskID, RoundID: in.RoundID, Channel: "dingtalk", ChatID: "cid_test"}
	id1, err := e.s.RegisterCard(e.ctx, card)
	if err != nil {
		t.Fatal(err)
	}
	id2, err := e.s.RegisterCard(e.ctx, card)
	if err != nil || id2 != id1 {
		t.Fatalf("second register: %d, %v (first %d)", id2, err, id1)
	}
	req, err := e.s.RequestApproval(e.ctx, ApprovalInput{RunID: in.RunID, RuleID: "ask.push", Summary: "推送和 PR（git push）"})
	if err != nil {
		t.Fatal(err)
	}
	aid, err := e.s.RegisterCard(e.ctx, CardInput{Kind: CardApproval, TaskID: in.TaskID, ApprovalID: req.ApprovalID, Channel: "dingtalk", ChatID: "cid_test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.RegisterCard(e.ctx, CardInput{Kind: CardApproval, TaskID: in.TaskID, Channel: "dingtalk", ChatID: "cid_test"}); err == nil {
		t.Error("approval card without its approval registered")
	}
	for id, platform := range map[int64]string{id1: "card-task", aid: "card-approval"} {
		if err := e.s.SetCardPlatformID(e.ctx, id, platform); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.s.CardByPlatformID(e.ctx, "card-task")
	if err != nil || got.Kind != CardTask || got.RoundID != in.RoundID || got.TaskID != in.TaskID || got.BindingID != dingCodex {
		t.Errorf("task card = %+v, %v", got, err)
	}
	got, err = e.s.CardByPlatformID(e.ctx, "card-approval")
	if err != nil || got.Kind != CardApproval || got.ApprovalID != req.ApprovalID || got.RoundID != 0 {
		t.Errorf("approval card = %+v, %v", got, err)
	}
	if _, err := e.s.CardByPlatformID(e.ctx, "card-unknown"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown card: %v", err)
	}
}

// TestMoveRoundCard (lark-bridge-alignment R1.4): after an approval the
// round's card moves to a new task card once; the old card still finds its
// task when quoted, and a second move returns the current card.
func TestMoveRoundCard(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	card := CardInput{Kind: CardTask, TaskID: in.TaskID, RoundID: in.RoundID, Channel: "lark", ChatID: "oc_test"}
	old, err := e.s.RegisterCard(e.ctx, card)
	if err != nil {
		t.Fatal(err)
	}
	moved, err := e.s.MoveRoundCard(e.ctx, in.RoundID, old, card)
	if err != nil || moved == 0 || moved == old {
		t.Fatalf("move: %d, %v (old %d)", moved, err, old)
	}
	r, err := e.s.Round(e.ctx, in.RoundID)
	if err != nil || r.CardID != moved {
		t.Fatalf("round card %d, %v; want %d", r.CardID, err, moved)
	}
	again, err := e.s.MoveRoundCard(e.ctx, in.RoundID, old, card)
	if err != nil || again != moved {
		t.Fatalf("second move: %d, %v; want %d", again, err, moved)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM card WHERE task_id=? AND kind='task'`, in.TaskID); n != 2 {
		t.Fatalf("task cards %d, want 2", n)
	}
	if err := e.s.SetCardPlatformID(e.ctx, old, "card-old"); err != nil {
		t.Fatal(err)
	}
	got, err := e.s.CardByPlatformID(e.ctx, "card-old")
	if err != nil || got.TaskID != in.TaskID || got.RoundID != 0 {
		t.Fatalf("old card = %+v, %v", got, err)
	}
	if _, err := e.s.MoveRoundCard(e.ctx, in.RoundID, 0, card); err == nil {
		t.Fatal("moved without the old card")
	}
}

// TestStopTargetCurrentThenLatest: a lone 停止 stops the current task when
// it has work, else the chat's latest task that has; other chats' tasks
// are never targets.
func TestStopTargetCurrentThenLatest(t *testing.T) {
	e := newEnv(t)
	first := e.running(t, Kiro)
	second := e.running(t, Kiro) // now the current task
	other := e.running(t, Codex)
	check := func(binding, want int64) {
		t.Helper()
		got, err := e.s.StopTarget(e.ctx, binding)
		if err != nil || got != want {
			t.Errorf("StopTarget(%d) = %d, %v; want %d", binding, got, err, want)
		}
	}
	check(larkKiro, second.TaskID)
	e.exec(t, `UPDATE chat_state SET current_task_id=? WHERE binding_id=?`, first.TaskID, larkKiro)
	check(larkKiro, first.TaskID)
	e.finish(t, first.RunID, RunSucceeded)
	check(larkKiro, second.TaskID) // the current task is idle: the latest busy one
	e.finish(t, second.RunID, RunSucceeded)
	check(larkKiro, 0)
	check(dingCodex, other.TaskID)
	busy, err := e.s.BusyTasks(e.ctx, dingCodex)
	if err != nil || len(busy) != 1 || busy[0] != other.Number {
		t.Errorf("busy = %v, %v", busy, err)
	}
}

func TestClaimEventOnce(t *testing.T) {
	e := newEnv(t)
	key := newKey()
	for i, want := range []bool{false, true} {
		dup, err := e.s.ClaimEvent(e.ctx, key, "command", ResultApplied)
		if err != nil || dup != want {
			t.Fatalf("claim %d: dup=%v, %v", i, dup, err)
		}
	}
}
