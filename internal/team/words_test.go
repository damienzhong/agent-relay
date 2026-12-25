package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 固定词：暂停、继续、取消在本机直接做，同一条消息重复送达不再做；进度只读；先做让
// 它排到可开始的最前面。
func TestFixedWords(t *testing.T) {
	n := newNeedFx(t, false)
	a := n.need("在家庭账本里加一个邀请家人的入口。")
	b := n.need("账本首页加一个本月预算条。")
	n.state(a, "ready")
	n.state(b, "ready")
	ids, _ := Ready(n.ctx, n.db)
	if len(ids) != 2 || ids[0] != a {
		t.Fatalf("ready %v", ids)
	}
	if _, text, err := DoWord(n.ctx, n.db, n.env, b, WordFirst, "ev-1", ""); err != nil || !strings.Contains(text, "插队") {
		t.Fatalf("first %q %v", text, err)
	}
	if ids, _ = Ready(n.ctx, n.db); ids[0] != b {
		t.Fatalf("after first %v", ids)
	}
	if _, text, _ := DoWord(n.ctx, n.db, n.env, b, WordFirst, "ev-2", ""); !strings.Contains(text, "已经排在前面") {
		t.Fatalf("first again %q", text)
	}
	if _, text, err := DoWord(n.ctx, n.db, n.env, a, WordPause, "ev-3", ""); err != nil || !strings.Contains(text, "已暂停") {
		t.Fatalf("pause %q %v", text, err)
	}
	n.state(a, "paused")
	if _, text, _ := DoWord(n.ctx, n.db, n.env, a, WordPause, "ev-3", ""); !strings.Contains(text, "已经暂停") {
		t.Fatalf("pause again %q", text)
	}
	if _, text, err := DoWord(n.ctx, n.db, n.env, a, WordProgress, "ev-4", ""); err != nil || !strings.Contains(text, T(a)) || !strings.Contains(text, "没有调用 AI") {
		t.Fatalf("progress %q %v", text, err)
	}
	if _, _, err := DoWord(n.ctx, n.db, n.env, a, WordResume, "ev-5", ""); err != nil {
		t.Fatal(err)
	}
	if w := n.get(a); w.State == "paused" {
		t.Fatalf("resume %s", w.State)
	}
	if _, text, err := DoWord(n.ctx, n.db, n.env, a, WordCancel, "ev-6", ""); err != nil || !strings.Contains(text, "已取消") {
		t.Fatalf("cancel %q %v", text, err)
	}
	n.state(a, "cancelled")
	if _, text, _ := DoWord(n.ctx, n.db, n.env, a, WordResume, "ev-7", ""); !strings.Contains(text, "已经取消") {
		t.Fatalf("after cancel %q", text)
	}
	if err := RecordCard(n.ctx, n.db, "om_1", b, 1); err != nil {
		t.Fatal(err)
	}
	if id, _ := CardTask(n.ctx, n.db, "om_1"); id != b {
		t.Fatalf("card task %d", id)
	}
	if id, _ := CardTask(n.ctx, n.db, "om_2"); id != 0 {
		t.Fatalf("unknown card %d", id)
	}
}

func T(id int64) string { return Code(id) }

