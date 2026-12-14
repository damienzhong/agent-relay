package router

import "testing"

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
