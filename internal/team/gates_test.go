package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const planV1 = "结论：方案完成\n需求名称：分享到微信\n\n## 方案要点\n- 账单详情页加「分享到微信」。\n\n## 不做什么\n- 这次不做朋友圈。\n\n## 交互流程\n- 点分享 → 选微信好友 → 发出卡片。\n\n## 研发验收要点\n- 分享卡片带账单金额\n"

func (n *needFx) gates(plan, design bool) {
	n.t.Helper()
	n.reload()
	if _, err := Apply(n.ctx, n.db, Change{Action: "edit", TeamID: n.team.ID, Revision: n.team.Revision, Name: n.team.Name, Handoff: n.team.Handoff, Gates: &Gates{Plan: plan, Design: design, Release: true}}, n.ok); err != nil {
		n.t.Fatal(err)
	}
	n.reload()
	if n.team.Gates.Plan != plan || n.team.Gates.Design != design {
		n.t.Fatalf("gates %+v", n.team.Gates)
	}
}

// 方案要我看 开着：第 1 版只交方案（不画图），批准后第 2 版才是设计稿，交接里
// 带着批准的方案；批准方案不会开始研发。修改方案后下一版仍是方案。
func TestPlanGate(t *testing.T) {
	n := newNeedFx(t, false)
	n.gates(true, true)
	id := n.need("给安卓加分享到微信。")
	w := n.state(id, "ready")
	if !planStep(w.Step) || w.Step.Input != "plan-v1" {
		t.Fatalf("first step %+v", w.Step)
	}
	pkg, err := os.ReadFile(filepath.Join(n.env.Handoff, packageOf(w)))
	if err != nil || !strings.Contains(string(pkg), "方案任务包") || !strings.Contains(string(pkg), "不做什么") || strings.Contains(string(pkg), "| 01 | 画面名称") {
		t.Fatalf("package %v %s", err, pkg)
	}
	// A design report does not pass as a plan (结论 must be 方案完成).
	if c := checkNeedReport(w, "结论：设计完成\n"); c.verdict != "" {
		t.Fatalf("design verdict accepted for a plan %+v", c)
	}
	n.deliver(id, planV1)
	w = n.state(id, "pending")
	if w.Label != "等你审核方案" || len(w.Designs) != 1 {
		t.Fatalf("plan v1 %+v", w)
	}
	d := w.Designs[0]
	if d.Kind != "plan" || len(d.Points) != 1 || len(d.Excludes) != 1 || len(d.Flow) != 1 || len(d.Checks) != 1 || len(d.Screens) != 0 {
		t.Fatalf("plan %+v", d)
	}
	r := n.decide(id, Decide{Step: d.Step, Kind: "revise", Text: "先只做好友，不做群。"})
	if !r.Done || r.Latest != 2 {
		t.Fatalf("revise %+v", r)
	}
	w = n.state(id, "ready")
	if w.Step.Input != "plan-v2" {
		t.Fatalf("revised plan step %+v", w.Step)
	}
	n.deliver(id, planV1)
	w = n.state(id, "pending")
	d = w.Designs[1]
	r = n.decide(id, Decide{Step: d.Step, Kind: "approve", Channel: "lark"})
	if !r.Done || r.Latest != 3 || !strings.Contains(r.Text, "批准了方案第 2 版") {
		t.Fatalf("approve plan %+v", r)
	}
	w = n.state(id, "ready")
	if w.Step.Kind != StepDesign || w.Step.Input != "design-v3" || w.Step.MemberID != n.product.ID {
		t.Fatalf("design after plan %+v", w.Step)
	}
	src, err := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if err != nil || !strings.Contains(string(src), "用户批准的方案（第 2 版）") || !strings.Contains(string(src), "这次不做朋友圈") {
		t.Fatalf("design source %v %s", err, src)
	}
	var devs int
	if err := n.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind='develop'", id).Scan(&devs); err != nil || devs != 0 {
		t.Fatalf("develop steps after plan approval %d %v", devs, err)
	}
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w = n.state(id, "pending")
	if w.Label != "等你审核" || w.Designs[2].Kind != "design" {
		t.Fatalf("design v3 %+v", w)
	}
}

