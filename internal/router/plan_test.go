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

// 长按团队卡片回复固定词：本机照办（TeamWord）；别的话是改需求（change），也在本机处理；带文件的照常交给 AI。
func TestTeamWords(t *testing.T) {
	q := &Quote{Kind: QuoteTeam, TeamTask: 12}
	for text, want := range map[string]string{"暂停": "pause", "继续。": "resume", "取消": "cancel", "这个急，先做": "first", "进度？": "progress",
		"按新计划做": "replan", "做完再加。": "later", "先不加": "drop"} {
		if a := Parse(im.Event{Kind: im.EventMessage, Text: text}, q); a.Kind != TeamWord || a.Number != 12 || a.Word != want {
			t.Errorf("%q: %+v", text, a)
		}
	}
	if a := Parse(im.Event{Kind: im.EventMessage, Text: "再加个按住说话就开始录"}, q); a.Kind != TeamWord || a.Word != "change" || a.Number != 12 || a.Text != "再加个按住说话就开始录" {
		t.Fatalf("other words %+v", a)
	}
	if a := Parse(im.Event{Kind: im.EventMessage, Text: "看看这个", Attachments: []im.Attachment{{Name: "a.png"}}}, q); a.Kind != Message || a.TaskID != 0 {
		t.Fatalf("with a file %+v", a)
	}
	if a := Parse(im.Event{Kind: im.EventMessage, Text: "暂停"}, nil); a.Kind == TeamWord {
		t.Fatalf("no card %+v", a)
	}
	a := Parse(im.Event{Kind: im.EventCallback, Callback: &im.Callback{Object: im.CallbackTeam, ID: "12", Option: "w-first"}}, nil)
	if a.Kind != TeamTask || a.Number != 12 || a.Word != "w-first" {
		t.Fatalf("button %+v", a)
	}
}

// 长按长期团队的汇报回复（卡片记的是负的检查编号）：什么话都交给本机认
// （加关键结果、撤回），固定词也不当成协作任务的操作；带文件的照常交给 AI。
func TestCheckCardWords(t *testing.T) {
	q := &Quote{Kind: QuoteTeam, TeamTask: -7}
	for _, text := range []string{"支付失败率超过 1% 就告诉我", "撤回", "暂停"} {
		if a := Parse(im.Event{Kind: im.EventMessage, Text: text}, q); a.Kind != TeamWord || a.Number != -7 || a.Word != "check" || a.Text != text {
			t.Errorf("%q: %+v", text, a)
		}
	}
	if a := Parse(im.Event{Kind: im.EventMessage, Text: "看看", Attachments: []im.Attachment{{Name: "a.png"}}}, q); a.Kind != Message {
		t.Fatalf("with a file %+v", a)
	}
	for _, o := range []string{"chk-dev", "chk-skip"} {
		a := Parse(im.Event{Kind: im.EventCallback, Callback: &im.Callback{Object: im.CallbackTeam, ID: "7", Option: o}}, nil)
		if a.Kind != TeamTask || a.Number != 7 || a.Word != o {
			t.Errorf("button %s %+v", o, a)
		}
	}
}
