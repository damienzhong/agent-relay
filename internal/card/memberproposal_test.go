package card

import (
	"testing"

	"agentrelay/internal/scheduler"
)

// 分工提议卡片：按钮写要换成哪个工具，还有「不换」。
func TestMemberProposalCard(t *testing.T) {
	c, ok := replyCard(scheduler.Reply{Kind: scheduler.ReplyNotice, Word: scheduler.NoticeMember, Reason: "分工提议", Text: "x", ButtonText: "x", Number: 7, Count: 2}, func(s string) string { return s })
	if !ok || c.Title != "分工提议" || len(c.Buttons) != 2 || c.Buttons[0].Text != "换成 Codex" || c.Buttons[0].Callback.Option != "mem-ok" || c.Buttons[0].Callback.ID != "7" || c.Buttons[1].Callback.Option != "mem-no" {
		t.Fatalf("%+v", c)
	}
}