// 换流程（v25 15a）：第一步还没交结果时，回「按小改动做」把这件事取消，同样的话按
// 小改动重新交给研发；同一条消息再送一次不再做；已经是这种流程的说清楚；第一步交
// 了结果就不换；换掉的那件不算你按字挑后留下的选择。
func TestSwitchFlowWord(t *testing.T) {
	n := newNeedFx(t, false)
	a := n.need("设置页的字号改成跟随系统", func(in *NeedIntake) { in.Guess = NeedSmall })
	n.state(a, "ready")
	if h := FlowHint(n.ctx, n.db, n.get(a)); !strings.Contains(h, "新功能") || !strings.Contains(h, "按小改动做") {
		t.Fatalf("hint %q", h)
	}
	if _, text, _ := DoWord(n.ctx, n.db, n.env, a, WordFeature, "ev-1", ""); !strings.Contains(text, "已经是按「新功能」走") {
		t.Fatalf("same flow %q", text)
	}
	_, text, err := DoWord(n.ctx, n.db, n.env, a, WordSmall, "ev-2", "")
	if err != nil || !strings.Contains(text, "按「小改动」做") || !strings.Contains(text, Code(a)+" 已取消") {
		t.Fatalf("switch %q %v", text, err)
	}
	n.state(a, "cancelled")
	var b int64
	var guess string
	n.db.QueryRow("SELECT id,need_guess FROM team_task WHERE need_flow='small'").Scan(&b, &guess)
	w := n.state(b, "ready")
	if w.Goal != "设置页的字号改成跟随系统" || w.Step.MemberID != n.dev.ID || w.Step.Kind != StepDevelop || guess != NeedSmall {
		t.Fatalf("new need %+v %q", w, guess)
	}
	var old string
	n.db.QueryRow("SELECT need_guess FROM team_task WHERE id=?", a).Scan(&old)
	if old != "" {
		t.Fatalf("cancelled one kept its guess %q", old)
	}
	if _, text, _ := DoWord(n.ctx, n.db, n.env, a, WordSmall, "ev-2", ""); !strings.Contains(text, "已经取消") {
		t.Fatalf("again %q", text)
	}
	var needs int
	n.db.QueryRow("SELECT COUNT(*) FROM team_task").Scan(&needs)
	if needs != 2 {
		t.Fatalf("%d needs", needs)
	}
	// Delivered: the flow stays.
	n.env.Isolation = nil
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // small\n"), 0o600)
	n.deliver(b, strings.Replace(devText(1, "字号"), "结论：已完成", "结论：未完成", 1), "01-members.png", "02-invite.png", "03-flow.avi")
	n.state(b, "pending")
	if h := FlowHint(n.ctx, n.db, n.get(b)); h != "" {
		t.Fatalf("hint after delivery %q", h)
	}
	if _, text, _ := DoWord(n.ctx, n.db, n.env, b, WordSolo, "ev-3", ""); !strings.Contains(text, "已经开始的活不换流程") {
		t.Fatalf("switched after delivery %q", text)
	}
}

// 手机进成员会话（⑲～㉒）：成员会话卡片的编号和成员互相换算，和长期团队的汇报分开；
// 按名字找成员，认不出就列全部；插一句话的回复看它在不在做；读到了的卡片带上原话
// 和它的回复（遮掉密钥）。
func TestMemberPhoneHelpers(t *testing.T) {
	n := newNeedFx(t, false)
	if id := MemberCardID(7); MemberOfCard(id) != 7 || MemberOfCard(-7) != 0 || MemberOfCard(12) != 0 {
		t.Fatalf("card id %d", id)
	}
	m, list, err := FindMember(n.ctx, n.db, n.dev.Name)
	if err != nil || m == nil || m.ID != n.dev.ID || list != nil || m.State != "空闲" {
		t.Fatalf("find %+v %v %v", m, list, err)
	}
	if m, _, _ := FindMember(n.ctx, n.db, n.team.Name+"的"+n.qa.Name); m == nil || m.ID != n.qa.ID {
		t.Fatalf("by team %+v", m)
	}
	if m, list, _ := FindMember(n.ctx, n.db, "不存在的人"); m != nil || len(list) != 3 {
		t.Fatalf("unknown %+v %d", m, len(list))
	}
	id := n.need("加一个邀请家人的入口")
	if got, _ := MemberOfTask(n.ctx, n.db, id); got != n.product.ID {
		t.Fatalf("member of task %d", got)
	}
	if !strings.Contains(AsideSaid(true), "不打断") || !strings.Contains(AsideSaid(false), "下次开工") {
		t.Fatal("aside said")
	}
	title, text := AsideRead("App", "研发", n.get(id), []Aside{{Text: "先别等我", At: 1}}, "收到 token=ghp_abcdefghijklmnopqrstuvwxyz0123456789", nil)
	if title != "App 读到了你插的话" || !strings.Contains(text, "先别等我") || !strings.Contains(text, Code(id)) || strings.Contains(text, "ghp_abcdefghijklmnopqrstuvwxyz0123456789") {
		t.Fatalf("read %q %q", title, text)
	}
}
