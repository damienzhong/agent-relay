package team

import (
	"strings"
	"testing"
)

// 中途改需求：长按需求卡片说要改什么，AgentRelay 不调用模型，列出要返工的部分和
// 前面几步花的时间，等用户回固定词；同一条消息重复送达只记一次。
func TestChangeOfNeed(t *testing.T) {
	n := newNeedFx(t, false)

	// A design waiting for the owner: 按新计划做 sends it back with the change.
	id := n.need("在家庭账本里加一个邀请家人的入口。")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	n.state(id, "pending")
	_, text, err := DoWord(n.ctx, n.db, n.env, id, WordChange, "ev-1", "再加个按住说话就开始录")
	if err != nil || !strings.Contains(text, "需求变了") || !strings.Contains(text, "按新计划做 / 做完再加 / 先不加") {
		t.Fatalf("change %q %v", text, err)
	}
	if _, _, err := DoWord(n.ctx, n.db, n.env, id, WordChange, "ev-1", "再加个按住说话就开始录"); err != nil {
		t.Fatal(err)
	}
	var rows int
	n.db.QueryRow("SELECT COUNT(*) FROM team_change WHERE task_id=?", id).Scan(&rows)
	if rows != 1 {
		t.Fatalf("changes %d", rows)
	}
	before := n.steps(id, StepDesign)
	if _, text, err = DoWord(n.ctx, n.db, n.env, id, WordReplan, "ev-2", ""); err != nil || !strings.Contains(text, "退回给产品成员") {
		t.Fatalf("replan %q %v", text, err)
	}
	if after := n.steps(id, StepDesign); after != before+1 {
		t.Fatalf("design steps %d → %d", before, after)
	}
	if _, text, _ = DoWord(n.ctx, n.db, n.env, id, WordReplan, "ev-3", ""); !strings.Contains(text, "没有等你定的需求变化") {
		t.Fatalf("nothing waits %q", text)
	}

	// Past its designs: 按新计划做 cancels it and gives it again with the change.
	b, _ := n.approved("账本首页加一个本月预算条。")
	_, text, _ = DoWord(n.ctx, n.db, n.env, b, WordChange, "ev-4", "预算条改成按周")
	if !strings.Contains(text, "设计稿：跟着方案重画") || strings.Contains(text, "开发：") {
		t.Fatalf("rework %q", text)
	}
	if _, text, err = DoWord(n.ctx, n.db, n.env, b, WordReplan, "ev-5", ""); err != nil || !strings.Contains(text, "已取消") || !strings.Contains(text, "从方案开始") {
		t.Fatalf("replan after designs %q %v", text, err)
	}
	if n.get(b).State != "cancelled" {
		t.Fatalf("old need %s", n.get(b).State)
	}
	var goal string
	n.db.QueryRow("SELECT goal FROM team_task WHERE id=(SELECT MAX(id) FROM team_task)").Scan(&goal)
	if !strings.Contains(goal, "账本首页加一个本月预算条") || !strings.Contains(goal, "【中途改的需求】\n预算条改成按周") {
		t.Fatalf("new need goal %q", goal)
	}

	// 做完再加: a draft of a new need; 先不加: nothing changes.
	c := n.need("设置页加一个导出入口。")
	DoWord(n.ctx, n.db, n.env, c, WordChange, "ev-6", "导出也支持 PDF")
	if _, text, err = DoWord(n.ctx, n.db, n.env, c, WordLater, "ev-7", ""); err != nil || !strings.Contains(text, "自动交给产品成员") {
		t.Fatalf("later %q %v", text, err)
	}
	DoWord(n.ctx, n.db, n.env, c, WordChange, "ev-8", "算了")
	if _, text, _ = DoWord(n.ctx, n.db, n.env, c, WordDrop, "ev-9", ""); !strings.Contains(text, "先不加") {
		t.Fatalf("drop %q", text)
	}
	var states string
	n.db.QueryRow("SELECT group_concat(state, ',') FROM (SELECT state FROM team_change WHERE task_id=? ORDER BY id)", c).Scan(&states)
	if states != "later,dropped" {
		t.Fatalf("states %q", states)
	}

	// The saved need waits as a draft until c ends, then goes to the product
	// member by itself, once.
	var follow int64
	n.db.QueryRow("SELECT follow_task FROM team_change WHERE task_id=? AND state='later'", c).Scan(&follow)
	if follow == 0 || n.get(follow).State != "draft" || !strings.Contains(n.get(follow).Goal, "导出也支持 PDF") {
		t.Fatalf("follow-up %d", follow)
	}
	if got, _ := StartFollowUps(n.ctx, n.db, n.env, c); len(got) != 0 {
		t.Fatalf("started before c ended: %v", got)
	}
	if err := n.act(c, "cancel"); err != nil {
		t.Fatal(err)
	}
	if st := n.get(follow).State; st == "draft" || st == "cancelled" {
		t.Fatalf("follow-up after c ended: %s", st)
	}
	if got, _ := StartFollowUps(n.ctx, n.db, n.env, c); len(got) != 0 {
		t.Fatalf("started twice: %v", got)
	}
}

