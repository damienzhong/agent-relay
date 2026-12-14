package card

import (
	"strings"
	"testing"
	"time"
)

// A running card before its first step says only what it continues: no
// empty step list, and no quote of a message the title shows whole; a
// message longer than the title is quoted. The model is left out until it
// is known.
func TestRunningCardBeforeTheFirstStep(t *testing.T) {
	p := pen{d: larkDialect, loc: time.UTC}
	v := &taskView{TaskID: 1, Number: 13, Executor: "kiro", State: "running", Stop: true, FollowUp: true,
		Title: "先2后1", Quote: "先2后1"}
	c := p.task(v)
	if c.Body != p.d.grey("接着 #13 做") {
		t.Fatalf("body:\n%s", c.Body)
	}
	if strings.Contains(c.Footer, "默认模型") {
		t.Fatalf("footer names a model before it is known: %q", c.Footer)
	}
	long := "你来分析下最新版的控制台，从用户角度分析下，你觉得怎么样？还有需要优化的地方吗"
	v = &taskView{TaskID: 1, Number: 13, Executor: "kiro", State: "running", Stop: true, Title: titleOf(long), Quote: long}
	if c = p.task(v); !strings.Contains(c.Body, "> "+long) {
		t.Fatalf("a long message is not quoted:\n%s", c.Body)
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
		f := p.footer(&taskView{Executor: "kiro", Model: model, State: "done"})
		if !strings.Contains(f, want) {
			t.Errorf("model %q: footer %q", model, f)
		}
	}
}
