package card

import (
	"strings"
	"testing"

	"agentrelay/internal/card/lark"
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
