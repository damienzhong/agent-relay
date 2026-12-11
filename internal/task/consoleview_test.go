package task

import (
	"testing"
	"time"
)

func TestConsoleQueries(t *testing.T) {
	e := newEnv(t)
	run := e.running(t, Codex)
	e.exec(t, `INSERT INTO card (id, channel, kind, task_id, chat_id, content, updated_at)
		VALUES (50, 'lark', 'task', ?, 'oc_test', json_object('v', 1, 'task', json_object('round_id', ?, 'title', '修一下登录页')), 0)`,
		run.TaskID, run.RoundID)
	id := e.askNew(t, run.RunID)
	if p, err := e.s.PendingApprovals(e.ctx); err != nil || len(p) != 0 {
		t.Fatalf("pending before the card is registered: %+v %v", p, err)
	}
	e.exec(t, `UPDATE approval SET card_id=50 WHERE id=?`, id)
	p, err := e.s.PendingApprovals(e.ctx)
	if err != nil || len(p) != 1 || p[0].Title != "修一下登录页" || p[0].Workspace != "repo" || p[0].Summary != "git push" {
		t.Fatalf("pending %+v %v", p, err)
	}
	active, err := e.s.ConsoleRounds(e.ctx, true, time.Time{}, 0, 10)
	if err != nil || len(active) != 1 || active[0].State != "waiting_approval" || active[0].Title != "修一下登录页" {
		t.Fatalf("active %+v %v", active, err)
	}
	c, err := e.s.Counts(e.ctx, e.clock.Now().Add(-time.Hour))
	if err != nil || c.Running != 1 || c.Pending != 1 || c.DoneToday != 0 {
		t.Fatalf("counts %+v %v", c, err)
	}
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Declined, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	e.finish(t, run.RunID, RunSucceeded)
	ended, err := e.s.ConsoleRounds(e.ctx, false, e.clock.Now().Add(-time.Hour), 0, 10)
	if err != nil || len(ended) != 1 || ended[0].State != "done" {
		t.Fatalf("ended %+v %v", ended, err)
	}
	if c, _ := e.s.Counts(e.ctx, e.clock.Now().Add(-time.Hour)); c.DoneToday != 1 || c.Running != 0 || c.Pending != 0 {
		t.Fatalf("counts after %+v", c)
	}
	if _, err := e.s.SetOwnerPerm(e.ctx, 1, PermPush, true, "repo · 推送当前分支、开 PR"); err != nil {
		t.Fatal(err)
	}
	rows, err := e.s.AuditRows(e.ctx, AuditFilterSettings, 0, 10)
	if err != nil || len(rows) != 1 || rows[0].Decision != "allow" {
		t.Fatalf("settings rows %+v %v", rows, err)
	}
	asked, err := e.s.AuditRows(e.ctx, AuditFilterAsked, 0, 10)
	if err != nil || len(asked) != 2 || asked[0].Workspace != "repo" {
		t.Fatalf("asked rows %+v %v", asked, err)
	}
	all, _ := e.s.AuditRows(e.ctx, AuditFilterAll, 0, 100)
	page, _ := e.s.AuditRows(e.ctx, AuditFilterAll, all[1].ID, 100)
	if len(page) != len(all)-2 {
		t.Fatalf("paging: %d of %d", len(page), len(all))
	}
}

// A stopped round whose run is still being cancelled is listed as active
// with Stopping, so the console does not show 正在做 with a 中止 button.
func TestConsoleRoundStopping(t *testing.T) {
	e := newEnv(t)
	run := e.running(t, Codex)
	if active, _ := e.s.ConsoleRounds(e.ctx, true, time.Time{}, 0, 10); len(active) != 1 || active[0].Stopping {
		t.Fatalf("before the stop %+v", active)
	}
	if _, err := e.s.Stop(e.ctx, StopInput{DedupKey: newKey(), BindingID: bindingOf(e, run.TaskID), TaskID: run.TaskID}); err != nil {
		t.Fatal(err)
	}
	active, err := e.s.ConsoleRounds(e.ctx, true, time.Time{}, 0, 10)
	if err != nil || len(active) != 1 || active[0].State != "running" || !active[0].Stopping {
		t.Fatalf("after the stop %+v %v", active, err)
	}
	e.finish(t, run.RunID, RunCancelled)
	e.exec(t, `UPDATE run SET model='claude-sonnet-5.5', effort='medium', route_reason='一般改代码' WHERE id=?`, run.RunID)
	if active, _ := e.s.ConsoleRounds(e.ctx, true, time.Time{}, 0, 10); len(active) != 0 {
		t.Fatalf("after the run ended %+v", active)
	}
	ended, _ := e.s.ConsoleRounds(e.ctx, false, e.clock.Now().Add(-time.Hour), 0, 10)
	if len(ended) != 1 || ended[0].Stopping || ended[0].Reason != "cancelled" || ended[0].Model != "claude-sonnet-5.5" || ended[0].Route != "一般改代码" {
		t.Fatalf("ended %+v", ended)
	}
}