// 按新计划做 while the product member is writing: the change goes to it as
// an aside, read before it hands the design in.
func TestChangeWhileProductWrites(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("账单页加一个按月筛选。")
	n.state(id, "ready")
	DoWord(n.ctx, n.db, n.env, id, WordChange, "ev-1", "再加按周筛选")
	_, text, err := DoWord(n.ctx, n.db, n.env, id, WordReplan, "ev-2", "")
	if err != nil || !strings.Contains(text, "交稿前会先读到") {
		t.Fatalf("replan %q %v", text, err)
	}
	as, err := Asides(n.ctx, n.db, n.product.ID, 10)
	if err != nil || len(as) != 1 || as[0].Text != "再加按周筛选" || as[0].Run != 0 {
		t.Fatalf("asides %+v %v", as, err)
	}
	if n.get(id).State != "ready" {
		t.Fatalf("state %s", n.get(id).State)
	}
}

// 改需求的卡片：说明多花多少（照前面几步实际用的时间和额度，额度按本月上限折成百分比），
// 新计划照这件事的流程写；ChangeCard 认得出这段话，手机上画成带三个按钮的卡片。
func TestChangeEstimate(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("在家庭账本里加一个邀请家人的入口。")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.get(id)
	if _, err := n.db.Exec(`INSERT INTO team_run (task_id,attempt_id,member_id,tool,session_key,write_dir,state,created_at,started_at,ended_at,credits)
 VALUES (?,?,?,'codex','k','d','ended',1,1000,1000+36*60000+1000,20)`, id, w.Step.Attempt.ID, n.product.ID); err != nil {
		t.Fatal(err)
	}
	n.env.Quota = func() (float64, float64) { return 100, 1000 }
	_, text, err := DoWord(n.ctx, n.db, n.env, id, WordChange, "ev-e1", "再加个按住说话就开始录")
	if err != nil || !ChangeCard(text) || !strings.Contains(text, "多花约 36 分钟，额度多约 2%") || !strings.Contains(text, "新计划：方案（你看）› 设计稿（你看）› 开发 › 测试 › 合进 main") {
		t.Fatalf("%q %v", text, err)
	}
	n.env.Quota = nil
	if _, text, _ = DoWord(n.ctx, n.db, n.env, id, WordChange, "ev-e2", "再加个松手就停"); !strings.Contains(text, "额度多约 20 credits") {
		t.Fatalf("%q", text)
	}
	// Nothing done yet: nothing more to spend; a small change keeps its flow.
	s := n.need("设置页字号跟随系统", func(in *NeedIntake) { in.Flow, in.MemberID = NeedSmall, n.dev.ID })
	if _, text, _ = DoWord(n.ctx, n.db, n.env, s, WordChange, "ev-e3", "顺便把行距也改了"); !strings.Contains(text, "几乎不多花") || !strings.Contains(text, "新计划：开发 › 测试 › 合进 main") {
		t.Fatalf("%q", text)
	}
	if ChangeCard("一次最多 2000 个字，分几次说。") {
		t.Fatal("not a change card")
	}
}
