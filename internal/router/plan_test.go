package router

import (
	"testing"

	"agentrelay/internal/im"
)

// 交给研发团队 / 就在这里做: the card's buttons, and a reply to the card in
// those words (DingTalk); other words to it are a message.
func TestPlanChoice(t *testing.T) {
	a := Parse(im.Event{Kind: im.EventCallback, Callback: &im.Callback{Object: im.CallbackPlan, ID: "7", Option: im.OptionHand}}, nil)
	if a.Kind != PlanChoice || a.Number != 7 || a.Word != im.OptionHand || a.Source != SourceButton {
		t.Fatalf("button %+v", a)
	}
	if a := Parse(im.Event{Kind: im.EventCallback, Callback: &im.Callback{Object: im.CallbackPlan, ID: "7", Option: "x"}}, nil); a.Kind != Ignore {
		t.Fatalf("unknown option %+v", a)
	}
	q := &Quote{Kind: QuoteTask, TaskID: 3, RoundID: 7}
	if a := Parse(im.Event{Kind: im.EventMessage, Text: "就在这里做。"}, q); a.Kind != PlanChoice || a.Word != im.OptionKeep || a.TaskID != 3 {
		t.Fatalf("reply %+v", a)
	}
	if a := Parse(im.Event{Kind: im.EventMessage, Text: "交给团队前先说说方案"}, q); a.Kind != Message {
		t.Fatalf("other words %+v", a)
	}
}
