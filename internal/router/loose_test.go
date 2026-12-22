package router

import (
	"testing"

	"agentrelay/internal/im"
)

// kiro-bridge's words where a reply puts them: an approving first clause
// without a refusing word approves, a refusing start declines, and a
// decision word inside a sentence decides nothing.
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
		{"继续写测试", false, false, false},
		{"看看执行结果", false, false, false},
		{"是否需要加测试", false, false, false},
		{"发布前先跑一遍测试", false, false, false},
		{"可以帮我看看日志吗", false, false, false},
		{"确认一下这个文件是不是最新的", false, false, false},
		{"暂停", false, true, true},
		{"别的文件也改一下", false, false, false},
		{"可以，别忘了写测试", true, true, false},
		{"可以，不用跑测试", false, true, false},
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

// 允许 / 不允许 a work site write from this Mac: the card's buttons and
// the reply 「允许 7」; a lone 「允许」 is not one.
func TestWorkSiteWriteAnswers(t *testing.T) {
	msg := func(text string) Action { return Parse(im.Event{Kind: im.EventMessage, Text: text}, nil) }
	if a := msg("允许 7"); a.Kind != WorkSiteWrite || a.Number != 7 || !a.Approve || a.Source != SourceReply {
		t.Errorf("允许 7 %+v", a)
	}
	if a := msg("不允许#12"); a.Kind != WorkSiteWrite || a.Number != 12 || a.Approve {
		t.Errorf("不允许#12 %+v", a)
	}
	if a := msg("允许"); a.Kind == WorkSiteWrite {
		t.Errorf("a lone 允许 %+v", a)
	}
	cb := func(id, opt string) Action {
		return Parse(im.Event{Kind: im.EventCallback, Callback: &im.Callback{Object: im.CallbackWorkSite, ID: id, Option: opt}}, nil)
	}
	if a := cb("3", im.OptionApprove); a.Kind != WorkSiteWrite || a.Number != 3 || !a.Approve || a.Source != SourceButton {
		t.Errorf("button %+v", a)
	}
	if a := cb("3", im.OptionStop); a.Kind != Ignore {
		t.Errorf("a wrong option %+v", a)
	}
}

func TestTeamTaskButtons(t *testing.T) {
	cb := func(id, opt string) Action {
		return Parse(im.Event{Kind: im.EventCallback, Callback: &im.Callback{Object: im.CallbackTeam, ID: id, Option: opt}}, nil)
	}
	for _, opt := range []string{im.OptionEvidence, im.OptionSupplement, im.OptionSteps, im.OptionLater} {
		if a := cb("18", opt); a.Kind != TeamTask || a.Number != 18 || a.Word != opt || a.Source != SourceButton {
			t.Errorf("%s %+v", opt, a)
		}
	}
	for _, bad := range [][2]string{{"18", im.OptionApprove}, {"x", im.OptionEvidence}, {"0", im.OptionEvidence}} {
		if a := cb(bad[0], bad[1]); a.Kind != Ignore {
			t.Errorf("%v %+v", bad, a)
		}
	}
}
