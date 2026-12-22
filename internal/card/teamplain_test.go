package card

import (
	"strings"
	"testing"

	carddingtalk "agentrelay/internal/card/dingtalk"
	"agentrelay/internal/scheduler"
)

// 复核 4: an AI team result card asks to tap 安排补验 only where it has the
// button. Drawn with buttons (Lark) it keeps its body; the text reply and
// the DingTalk StandardCard fallback show the notice's own text, which
// names only what can be done on the computer: a card without gaps never
// mentions 补验, and no hint is added on top. The bodies are as
// team.ResultCard writes them.
func TestTeamResultWithoutButtons(t *testing.T) {
	head := "T-18 · 本地版本 a7c41e2\n**验收结论：通过**\n"
	foot := "\n独立验收 · 1.5 credits\n"
	where := "**到哪里找**：在 Kiro IDE 里打开文件夹 /x/demo-app 的窗口，在会话列表里找「…0000c1」"
	for _, c := range []struct {
		name        string
		count       int
		body, plain string
		buttons     string
		plainHas    []string
		plainHasNot []string
	}{
		{"with a gap", scheduler.TeamGaps | scheduler.TeamCaution,
			head + "完成 1/2 项检查：1 项实测通过，还有 1 项需要补验。\n🟩🟨" + foot + "点「安排补验」只补缺的这几项，原有结果保留；或回到电脑在「AI 团队 → 协作任务 → T-18」里处理。\n" + where,
			head + "完成 1/2 项检查：1 项实测通过，还有 1 项需要补验。\n🟩🟨" + foot + "要补验缺的这几项，请回到电脑在「AI 团队 → 协作任务 → T-18」里查看证据、点「安排补验」，原有结果保留。\n" + where,
			"查看证据|安排补验", []string{"回到电脑在「AI 团队 → 协作任务 → T-18」里查看证据", "到哪里找"}, []string{"点「安排补验」只补", "没有按钮"}},
		{"all passed", 0,
			head + "完成 1/1 项检查：1 项实测通过。\n🟩" + foot + "回到电脑在「AI 团队 → 协作任务 → T-18」里看完整报告。\n" + where,
			head + "完成 1/1 项检查：1 项实测通过。\n🟩" + foot + "回到电脑在「AI 团队 → 协作任务 → T-18」里看完整报告。\n" + where,
			"查看证据", []string{"看完整报告", "到哪里找"}, []string{"补验", "没有按钮"}},
	} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamResult, Reason: "轻舟账本 · 报表导出验收",
			Text: c.plain, ButtonText: c.body, Number: 18, Count: c.count}
		card, ok := replyCard(r, func(s string) string { return s })
		var texts []string
		for _, b := range card.Buttons {
			texts = append(texts, b.Text)
		}
		if !ok || strings.Join(texts, "|") != c.buttons || card.Body != c.body || card.Plain != c.plain {
			t.Fatalf("%s: card %+v", c.name, card)
		}
		// Without buttons: the text reply and the StandardCard fallback.
		for name, got := range map[string]string{"text": replyText(r), "standard card": carddingtalk.WithoutButtons(card).Body} {
			if got != c.plain {
				t.Errorf("%s, %s: %q", c.name, name, got)
			}
			for _, s := range c.plainHas {
				if !strings.Contains(got, s) {
					t.Errorf("%s, %s: lacks %q", c.name, name, s)
				}
			}
			for _, s := range c.plainHasNot {
				if strings.Contains(got, s) {
					t.Errorf("%s, %s: has %q", c.name, name, s)
				}
			}
		}
		if w := carddingtalk.WithoutButtons(card); w.Buttons != nil || w.Plain != "" {
			t.Errorf("%s: standard card %+v", c.name, w)
		}
	}
}
