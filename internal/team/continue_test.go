package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// unfinishedText is a developer report whose conclusion is 未完成: the copy
// has no finished version, so no product version is recorded.
const unfinishedText = "结论：未完成\n补充：成员页的邀请入口做了一半，权限还没接。\n\n## 改动摘要\n- 加了邀请入口的页面\n\n## 自测检查项\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 成员页可以发起邀请 | 未验证 | 权限没接，没法测 |\n"

// 研发说没做完：「让研发继续做」开出第 N+1 轮，从同一版设计的提交重新做，
// 旧轮次和它的报告保留；同一个请求重复提交只开一轮；研发没说没做完时拒绝。
func TestContinueUnfinishedRound(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.approved("加一个邀请家人的入口")
	if err := os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n.deliver(id, unfinishedText)
	w = n.state(id, "pending")
	if !strings.HasPrefix(w.Reason, "研发交付说明：未完成") || w.Step.Kind != StepDevelop || w.Step.Round != 1 {
		t.Fatalf("unfinished round %q %+v", w.Reason, w.Step)
	}
	// The unfinished report is listed, but it has no digest: nothing can be
	// passed to testing from it.
	if len(w.Products) != 1 || w.Products[0].Verdict != "未完成" || w.Products[0].Digest != "" {
		t.Fatalf("unfinished round products %+v", w.Products)
	}

	req := n.request()
	if err := n.act(id, "continue", func(a *Action) { a.Request = req }); err != nil {
		t.Fatalf("continue: %v", err)
	}
	w = n.state(id, "ready")
	if w.Step.Kind != StepDevelop || w.Step.Round != 2 || w.Step.MemberID != n.dev.ID {
		t.Fatalf("round 2 %+v", w.Step)
	}
	if n.steps(id, StepDevelop) != 2 {
		t.Fatalf("develop steps %d, want the unfinished round kept and round 2 added", n.steps(id, StepDevelop))
	}
	if strings.Contains(w.Step.Input, "@r") {
		t.Fatalf("round 2 should start from the design, not a product version: %s", w.Step.Input)
	}

	// The same request again changes nothing.
	if err := n.act(id, "continue", func(a *Action) { a.Request = req }); err != nil {
		t.Fatalf("repeat continue: %v", err)
	}
	if n.steps(id, StepDevelop) != 2 {
		t.Fatalf("repeated request opened another round: %d develop steps", n.steps(id, StepDevelop))
	}

	// A new request while round 2 is under way is refused: the task is no
	// longer pending.
	if err := n.act(id, "continue", func(a *Action) { a.Request = n.request() }); err == nil {
		t.Fatal("continued while round 2 was under way")
	}
	if n.steps(id, StepDevelop) != 2 {
		t.Fatalf("refused request still opened a round: %d", n.steps(id, StepDevelop))
	}
}

// 没做完的一版：「反馈修改」的话和「让研发继续做」都要进下一轮的研发交接，
// 并指回上一版的交付说明和副本。以前这两种情况下一轮什么都收不到。
func TestUnfinishedFeedbackReachesNextRound(t *testing.T) {
	for _, tc := range []struct{ name, kind string }{{"revise", "revise"}, {"continue", "continue"}} {
		t.Run(tc.name, func(t *testing.T) {
			n := newNeedFx(t, false)
			id, w := n.approved("加一个邀请家人的入口")
			if err := os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			n.deliver(id, unfinishedText)
			w = n.state(id, "pending")
			const words = "这一轮把界面做完，缺 key 的项写未验证"
			if tc.kind == "revise" {
				if r := n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "revise", Text: words}); !r.Done {
					t.Fatalf("revise %+v", r)
				}
			} else if err := n.act(id, "continue"); err != nil {
				t.Fatal(err)
			}
			w = n.state(id, "ready")
			if w.Step.Round != 2 {
				t.Fatalf("round %d", w.Step.Round)
			}
			src, err := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
			if err != nil {
				t.Fatal(err)
			}
			s := string(src)
			for _, want := range []string{"上一版（成品第 1 版）没做完", "develop-r1/report-", "先把它的改动搬过来"} {
				if !strings.Contains(s, want) {
					t.Fatalf("round 2 source has no %q:\n%s", want, s)
				}
			}
			if tc.kind == "revise" && !strings.Contains(s, words) {
				t.Fatalf("round 2 source lost the owner's feedback:\n%s", s)
			}
			if strings.Contains(s, "接着它改，不用从头做") {
				t.Fatalf("round 2 source says the copy was copied from an unfinished version:\n%s", s)
			}
		})
	}
}

// A need whose developer reported 已完成 is not offered 继续做.
func TestContinueRefusedWhenFinished(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.approved("加一个邀请家人的入口")
	if err := os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n.deliver(id, devText(1, "新增邀请入口"), "01-members.png", "02-invite.png", "03-flow.avi")
	n.state(id, "pending")
	if err := n.act(id, "continue", func(a *Action) { a.Request = n.request() }); err == nil {
		t.Fatal("a finished round can be continued")
	}
	if n.steps(id, StepDevelop) != 1 {
		t.Fatalf("develop steps %d after a refused continue", n.steps(id, StepDevelop))
	}
}
