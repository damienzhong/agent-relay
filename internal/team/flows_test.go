package team

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 小改动（v25 15a）：交给研发成员，不出设计稿；研发交接只有用户的话和范围；
// 研发做完（已完成）自动交给验收测试，测试的验收依据是用户的话；没做完的
// 停下等你。
func TestSmallChangeFlow(t *testing.T) {
	n := newNeedFx(t, false)
	n.env.Isolation = func(context.Context, Member) string { return "" }
	goal := "设置页的字号改成跟随系统"
	id := n.need(goal, func(in *NeedIntake) { in.Flow = NeedSmall; in.MemberID = n.dev.ID })
	w := n.state(id, "ready")
	if w.NeedFlow != NeedSmall || w.Step.Kind != StepDevelop || w.Step.MemberID != n.dev.ID || w.Source != "小改动" {
		t.Fatalf("small change %+v %+v", w, w.Step)
	}
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if s := string(src); !strings.Contains(s, goal) || strings.Contains(s, "批准的设计报告") || !strings.Contains(s, "做到用户说的") || !strings.Contains(s, "超出设计") {
		t.Fatalf("dev source:\n%s", s)
	}
	pkg, _ := os.ReadFile(filepath.Join(n.env.Handoff, packageOf(w)))
	if s := string(pkg); !strings.Contains(s, "研发任务包 · "+Code(id)+" · 小改动") || !strings.Contains(s, "设计版本：无") {
		t.Fatalf("dev package:\n%s", s)
	}
	j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0)
	if err != nil || problem != "" || j == nil || !strings.Contains(j.Prompt, "按用户说的直接改") {
		t.Fatalf("prepare %+v %q %v", j, problem, err)
	}
	// Not finished: it waits for the owner, nothing goes to the tester.
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // small\n"), 0o600)
	n.deliver(id, strings.Replace(devText(1, "字号跟随系统"), "结论：已完成", "结论：未完成", 1), "01-members.png", "02-invite.png", "03-flow.avi")
	if w = n.state(id, "pending"); n.steps(id, StepTest) != 0 {
		t.Fatalf("an unfinished version went to the tester")
	}
	if _, err := DecideProduct(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Step.ID, Kind: "redesign", Request: n.request()}); err == nil || !strings.Contains(err.Error(), "没有设计稿可改") {
		t.Fatalf("redesigned a small change: %v", err)
	}
	n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "revise", Text: "接着做完"})
	w = n.state(id, "ready")
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // small done\n"), 0o600)
	n.deliver(id, devText(2, "字号跟随系统"), "01-members.png", "02-invite.png", "03-flow.avi")
	w = n.state(id, "ready")
	if w.Step.Kind != StepTest || w.Step.MemberID != n.qa.ID || n.steps(id, StepTest) != 1 {
		t.Fatalf("not on to the tester: %+v", w.Step)
	}
	auto := false
	for _, e := range w.Events {
		auto = auto || strings.Contains(e.Text, "按「小改动」走") && strings.Contains(e.Text, "自动交给")
	}
	if !auto {
		t.Fatalf("no auto pass event %+v", w.Events)
	}
	src, _ = os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if s := string(src); !strings.Contains(s, "验收依据是用户的话") || !strings.Contains(s, "做到用户说的："+goal) {
		t.Fatalf("test source:\n%s", s)
	}
	// The same words again open the same task.
	in := NeedIntake{TeamID: n.team.ID, ModuleID: n.team.Modules[0].ID, MemberID: n.dev.ID, Goal: goal, Flow: NeedSmall, Request: n.request()}
	if again, existing, err := CreateNeed(n.ctx, n.db, n.env, in); err != nil || !existing || again != id {
		t.Fatalf("again %d %v %v", again, existing, err)
	}
}

// 修问题：交接写明先复现、补回归测试；交给产品成员或不认识的流程都不行。
func TestFixFlow(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("登录页点两下就闪退", func(in *NeedIntake) { in.Flow = NeedFix; in.MemberID = n.dev.ID })
	w := n.state(id, "ready")
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if s := string(src); !strings.Contains(s, "复现") || !strings.Contains(s, "回归测试") || !strings.Contains(s, "修问题") {
		t.Fatalf("fix source:\n%s", s)
	}
	if w.Deliverables[0] != "复现步骤、修复和回归测试" {
		t.Fatalf("deliverables %v", w.Deliverables)
	}
	for _, in := range []NeedIntake{
		{Flow: NeedFix, MemberID: n.product.ID},
		{Flow: NeedSolo, MemberID: n.dev.ID},
		{Flow: "x", MemberID: n.dev.ID},
	} {
		in.TeamID, in.ModuleID, in.Goal, in.Request = n.team.ID, n.team.Modules[0].ID, "另一个问题", n.request()
		if _, _, err := CreateNeed(n.ctx, n.db, n.env, in); err == nil {
			t.Errorf("created %+v", in)
		}
	}
}
