package teamrun

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/team"
)

// long makes the fixture's team a long-term team whose daily check is due
// at the fixture's clock (Monday 09:00).
func (f *fx) long(quiet bool) {
	f.t.Helper()
	ts, _ := team.List(f.ctx, f.db)
	l := team.DefaultLong("demo-app 线上稳定")
	l.Quiet = quiet
	l.KRs = []team.KR{{Name: "闪退率", Op: "<", Target: 0.2, Unit: "%"}, {Name: "接口错误率", Op: "<", Target: 0.1, Unit: "%"}}
	if _, err := team.Apply(f.ctx, f.db, team.Change{Action: "long", TeamID: ts[0].ID, Revision: ts[0].Revision, Long: &l}, nil); err != nil {
		f.t.Fatal(err)
	}
	f.exec("UPDATE team_goal SET updated_at=0")
}

func (f *fx) checkState(want string) (state, summary, session string) {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := f.db.QueryRow("SELECT state,summary,session_id FROM team_check ORDER BY id DESC LIMIT 1").Scan(&state, &summary, &session)
		f.r.mu.Lock()
		idle := len(f.r.checking) == 0
		f.r.mu.Unlock()
		if err == nil && state == want && idle {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("check is %q (%v), want %s", state, err, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 到点就叫醒成员（团队的第一位成员）在它自己的会话里查一次：只读，不改项目；
// 读数写进关键结果，汇报发到手机；同一时刻只查一次。
func TestLongCheckRuns(t *testing.T) {
	f := newFx(t, team.Member{})
	f.long(false)
	f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnSession("sess_check-0001")
		if j := cb.OnJudge(ctx, executor.ActionRequest{Action: policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(f.project, "main.go")}, Cwd: f.project}}); j.Verdict != executor.Decline || !strings.Contains(j.Message, "只读不改") {
			return executor.Result{Outcome: executor.Failed, ErrorCode: "project_write_allowed"}, nil
		}
		return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_check-0001", Credits: 0.25,
			Reply: "## 读数\n- 闪退率：0.31（鸿蒙 Mate 60）\n- 接口错误率：0.06\n## 结论\n闪退率越线。\n## 建议\n交给研发。"}, nil
	}
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	state, summary, session := f.checkState("done")
	if summary != "闪退率越线。" || session != "sess_check-0001" {
		t.Fatalf("check %s %q %q", state, summary, session)
	}
	if f.codex.calls() != 1 {
		t.Fatalf("%d calls", f.codex.calls())
	}
	req := f.codex.req(0)
	if req.FullAccess || req.Task < team.CheckBase || req.Workspace != f.project || !strings.Contains(req.Prompt, "每日检查") || !strings.Contains(req.Prompt, "- 闪退率：目标 低于 0.2%") {
		t.Fatalf("request %+v", req)
	}
	n := f.noticesText()
	if !strings.Contains(n, "每日检查（12-21 09:00）") || !strings.Contains(n, "闪退率 0.31%，越线") || !strings.Contains(n, "建议：交给研发。") {
		t.Fatalf("notices %s", n)
	}
	var own string
	var sent int
	f.db.QueryRow("SELECT own_session FROM team_member WHERE name='服务端研发'").Scan(&own)
	f.db.QueryRow("SELECT sent FROM team_check").Scan(&sent)
	if own != "sess_check-0001" || sent != 1 {
		t.Fatalf("own session %q sent %d", own, sent)
	}
	ts, _ := team.List(f.ctx, f.db)
	if k := ts[0].Long.KRs[0]; k.Value == nil || *k.Value != 0.31 || k.Note != "鸿蒙 Mate 60" {
		t.Fatalf("key result %+v", k)
	}
	// Waking again does not check the same time twice.
	f.r.Wake()
	time.Sleep(100 * time.Millisecond)
	if f.codex.calls() != 1 {
		t.Fatalf("checked again: %d calls", f.codex.calls())
	}
}

