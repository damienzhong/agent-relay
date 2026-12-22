package card

import (
	"strings"
	"testing"

	"agentrelay/internal/card/lark"
	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
)

// The 代理断了 notice on Lark: a button for each stand-in model (the one in
// use first), then 不换; the button values go to Lark and back.
func TestProxyDownNoticeButtons(t *testing.T) {
	r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeProxyDown,
		Text: "本机代理 **127.0.0.1:7890** 已经连不上 **10 分钟** 了。", Choices: []string{"grok-4.7", "kimi-k3"}, Reason: "kimi-k3"}
	c, ok := replyCard(r, func(s string) string { return s })
	if !ok || c.Title != "代理断了" || !strings.Contains(c.Body, "**127.0.0.1&#58;7890**") {
		t.Fatalf("card %+v", c)
	}
	var texts []string
	for _, b := range c.Buttons {
		texts = append(texts, b.Text)
		v, err := lark.Value(b.Callback)
		if err != nil {
			t.Fatalf("value of %q: %v", b.Text, err)
		}
		raw := map[string]any{}
		for k, x := range v {
			raw[k] = x
		}
		if back, err := lark.ParseValue(raw); err != nil || back != b.Callback {
			t.Fatalf("round trip of %q: %+v %v", b.Text, back, err)
		}
	}
	if strings.Join(texts, "|") != "正在用 kimi-k3|临时用 grok-4.7|不换" {
		t.Fatalf("buttons %q", texts)
	}
}

// A work site write from this Mac in the notification chat: orange (red
// in production), 允许 and 不允许 with the write's number; the values go
// to Lark and back.
func TestWorkSiteWriteNoticeButtons(t *testing.T) {
	for word, title := range map[string]string{scheduler.NoticeWorkSiteWrite: "AI 想在工作站点上做写操作",
		scheduler.NoticeWorkSiteWriteProd: "AI 想在生产环境的工作站点上做写操作"} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: word, Text: "站点：apollo-qa\n\nPUT https://x/item", Number: 7}
		c, ok := replyCard(r, func(s string) string { return s })
		if !ok || c.Title != title || len(c.Buttons) != 2 || c.Buttons[0].Text != "允许" || c.Buttons[1].Text != "不允许" {
			t.Fatalf("card %+v", c)
		}
		for _, b := range c.Buttons {
			v, err := lark.Value(b.Callback)
			if err != nil {
				t.Fatalf("value of %q: %v", b.Text, err)
			}
			raw := map[string]any{}
			for k, x := range v {
				raw[k] = x
			}
			if back, err := lark.ParseValue(raw); err != nil || back != b.Callback || back.ID != "7" {
				t.Fatalf("round trip of %q: %+v %v", b.Text, back, err)
			}
		}
	}
}

// An AI team result card: its title, 查看证据 and (checks missing) 安排补验;
// after 安排补验 the steps and 稍后处理. The values go to Lark and back.
func TestTeamResultButtons(t *testing.T) {
	for _, c := range []struct {
		word    string
		count   int
		title   string
		buttons string
	}{
		{scheduler.NoticeTeamResult, 1, "轻舟账本 · 报表导出验收", "查看证据|安排补验"},
		{scheduler.NoticeTeamResult, 0, "轻舟账本 · 报表导出验收", "查看证据"},
		{scheduler.NoticeTeamSupplement, 0, "安排补验 · 轻舟账本 · 报表导出验收", "查看样例与验证步骤|稍后处理"},
		{scheduler.NoticeTeamReply, 0, "轻舟账本 · 报表导出验收", ""},
	} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: c.word, Reason: "轻舟账本 · 报表导出验收", Text: "T-18 · 本地版本 a7c41e2\n**建议暂缓上线**", Number: 18, Count: c.count}
		card, ok := replyCard(r, func(s string) string { return s })
		var texts []string
		for _, b := range card.Buttons {
			texts = append(texts, b.Text)
			v, err := lark.Value(b.Callback)
			if err != nil {
				t.Fatalf("value of %q: %v", b.Text, err)
			}
			raw := map[string]any{}
			for k, x := range v {
				raw[k] = x
			}
			if back, err := lark.ParseValue(raw); err != nil || back != b.Callback || back.ID != "18" || back.Object != im.CallbackTeam {
				t.Fatalf("round trip of %q: %+v %v", b.Text, back, err)
			}
		}
		if !ok || card.Title != c.title || strings.Join(texts, "|") != c.buttons || !strings.Contains(card.Body, "**建议暂缓上线**") {
			t.Fatalf("%s card %+v", c.word, card)
		}
	}
	if _, err := lark.Value(im.Callback{Object: im.CallbackTeam, ID: "18", Option: "merge"}); err == nil {
		t.Fatal("a team button with an unknown option")
	}
}

// The colour of an AI team result card follows how clean the pass is: green
// only without any bit, orange for gaps or caution, red for a problem; the
// 安排补验 button only with gaps.
func TestTeamResultColour(t *testing.T) {
	for _, c := range []struct {
		count   int
		status  string
		buttons string
	}{
		{0, replyOK, "查看证据"},
		{scheduler.TeamGaps, replyWarn, "查看证据|安排补验"},
		{scheduler.TeamCaution, replyWarn, "查看证据"},
		{scheduler.TeamGaps | scheduler.TeamCaution, replyWarn, "查看证据|安排补验"},
		{scheduler.TeamProblem, replyError, "查看证据"},
		{scheduler.TeamGaps | scheduler.TeamProblem, replyError, "查看证据|安排补验"},
	} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamResult, Reason: "轻舟账本 · 报表导出验收", Text: "T-18", Number: 18, Count: c.count}
		card, ok := replyCard(r, func(s string) string { return s })
		var texts []string
		for _, b := range card.Buttons {
			texts = append(texts, b.Text)
		}
		if !ok || card.Status != c.status || strings.Join(texts, "|") != c.buttons {
			t.Errorf("count %d: status %q buttons %v, want %s %s", c.count, card.Status, texts, c.status, c.buttons)
		}
	}
}
