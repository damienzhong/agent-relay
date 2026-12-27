package team

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 回放评测的考题和关口：需求取消了也从记录里补存考题（只补一次）；你拍过板的设计、
// 成品版本是关口，最新的在前；两代读同一份数据各自交一遍，一样的记持平、不花额度，
// 不一样的交给质量成员按你当时的话评判；报告后来被改过的关口跳过。
func TestReplayGates(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "revise", Text: "请把权限说明放到按钮上方。"})
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w = n.state(id, "pending")
	n.decide(id, Decide{Step: w.Designs[1].Step, Kind: "approve"})
	w = n.state(id, "ready")
	if err := os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n.deliver(id, devText(1, "新增邀请入口"), "01-members.png", "02-invite.png", "03-flow.avi")
	w = n.state(id, "pending")
	n.decideProduct(id, Decide{Step: w.Products[0].Step, Kind: "revise", Text: "整体再紧凑一点"})
	design1 := w.Designs[0].Path

	// Not ended: no exam, no gate.
	if gs, err := ReplayGates(n.ctx, n.db, MaxGates); err != nil || len(gs) != 0 {
		t.Fatalf("gates before the exam %v %v", gs, err)
	}
	if k, err := SaveExams(n.ctx, n.db, time.Now()); err != nil || k != 0 {
		t.Fatalf("saved %d %v", k, err)
	}
	if _, err := n.db.Exec("UPDATE team_task SET state='cancelled' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if k, err := SaveExams(n.ctx, n.db, time.Now()); err != nil || k != 1 {
		t.Fatalf("saved %d %v", k, err)
	}
	if k, _ := SaveExams(n.ctx, n.db, time.Now()); k != 0 {
		t.Fatalf("saved again %d", k)
	}
	xs, total, err := Exams(n.ctx, n.db, 8)
	if err != nil || total != 1 || xs[0].Origin != "backfill" || xs[0].Outcome != "已取消" || xs[0].Gates != 3 || xs[0].Revised != 2 {
		t.Fatalf("exams %+v %d %v", xs, total, err)
	}
	var owner string
	n.db.QueryRow("SELECT owner FROM team_exam WHERE task_id=?", id).Scan(&owner)
	if !strings.Contains(owner, "整体再紧凑一点") || !strings.Contains(owner, `"kind":"feedback"`) {
		t.Fatalf("exam's owner steps %s", owner)
	}

	gs, err := ReplayGates(n.ctx, n.db, MaxGates)
	if err != nil || len(gs) != 3 {
		t.Fatalf("gates %+v %v", gs, err)
	}
	if gs[0].Kind != "product" || gs[0].Round != 1 || gs[0].Said != "整体再紧凑一点" || gs[1].Name() != "设计第 2 版" || gs[1].Then() != "你直接批准了" || gs[2].Said != "请把权限说明放到按钮上方。" {
		t.Fatalf("gates %+v", gs)
	}
	refs := []GateRef{}
	for _, g := range gs {
		refs = append(refs, GateRef{Task: g.Task, Step: g.Step})
	}
	cur := ViewGates(n.ctx, n.db, refs)
	for i, want := range [][]string{{"成品第 1 版", "新增邀请入口", "截图与录屏", "01 成员页（能看）", "已实测"}, {"设计第 2 版"}, {"设计第 1 版", "01 成员页入口", "研发验收要点"}} {
		if cur[i].Skip != "" || cur[i].Package == "" {
			t.Fatalf("view %d skipped %+v", i, cur[i])
		}
		for _, x := range want {
			if !strings.Contains(cur[i].Text, x) {
				t.Fatalf("view %d lacks %q:\n%s", i, x, cur[i].Text)
			}
		}
	}
	if !strings.Contains(cur[0].Package, "研发任务包") || !strings.Contains(cur[2].Package, "任务包") {
		t.Fatalf("packages %q / %q", cur[0].Package, cur[2].Package)
	}
	// Nothing was written: the task is as it was.
	if n.get(id).State != "cancelled" {
		t.Fatal("viewing changed the task")
	}

	// The same views: 持平 on this Mac.
	same := ViewGates(n.ctx, n.db, refs)
	rs, judge := CompareGates(gs, cur, same)
	if len(judge) != 0 || rs[0].Verdict != "same" || !rs[0].Local {
		t.Fatalf("same %+v %v", rs, judge)
	}
	// The next generation shows the product version differently and gives
	// the first design another package.
	next := ViewGates(n.ctx, n.db, refs)
	next[0].Text += "\n交给用户之前本机核对出的问题：\n- 截图「成员页」的文件不见了"
	next[2].Package += "\n先列出用户要决定的问题。"
	rs, judge = CompareGates(gs, cur, next)
	if len(judge) != 2 || judge[0] != 0 || judge[1] != 2 || rs[1].Verdict != "same" {
		t.Fatalf("judge %v %+v", judge, rs)
	}
	qa := ReplayJudge(n.team)
	if qa == nil || qa.Role != "qa" {
		t.Fatalf("judge %+v", qa)
	}
	p := ReplayPrompt(n.team, *qa, "aaaaaaa", "bbbbbbb", rs, judge, cur, next)
	for _, want := range []string{"G1", "G2", "你提了修改：整体再紧凑一点", "截图「成员页」的文件不见了", "只在下一代的：\n- 先列出用户要决定的问题。", "## 评判", "只读不改"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, p)
		}
	}
	ApplyVerdicts(rs, judge, "看过了。\n\n## 评判\n- G1 ｜ 退步 ｜ 多出了截图打不开的问题\n")
	if rs[0].Verdict != "down" || rs[0].Why != "多出了截图打不开的问题" || rs[2].Verdict != "skip" || !strings.Contains(rs[2].Why, "没写") {
		t.Fatalf("verdicts %+v", rs)
	}
	if up, s, down, skip := Tally(rs); up != 0 || s != 1 || down != 1 || skip != 1 {
		t.Fatalf("tally %d %d %d %d", up, s, down, skip)
	}

	// A report changed after it was delivered is not replayed.
	if err := os.WriteFile(design1, []byte("改过了"), 0o600); err != nil {
		t.Fatal(err)
	}
	v := ViewGates(n.ctx, n.db, refs[2:])
	if !strings.Contains(v[0].Skip, "被改过") {
		t.Fatalf("changed report %+v", v[0])
	}
	rs, _ = CompareGates(gs[2:], v, v)
	if rs[0].Verdict != "skip" {
		t.Fatalf("changed %+v", rs[0])
	}
}

