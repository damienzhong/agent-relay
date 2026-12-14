package router

import (
	"testing"

	"agentrelay/internal/im"
)

// kiro-bridge's words: an approving word without a refusing one approves,
// a refusing word declines, anything else is no decision.
func TestLooseDecision(t *testing.T) {
	for _, c := range []struct {
		text        string
		approve, ok bool
		pure        bool
	}{
		{"合并", true, true, true},
		{"好的", true, true, true},
		{"好", true, true, true},
		{"OK", true, true, true},
		{"可以。", true, true, true},
		{"确认，发布吧", true, true, false},
		{"可以，推完顺便开个 PR", true, true, false},
		{"继续写测试", true, true, false},
		{"不要推 main", false, true, false},
		{"先不", false, true, true},
		{"不同意", false, true, true},
		{"取消！", false, true, true},
		{"No", false, true, true},
		{"好的，但是别推 main", false, true, false},
		{"看下状态", false, false, false},
		{"好吧", false, false, false},
		{"", false, false, false},
	} {
		approve, ok := LooseDecision(c.text)
		if approve != c.approve || ok != c.ok {
			t.Errorf("LooseDecision(%q) = %v %v, want %v %v", c.text, approve, ok, c.approve, c.ok)
		}
		if ok && PureDecision(c.text) != c.pure {
			t.Errorf("PureDecision(%q) = %v", c.text, !c.pure)
		}
	}
}

// The answers to the 代理断了 notice: its buttons, 「临时用 <模型>」 and
// 「不临时换」; text with more after the model is a message.
func TestProxyModelAnswers(t *testing.T) {
	msg := func(text string) Action {
		return Parse(im.Event{Kind: im.EventMessage, Text: text}, nil)
	}
	if a := msg("临时用 grok-4.7"); a.Kind != ProxyModel || a.Text != "grok-4.7" {
		t.Errorf("临时用 %+v", a)
	}
	if a := msg("不临时换。"); a.Kind != ProxyModel || a.Text != "" {
		t.Errorf("不临时换 %+v", a)
	}
	if a := msg("临时用 grok 写个脚本"); a.Kind != Message {
		t.Errorf("a task %+v", a)
	}
	cb := func(id string) Action {
		return Parse(im.Event{Kind: im.EventCallback, Callback: &im.Callback{Object: im.CallbackProxyModel, ID: id}}, nil)
	}
	if a := cb("kimi-k3"); a.Kind != ProxyModel || a.Text != "kimi-k3" || a.Source != SourceButton {
		t.Errorf("button %+v", a)
	}
	if a := cb("-"); a.Kind != ProxyModel || a.Text != "" {
		t.Errorf("不换 %+v", a)
	}
}
