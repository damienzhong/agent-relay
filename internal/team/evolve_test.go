package team

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 信号：这一周的复盘卡点、故障、你的修改意见、你不要的，都在本机数。
func TestEvoSignals(t *testing.T) {
	n := newNeedFx(t, false)
	now := time.Now()
	n.db.Exec("INSERT INTO team_retro(task_id,team_id,state,stats,stuck,started_at) VALUES(1,?,'done','{}','设计稿三端控件不一致',?)", n.team.ID, now.UnixMilli())
	n.db.Exec("INSERT INTO memory(team_id,kind,text,norm,origin,state,created_at,updated_at) VALUES(0,'rule','重复的提议','n','inferred','forgotten',0,?)", now.UnixMilli())
	n.db.Exec("INSERT INTO member_proposal(team_id,member_id,kind,from_tool,to_tool,from_n,from_v,to_n,to_v,state,created_at,decided_at) VALUES(1,1,'fix','kiro','codex',3,3,3,1,'declined',0,?)", now.UnixMilli())
	s, err := SignalsOf(n.ctx, n.db, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Stuck) != 1 || !strings.Contains(s.Stuck[0], "三端控件") || len(s.Rejected) != 2 {
		t.Fatalf("%+v", s)
	}
}

// 计划：没有研发 AgentRelay 自己的团队就不出；有了按格式读出几条；交给研发变成需求；额度用满就不交。
func TestEvoPlan(t *testing.T) {
	n := newNeedFx(t, false)
	now := time.Now()
	if j, err := StartEvoPlan(n.ctx, n.db, false, 0, 0, now); err != nil || j != nil {
		t.Fatalf("planned without an AgentRelay team: %+v %v", j, err)
	}
	if j, _ := StartEvoPlan(n.ctx, n.db, true, 0, 0, now); j == nil || !strings.Contains(j.Problem, "没有找到研发 AgentRelay") {
		t.Fatalf("forced %+v", j)
	}
	if err := os.WriteFile(filepath.Join(n.env.Places.Project, "go.mod"), []byte("module agentrelay\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	j, err := StartEvoPlan(n.ctx, n.db, true, 10, 1000, now)
	if err != nil || j == nil || j.Problem != "" || j.Member.ID != n.product.ID || !strings.Contains(j.Prompt, "## 改进") || !strings.Contains(j.Prompt, "额度用了 1.0%") {
		t.Fatalf("job %+v %v", j, err)
	}
	if again, _ := StartEvoPlan(n.ctx, n.db, true, 0, 0, now); again != nil {
		t.Fatal("two plans running")
	}
	reply := "看了一下。\n\n## 改进\n- 画稿前先查三端控件 ｜ 来自：复盘 3 次卡住 ｜ 大小：小，改提示词\n- 超时前先存进度 | 来自：故障 1 次 | 大小：中\n- 太短 ｜ 来自：x ｜ 大小：小\n"
	if err := EndEvoPlan(n.ctx, n.db, j, Ended{OK: true, Reply: reply, Credits: 2}, now); err != nil {
		t.Fatal(err)
	}
	p, err := LatestEvoPlan(n.ctx, n.db)
	if err != nil || p.State != "done" || len(p.Items) != 2 || p.Items[1].Size != "中" {
		t.Fatalf("plan %+v %v", p, err)
	}
	if !strings.Contains(EvoPlanText(*p), "1. 画稿前先查三端控件（复盘 3 次卡住）") {
		t.Fatal(EvoPlanText(*p))
	}
	out, err := DecideEvoItem(n.ctx, n.db, p.Items[0].ID, true, 1000, func(context.Context, int64) (Env, error) { return n.env, nil }, now)
	if err != nil || !strings.Contains(out, "已按「一个人干」交给") {
		t.Fatalf("%s %v", out, err)
	}
	p, _ = LatestEvoPlan(n.ctx, n.db)
	if p.Items[0].State != "handed" || p.Items[0].Task == 0 {
		t.Fatalf("item %+v", p.Items[0])
	}
	w := n.get(p.Items[0].Task)
	// 默认一个人干：交给研发，不出方案和设计稿。
	if !strings.Contains(w.Goal, "自我进化：画稿前先查三端控件") || w.NeedFlow != NeedSolo || w.Step.Kind != StepDevelop || w.Step.Member.Role != "dev" {
		t.Fatalf("need %q %q %+v", w.Goal, w.NeedFlow, w.Step)
	}
	// Over the week's cap (10% of 10 = 1, the plan spent 2): not handed.
	if out, _ := DecideEvoItem(n.ctx, n.db, p.Items[1].ID, true, 10, func(context.Context, int64) (Env, error) { return n.env, nil }, now); !strings.Contains(out, "额度用满了") {
		t.Fatal(out)
	}
	if out, _ := DecideEvoItem(n.ctx, n.db, p.Items[1].ID, false, 10, nil, now); !strings.Contains(out, "不做") {
		t.Fatal(out)
	}
	// Done: told once.
	n.db.Exec("UPDATE team_task SET state='closed' WHERE id=?", p.Items[0].Task)
	if d, _ := EvoDone(n.ctx, n.db); len(d) != 1 {
		t.Fatalf("done %+v", d)
	}
	if d, _ := EvoDone(n.ctx, n.db); len(d) != 0 {
		t.Fatal("told twice")
	}
}

// 每周一 9 点出计划。
func TestEvoWeek(t *testing.T) {
	thu := time.Date(2026, 12, 24, 18, 0, 0, 0, time.Local)
	if w := EvoWeek(thu); w.Weekday() != time.Monday || w.Day() != 21 || w.Hour() != 9 {
		t.Fatal(w)
	}
	early := time.Date(2026, 12, 21, 8, 0, 0, 0, time.Local)
	if w := EvoWeek(early); w.Day() != 14 {
		t.Fatal(w)
	}
}
