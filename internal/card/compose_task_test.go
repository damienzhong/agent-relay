package card

import (
	"strings"
	"testing"
	"time"
)

// The stop button sits right under the card's body, so the body keeps every
// line it had before: its position on the card stays the same.
func TestRunningCardKeepsLinesAboveButton(t *testing.T) {
	p := pen{d: larkDialect, loc: time.UTC}
	v := &taskView{TaskID: 1, Number: 13, Executor: "kiro", State: "running", Stop: true, FollowUp: true,
		Title: "先2后1", Quote: "先2后1", Model: "claude-opus-5.5", Effort: "medium"}
	c := p.task(v)
	want := []string{"接着 #13 做", "**最近步骤**（共 0 步）", "（还没有工具调用）", "> 先2后1"}
	last := -1
	for _, w := range want {
		i := strings.Index(c.Body, w)
		if i <= last {
			t.Fatalf("body lacks %q after the lines before it:\n%s", w, c.Body)
		}
		last = i
	}
	if len(c.Buttons) != 1 || c.Buttons[0].Text != "中止" {
		t.Fatalf("buttons = %+v, want one 中止", c.Buttons)
	}
	if strings.Contains(c.Footer, "先2后1") {
		t.Fatalf("footer repeats the title: %q", c.Footer)
	}
}

// A queued card keeps its two lines above the button too.
func TestQueuedCardKeepsLinesAboveButton(t *testing.T) {
	p := pen{d: larkDialect, loc: time.UTC}
	v := &taskView{TaskID: 1, Number: 13, Executor: "kiro", State: "queued", FollowUp: true,
		Title: "先2后1", Quote: "先2后1", Model: "claude-opus-5.5", Effort: "medium"}
	c := p.task(v)
	for _, w := range []string{"接着 #13 做", "排在 #13 正在做的那一轮之后"} {
		if !strings.Contains(c.Body, w) {
			t.Fatalf("queued body lacks %q:\n%s", w, c.Body)
		}
	}
}

// The footer names the model: Kiro's Auto says it picks one per request
// and does not say which; a model id is shown as it is.
func TestFooterNamesTheModel(t *testing.T) {
	p := pen{d: larkDialect, loc: time.UTC}
	for model, want := range map[string]string{
		"auto":            "模型 Auto（Kiro 每次自动挑，不告诉具体是哪个）",
		"claude-opus-5.5": "claude-opus-5.5",
		"":                "默认模型",
	} {
		f := p.footer(&taskView{Executor: "kiro", Model: model})
		if !strings.Contains(f, want) {
			t.Errorf("model %q: footer %q", model, f)
		}
	}
}