// 读数都在目标内、团队选了「正常不发」：不发消息；成员不能用时记成没查，
// 并告诉用户原因。
func TestLongCheckQuietAndSkipped(t *testing.T) {
	f := newFx(t, team.Member{})
	f.long(true)
	f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		return executor.Result{Outcome: executor.Succeeded, Reply: "## 读数\n- 闪退率：0.1\n- 接口错误率：0.05\n## 结论\n都在目标内。\n## 建议\n无"}, nil
	}
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.checkState("done")
	if n := f.noticesText(); n != "" {
		t.Fatalf("a quiet all-clear check sent %q", n)
	}
	// The tool is not connected any more: the next time is skipped, told.
	f.exec("UPDATE executor_profile SET login_state='failed' WHERE executor='codex'")
	f.exec("UPDATE team_check SET due_at=due_at-86400000")
	f.r.Wake()
	f.checkState("skipped")
	if n := f.noticesText(); !strings.Contains(n, "这次没有查成") || !strings.Contains(n, "Codex 还没有连上") {
		t.Fatalf("skipped notice %q", n)
	}
}

// 成员在做团队任务时，定期检查等它做完；成员在检查时，团队任务等检查做完。
func TestLongCheckWaitsForMember(t *testing.T) {
	f := newFx(t, team.Member{})
	f.long(false)
	release := make(chan struct{})
	f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		<-release
		return executor.Result{Outcome: executor.Succeeded, Reply: "## 读数\n- 闪退率：0.1\n## 结论\n好。"}, nil
	}
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.r.mu.Lock()
		on := len(f.r.checking) == 1
		f.r.mu.Unlock()
		if on {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the check did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The same member may not start a dispatch meanwhile.
	f.r.mu.Lock()
	member := int64(0)
	for m := range f.r.checking {
		member = m
	}
	f.r.mu.Unlock()
	ts, _ := team.List(f.ctx, f.db)
	if member != ts[0].Modules[0].Members[0].ID {
		t.Fatalf("checking member %d", member)
	}
	close(release)
	f.checkState("done")
}

// A member doing its check starts no dispatch: the task waits, says why,
// and starts when the check ends.
func TestDispatchWaitsForCheck(t *testing.T) {
	f := newFx(t, team.Member{})
	f.kiro.do = f.reviewer("sess_aaaaaaaa-0000-4000-8000-000000000009", 1)
	f.r.mu.Lock()
	f.r.checking[f.qa.ID] = true
	f.r.mu.Unlock()
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	id := f.create(1)
	f.r.Wake()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(f.get(id).Reason, "定期检查") {
		if time.Now().After(deadline) {
			t.Fatalf("reason %q", f.get(id).Reason)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if f.kiro.calls() != 0 {
		t.Fatal("dispatched while checking")
	}
	f.r.mu.Lock()
	delete(f.r.checking, f.qa.ID)
	f.r.mu.Unlock()
	f.r.Wake()
	f.wait(id, "pending")
}

// With a Check poster the report goes out as a card: the title, the
// report without its title line, over the line marked.
func TestLongCheckCard(t *testing.T) {
	f := newFx(t, team.Member{})
	f.long(false)
	var got []team.CheckCard
	f.r.cfg.Check = func(_ context.Context, c team.CheckCard) {
		f.mu.Lock()
		got = append(got, c)
		f.mu.Unlock()
	}
	f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		return executor.Result{Outcome: executor.Succeeded, Reply: "## 读数\n- 闪退率：0.31\n- 接口错误率：0.05\n## 结论\n闪退率越线。\n## 建议\n交给研发。"}, nil
	}
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.checkState("done")
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(got) != 1 || !got[0].Over || !got[0].Advice || got[0].Decided || got[0].Title != "demo-app 研发 · 每日检查" || !strings.Contains(got[0].Text, "闪退率 0.31%，越线") || len(f.notices) != 0 {
		t.Fatalf("cards %+v notices %v", got, f.notices)
	}
	// The card names the check: a reply quoting it is recorded negative.
	if err := team.RecordCard(f.ctx, f.db, "om_check", -got[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	if id, _ := team.CardTask(f.ctx, f.db, "om_check"); id != -got[0].ID {
		t.Fatalf("card task %d", id)
	}
}
