package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 交付说明先自检（T-9）：已完成的一版引用了不存在的截图，AgentRelay 自己退给研发只改
// 交付说明，用户看不到这一版的「文件不见了」；第二版还有问题就照常交给用户，不再退。
// 对照（T-10）和两种环境（T-11）写进任务包；对照一节读出来，未覆盖的标出来。
func TestDeliverySelfCheck(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.approved("加一个邀请家人的入口")
	pkg, _ := os.ReadFile(filepath.Join(n.env.Handoff, packageOf(w)))
	if s := string(pkg); !strings.Contains(s, "## 验收要点逐条对照") || !strings.Contains(s, "本机默认环境（不改 TMPDIR、HOME）") {
		t.Fatalf("package:\n%s", s)
	}
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600)
	cover := "\n## 验收要点逐条对照\n- 成员页可以发起邀请：TestInvite\n- 邀请链接过期：未覆盖（缺真实时钟）\n"
	n.deliver(id, devText(1, "新增邀请入口")+cover, "01-members.png", "03-flow.avi") // 02-invite.png is missing
	w = n.state(id, "ready")
	if w.Step.Kind != StepDevelop || w.Step.Round != 2 {
		t.Fatalf("not sent back %+v", w.Step)
	}
	back := false
	for _, e := range w.Events {
		back = back || strings.Contains(e.Text, "自动退给") && strings.Contains(e.Text, "只退这一次")
	}
	if !back {
		t.Fatalf("events %+v", w.Events)
	}
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if s := string(src); !strings.Contains(s, "「邀请权限」的文件不见了") || !strings.Contains(s, "只改交付说明") {
		t.Fatalf("dev source:\n%s", s)
	}
	p := w.Products[0]
	if len(p.Cover) != 2 || p.Cover[0].Proof != "TestInvite" || p.Cover[0].Missing || !p.Cover[1].Missing || p.Cover[1].Point != "邀请链接过期" {
		t.Fatalf("cover %+v", p.Cover)
	}
	// Still broken: the owner sees it, nothing more goes back.
	n.deliver(id, devText(2, "新增邀请入口")+cover, "01-members.png", "03-flow.avi")
	w = n.state(id, "pending")
	if w.Step.Round != 2 || n.steps(id, StepDevelop) != 2 {
		t.Fatalf("sent back twice %+v", w.Step)
	}
	card, err := ProductCard(n.ctx, n.db, n.env, id)
	if err != nil || !strings.Contains(card.Body, "验收要点未覆盖 1 条") || !strings.Contains(card.Body, "邀请链接过期") {
		t.Fatalf("card %v\n%s", err, card.Body)
	}
	// A clean note goes to the owner at once.
	id2, w2 := n.approved("账本首页加一个本月预算条")
	os.WriteFile(filepath.Join(w2.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600)
	n.deliver(id2, devText(1, "预算条"), "01-members.png", "02-invite.png", "03-flow.avi")
	if w2 = n.state(id2, "pending"); w2.Step.Round != 1 || len(w2.Products[0].Cover) != 0 {
		t.Fatalf("clean note %+v", w2.Step)
	}
}

func TestCoverLine(t *testing.T) {
	for in, want := range map[string]Cover{
		"要点甲：TestA":    {Point: "要点甲", Proof: "TestA"},
		"要点乙: 未覆盖（原因）": {Point: "要点乙", Proof: "未覆盖（原因）", Missing: true},
		"要点丙：":         {Point: "要点丙", Missing: true},
	} {
		if c, ok := coverLine(in); !ok || c != want {
			t.Errorf("%q: %+v %v", in, c, ok)
		}
	}
	for _, bad := range []string{"没有冒号", "：只有证据", "| a | b |"} {
		if _, ok := coverLine(bad); ok {
			t.Errorf("%q read", bad)
		}
	}
}
