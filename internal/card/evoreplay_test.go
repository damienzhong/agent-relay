package card

import (
	"strings"
	"testing"

	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
)

// 下一代的卡片（㉟㊲）：没有退步问你升级；有退步不给「升级」，只有「交给研发修」和
// 「回电脑看」；没评成只告诉你。按钮都带着这一代的编号。
func TestEvoReplayCards(t *testing.T) {
	card := func(n int) (im.Card, bool) {
		return replyCard(scheduler.Reply{Kind: scheduler.ReplyNotice, Word: scheduler.NoticeEvoUpgrade, Reason: "下一代", Text: "x", ButtonText: "x", Number: 3, Count: n}, func(s string) string { return s })
	}
	if c, ok := card(0); !ok || len(c.Buttons) != 2 || c.Buttons[0].Callback.Option != "evo-up" || c.Buttons[1].Callback.Option != "evo-later" {
		t.Fatalf("passed %+v", c)
	}
	c, ok := card(1)
	if !ok || len(c.Buttons) != 2 || c.Buttons[0].Text != "交给研发修" || c.Buttons[0].Callback.Option != "evo-fix" || c.Buttons[0].Callback.ID != "3" || c.Buttons[1].Callback.Option != "evo-look" {
		t.Fatalf("regressed %+v", c)
	}
	if c, ok := card(2); !ok || len(c.Buttons) != 0 {
		t.Fatalf("failed %+v", c)
	}
	for _, o := range []string{"evo-fix", "evo-look"} {
		if !im.TeamOption(o) {
			t.Fatalf("option %s refused", o)
		}
	}
}

// 试用的卡片（㊳～㊵）：开始试用只能停；满一天问全部换或再试一天；停了能交给研发修。
func TestEvoPilotCards(t *testing.T) {
	card := func(n int) im.Card {
		c, ok := replyCard(scheduler.Reply{Kind: scheduler.ReplyNotice, Word: scheduler.NoticeEvoPilot, Reason: "试用", Text: "x", ButtonText: "x", Number: 4, Count: n}, func(s string) string { return s })
		if !ok {
			t.Fatalf("no card for %d", n)
		}
		return c
	}
	opts := func(c im.Card) string {
		var o []string
		for _, b := range c.Buttons {
			if b.Callback.ID != "4" || !im.TeamOption(b.Callback.Option) {
				t.Fatalf("button %+v", b)
			}
			o = append(o, b.Text+"="+b.Callback.Option)
		}
		return strings.Join(o, ",")
	}
	for n, want := range map[int]string{1: "停止试用=evo-pstop", 2: "全部换=evo-switch,再试一天=evo-again", 3: "交给研发修=evo-pfix,知道了=evo-look"} {
		if got := opts(card(n)); got != want {
			t.Fatalf("%d: %s", n, got)
		}
	}
}