// 设计稿要我看 关着：设计稿交上来就自动批准、交给研发，交接记录里写明是自动的；
// 问题版不会自动批准。开着时照旧等你。
func TestDesignGateOff(t *testing.T) {
	n := newNeedFx(t, false)
	n.gates(false, false)
	id := n.need("在家庭账本里加一个邀请家人的入口。")
	w := n.state(id, "ready")
	if w.Step.Input != "design-v1" {
		t.Fatalf("first step %+v", w.Step)
	}
	n.deliver(id, "结论：需要你决定\n\n## 需要你决定\n### 受邀人能记账吗？\n- 能（推荐）：一起记\n- 不能：只能看\n")
	w = n.state(id, "pending")
	if w.Step.Kind != StepDesign {
		t.Fatalf("questions approved by themselves %+v", w.Step)
	}
	n.decide(id, Decide{Step: w.Step.ID, Kind: "answer", Answers: map[string]string{"受邀人能记账吗？": "能"}})
	n.state(id, "ready")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w = n.get(id)
	if w.Step.Kind != StepDevelop || w.Step.MemberID != n.dev.ID {
		t.Fatalf("not handed to dev %+v", w.Step)
	}
	var channel, text string
	if err := n.db.QueryRow("SELECT d.channel,e.text FROM team_decision d JOIN team_event e ON e.step_id=d.step_id AND e.kind='approved' WHERE d.task_id=? AND d.kind='approve'", id).Scan(&channel, &text); err != nil || channel != "auto" || !strings.Contains(text, "设计稿关口关着") {
		t.Fatalf("auto decision %q %q %v", channel, text, err)
	}
	// Running AutoApprove again changes nothing.
	if err := AutoApprove(n.ctx, n.db, n.env, id); err != nil {
		t.Fatal(err)
	}
	var approvals int
	_ = n.db.QueryRow("SELECT COUNT(*) FROM team_decision WHERE task_id=? AND kind='approve'", id).Scan(&approvals)
	if approvals != 1 {
		t.Fatalf("approvals %d", approvals)
	}

	// Gate on again: the next need waits for the owner.
	n.gates(false, true)
	id2 := n.need("账本首页加一个本月预算条。")
	n.state(id2, "ready")
	n.deliver(id2, designV1, "01-members.png", "02-invite.png")
	if w := n.state(id2, "pending"); w.Step.Kind != StepDesign || w.Label != "等你审核" {
		t.Fatalf("gate on %+v", w)
	}
}

// 设计稿关口关着但模块没有研发成员：不自动批准，留着等你，交接记录说明原因。
func TestDesignGateOffNoDev(t *testing.T) {
	n := newNeedFx(t, false)
	n.gates(false, false)
	if _, err := n.db.Exec("DELETE FROM team_member WHERE id=?", n.dev.ID); err != nil {
		t.Fatal(err)
	}
	id := n.need("在家庭账本里加一个邀请家人的入口。")
	n.state(id, "ready")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	if w.Step.Kind != StepDesign {
		t.Fatalf("step %+v", w.Step)
	}
	var text string
	if err := n.db.QueryRow("SELECT text FROM team_event WHERE task_id=? AND kind='auto_hold'", id).Scan(&text); err != nil || !strings.Contains(text, "没能自动批准") {
		t.Fatalf("hold %q %v", text, err)
	}
}

// 新建的团队两个关口默认都开着；编辑时不带 gates 不改它们。
func TestGatesDefault(t *testing.T) {
	f := newWorkFx(t)
	if !f.team.Gates.Plan || !f.team.Gates.Design || !f.team.Gates.Release {
		t.Fatalf("default %+v", f.team.Gates)
	}
	if _, err := Apply(f.ctx, f.db, Change{Action: "edit", TeamID: f.team.ID, Revision: f.team.Revision, Name: f.team.Name, Handoff: f.team.Handoff}, f.ok); err != nil {
		t.Fatal(err)
	}
	f.reload()
	if !f.team.Gates.Plan || !f.team.Gates.Design {
		t.Fatalf("after edit %+v", f.team.Gates)
	}
}
