package card

import (
	"strings"
	"testing"

	carddingtalk "agentrelay/internal/card/dingtalk"
	"agentrelay/internal/scheduler"
)

// P2.3.3 global test: the AI team's notices (design, product, 附件未送达)
// reach DingTalk as the notice's own text, which names the computer; they
// never go through the two-button advanced card, so the third button
// (通过体验, 批准设计) is not cut off there but absent, and the text says
// where to do it.
func TestGTTeamNoticesOnDingTalkAreText(t *testing.T) {
	plain := "**成品第 1 版**\n仅送测第 1 版，不含发布授权。\n这个渠道用不了按钮：回到电脑在「AI 团队 → 协作任务 → T-1」里看成品、反馈修改或通过体验。"
	for _, c := range []struct {
		word  string
		count int
	}{
		{scheduler.NoticeTeamProduct, 1 * scheduler.TeamDesignStep},
		{scheduler.NoticeTeamDesign, 1 * scheduler.TeamDesignStep},
		{scheduler.NoticeTeamResend, 1*scheduler.TeamDesignStep + 2},
	} {
		r := scheduler.Reply{Chat: chatFor(2), Kind: scheduler.ReplyNotice, Word: c.word, Reason: "轻舟账本 / T-1", Text: plain, ButtonText: "有按钮的正文", Number: 1, Count: c.count}
		if got := replyText(r); got != plain || !strings.Contains(got, "回到电脑") {
			t.Errorf("%s on DingTalk: %q", c.word, got)
		}
		// The Lark card of the same notice keeps its buttons.
		card, ok := replyCard(scheduler.Reply{Chat: chatFor(1), Kind: r.Kind, Word: r.Word, Reason: r.Reason, Text: r.Text, ButtonText: r.ButtonText, Number: 1, Count: c.count}, func(s string) string { return s })
		if !ok || len(card.Buttons) < 2 {
			t.Errorf("%s on Lark: %+v", c.word, card)
		}
		// Were it drawn as a StandardCard, the buttons go and its text stays.
		if w := carddingtalk.WithoutButtons(card); w.Buttons != nil || !strings.Contains(w.Body, plain) {
			t.Errorf("%s standard card: %+v", c.word, w)
		}
	}
}
