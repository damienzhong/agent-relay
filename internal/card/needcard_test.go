package card

import (
	"strings"
	"testing"

	"agentrelay/internal/card/lark"
	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
)

// A need's design card (P2.3.2): the three buttons name the version (an
// old card's tap is told apart), 批准并生成指令 when the team works in the
// IDE only, no buttons for questions answered on the computer; the values
// go to Lark and back.
func TestTeamDesignButtons(t *testing.T) {
	for _, c := range []struct {
		count   int
		title   string
		buttons string
		options string
	}{
		{2 * scheduler.TeamDesignStep, "请审核设计稿", "查看设计稿|提出修改|批准设计并开发", "design-v2|revise-v2|approve-v2"},
		{3*scheduler.TeamDesignStep | scheduler.TeamManual, "请审核设计稿", "查看设计稿|提出修改|批准并生成指令", "design-v3|revise-v3|approve-v3"},
		{1*scheduler.TeamDesignStep | scheduler.TeamQuestion, "有问题等你决定", "", ""},
	} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamDesign, Reason: "轻舟账本 / T-19 · 邀请家人一起记账",
			Text: "**第 2 版设计稿**\n仅限第 2 版，不含推送、合并或发布。", Number: 19, Count: c.count}
		card, ok := replyCard(r, func(s string) string { return s })
		var texts, opts []string
		for _, b := range card.Buttons {
			texts, opts = append(texts, b.Text), append(opts, b.Callback.Option)
			v, err := lark.Value(b.Callback)
			if err != nil {
				t.Fatalf("value of %q: %v", b.Text, err)
			}
			raw := map[string]any{}
			for k, x := range v {
				raw[k] = x
			}
			if back, err := lark.ParseValue(raw); err != nil || back != b.Callback || back.ID != "19" || back.Object != im.CallbackTeam {
				t.Fatalf("round trip of %q: %+v %v", b.Text, back, err)
			}
		}
		if !ok || card.Title != c.title || strings.Join(texts, "|") != c.buttons || strings.Join(opts, "|") != c.options || !strings.Contains(card.Body, "轻舟账本 / T-19") {
			t.Fatalf("count %d: card %+v", c.count, card)
		}
	}
	for _, bad := range []string{"approve", "approve-v0", "approve-v", "merge-v2", "approve-v2x"} {
		if im.TeamOption(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
