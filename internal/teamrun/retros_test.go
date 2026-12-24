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

// 需求做完：叫醒团队成员在自己的会话里只读写复盘（写项目被拒）；提议进「等你确认」，
// 复盘发到手机；同一个需求只复盘一次。
func TestRetroRuns(t *testing.T) {
	f := newFx(t, team.Member{})
	id := f.create(1)
	f.exec(`UPDATE team_task SET source_kind='need', state='closed' WHERE id=?`, id)
	var got []team.Retro
	f.r.cfg.Retro = func(_ context.Context, r team.Retro) {
		f.mu.Lock()
		got = append(got, r)
		f.mu.Unlock()
	}
	f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		if j := cb.OnJudge(ctx, executor.ActionRequest{Action: policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(f.project, "a.go")}, Cwd: f.project}}); j.Verdict != executor.Decline {
			return executor.Result{Outcome: executor.Failed, ErrorCode: "project_write_allowed"}, nil
		}
		if req.Task < team.RetroBase || !strings.Contains(req.Prompt, "## 卡在哪") {
			return executor.Result{Outcome: executor.Failed, ErrorCode: "not_a_retro"}, nil
		}
		return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_retro-1", Credits: 0.5, Reply: "## 卡在哪\n无\n## 做得好的\n- 一次就过\n## 提议\n- 新规矩：送验单里写清楚轮次\n"}, nil
	}
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.mu.Lock()
		n := len(got)
		f.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no retro posted")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.mu.Lock()
	r := got[0]
	f.mu.Unlock()
	if r.State != "done" || len(r.Good) != 1 || len(r.Proposed) != 1 || r.Proposed[0].State != "proposed" {
		t.Fatalf("retro %+v", r)
	}
	f.r.Wake()
	time.Sleep(100 * time.Millisecond)
	if f.codex.calls() != 1 {
		t.Fatalf("%d calls", f.codex.calls())
	}
}
