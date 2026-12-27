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

func (f *fx) recState(id int64) team.Rec {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r, err := team.RecByID(f.ctx, f.db, id)
		if err == nil && r.State != "thinking" {
			return r
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("recommendation %d still %q (%v)", id, r.State, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 管家推荐：一轮只读，用管家自己的模型，在项目里读，不改文件；回答解析成推荐，
// 团队里缺的角色标成招一位。
func TestRecommendRunsReadOnly(t *testing.T) {
	f := newFx(t, team.Member{})
	f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnSession("sess_butler-0001")
		if j := cb.OnJudge(ctx, executor.ActionRequest{Action: policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(f.project, "main.go")}, Cwd: f.project}}); j.Verdict != executor.Decline {
			return executor.Result{Outcome: executor.Failed, ErrorCode: "project_write_allowed"}, nil
		}
		return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_butler-0001", Credits: 0.8,
			Reply: "读了首页。\n```json\n{\"flow\":\"feature\",\"say\":\"要出设计稿，按「新功能」走。\",\"why\":\"首页新加一块\",\"members\":[{\"role\":\"product\",\"tool\":\"codex\",\"why\":\"出方案和设计稿\"}],\"minutes\":480,\"credits\":12}\n```"}, nil
	}
	b := team.Butler{Team: f.team.ID, Tool: "codex", Model: "gpt-best", Effort: "high"}
	r, _, err := team.AskButler(f.ctx, f.db, f.team.ID, "首页加一个收益日历", rid(), b, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !f.r.Recommend(r.ID) {
		t.Fatal("not started")
	}
	r = f.recState(r.ID)
	if r.State != "ready" || r.Fallback || r.Plan.Flow != team.NeedFeature || r.Plan.Minutes != 480 || r.Credits != 0.8 || !strings.Contains(r.Reply, "读了首页") {
		t.Fatalf("%+v %+v", r, r.Plan)
	}
	if len(r.Plan.Members) != 3 || !r.Plan.Members[0].Hire || r.Plan.Members[1].Hire || r.Plan.Members[2].Hire {
		t.Fatalf("members %+v", r.Plan.Members)
	}
	if f.codex.calls() != 1 {
		t.Fatalf("calls %d", f.codex.calls())
	}
	req := f.codex.req(0)
	if req.Task != team.ButlerBase+r.ID || req.FullAccess || req.Model != "gpt-best" || req.Effort != "high" || req.SessionID != "" || req.Workspace != f.project || !strings.Contains(req.Prompt, "首页加一个收益日历") {
		t.Fatalf("request %+v", req)
	}
	var sid string
	f.db.QueryRow("SELECT session_id FROM butler_rec WHERE id=?", r.ID).Scan(&sid)
	if sid != "sess_butler-0001" {
		t.Fatalf("session %q", sid)
	}
	// No team task, no dispatch place held.
	var n int
	f.db.QueryRow("SELECT COUNT(*) FROM team_run").Scan(&n)
	if n != 0 {
		t.Fatalf("%d team runs", n)
	}
}

// 管家的工具没连上：不调用模型，按字挑，并写明原因。
func TestRecommendFallsBackWhenToolMissing(t *testing.T) {
	f := newFx(t, team.Member{})
	r, _, err := team.AskButler(f.ctx, f.db, f.team.ID, "修一下登录闪退", rid(), team.Butler{Team: f.team.ID, Tool: "claude", Model: "opus"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	f.r.Recommend(r.ID)
	r = f.recState(r.ID)
	if !r.Fallback || r.Plan.Flow != team.NeedFix || !strings.Contains(r.Error, "Claude Code") || f.codex.calls()+f.kiro.calls() != 0 {
		t.Fatalf("%+v", r)
	}
}

// 问管家：记录答不了的问题，用管家的模型只读想一轮；手机上问的，答完发回手机。
func TestAnswerRunsReadOnly(t *testing.T) {
	f := newFx(t, team.Member{})
	var posted []team.BNote
	done := make(chan struct{})
	f.r.cfg.ButlerNote = func(_ context.Context, n team.BNote) { posted = append(posted, n); close(done) }
	f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		return executor.Result{Outcome: executor.Succeeded, Reply: "上次退回是因为字号不对。", Credits: 0.3}, nil
	}
	q, _, err := team.AskQuestion(f.ctx, f.db, f.env, f.team.ID, "为什么上次退回了？", rid(), "phone", team.Butler{Team: f.team.ID, Tool: "codex"}, time.Now())
	if err != nil || q.State != "thinking" {
		t.Fatal(q, err)
	}
	f.r.Answer(q.ID)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("not posted")
	}
	q, _ = team.NoteByID(f.ctx, f.db, q.ID)
	req := f.codex.req(0)
	if q.State != "ready" || q.Answer != "上次退回是因为字号不对。" || q.Credits != 0.3 || len(posted) != 1 || req.Task != team.ButlerQABase+q.ID || req.FullAccess || !strings.Contains(req.Prompt, "为什么上次退回了") {
		t.Fatalf("%+v %+v", q, req)
	}
}