// 交给研发修：建成进化团队的一个需求，记成一条已交给研发的改进（不属于哪份计划），
// 做完了照样算进下一代。
func TestHandEvoFix(t *testing.T) {
	n := newNeedFx(t, false)
	if err := os.WriteFile(filepath.Join(n.team.Project, "go.mod"), []byte("module agentrelay\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	envOf := func(context.Context, int64) (Env, error) { return n.env, nil }
	out, task, err := HandEvoFix(n.ctx, n.db, "evo-fix-1", "修回放评测的退步：T-7 成品第 1 版：多问了一次", "回放评测 · 下一代 bbbbbbb", 0, envOf, time.Now())
	if err != nil || task == 0 || !strings.Contains(out, "按「一个人干」交给") {
		t.Fatalf("%s %d %v", out, task, err)
	}
	var state string
	var plan int64
	if err := n.db.QueryRow("SELECT state,plan_id FROM evo_item WHERE task_id=?", task).Scan(&state, &plan); err != nil || state != "handed" || plan != 0 {
		t.Fatalf("item %s %d %v", state, plan, err)
	}
	if !strings.Contains(n.get(task).Goal, "回放评测发现的退步") {
		t.Fatalf("goal %q", n.get(task).Goal)
	}
	if _, err := n.db.Exec("UPDATE team_task SET state='closed' WHERE id=?", task); err != nil {
		t.Fatal(err)
	}
	done, err := EvoDone(n.ctx, n.db)
	if err != nil || len(done) != 1 || done[0].Task != task {
		t.Fatalf("done %+v %v", done, err)
	}
}
