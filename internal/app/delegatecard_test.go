package app

import (
	"strings"
	"testing"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/team"
)

// 手机卡片：一个问题时能直接改选（按钮跳过已选的那个）；几个问题只给收回；提议的卡片两个按钮。
func TestDelegateCard(t *testing.T) {
	q := team.Question{Q: "识别放哪？", Options: []team.Option{{Label: "手机", Recommended: true}, {Label: "服务端"}}}
	u := &team.DelegatedUse{ID: 5, Team: "骑牛记账本", Code: "T-46", Questions: []team.Question{q}, Answers: []team.Answer{{Q: q.Q, A: "手机"}}}
	title, body, num, n := delegateCard(team.DelegateCard{Use: u})
	if title != "替你定了 · 按你的习惯" || num != 5 || n != scheduler.DelegateUse+20 || !strings.Contains(body, "✓ A · 手机（推荐）") {
		t.Fatalf("%s %s %d %d", title, body, num, n)
	}
	u.Questions = append(u.Questions, q)
	if _, body, _, n := delegateCard(team.DelegateCard{Use: u}); n != scheduler.DelegateMulti || !strings.Contains(body, "回电脑") {
		t.Fatalf("%s %d", body, n)
	}
	if title, _, num, n := delegateCard(team.DelegateCard{Proposal: &team.Delegation{ID: 2, Team: "慧赢", Why: "你最近 8 次…"}}); title != "要不要交给它定？" || num != 2 || n != scheduler.DelegateProposal {
		t.Fatalf("%s %d %d", title, num, n)
	}
}
