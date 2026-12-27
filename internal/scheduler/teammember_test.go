package scheduler

import (
	"context"
	"testing"

	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

// 手机进成员会话（⑲㉒）：「进会话看」按钮和「看看 App 在干嘛」都交给 TeamMember，回复
// 是那位成员的会话卡片；认不出是谁时回一张列成员的卡片。不调用 AI。
func TestTeamMemberReplies(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	var calls []string
	f.s.cfg.TeamMember = func(_ context.Context, id int64, option, _ string, said string) (string, string, int64, []string) {
		calls = append(calls, option+"|"+said)
		if option == "look" && said == "" {
			return "团队成员", "选一位", 0, []string{"5:App"}
		}
		return "App 的会话", "**研发**", 5, nil
	}
	f.send(f.button(chatA, im.Callback{Object: im.CallbackTeam, ID: "12", Option: "w-watch"}))
	if r := f.lastReply(); r.Word != NoticeTeamMember || r.Number != 5 || r.Reason != "App 的会话" {
		t.Fatalf("watch %+v", r)
	}
	f.send(f.text(chatA, "看看 App 在干嘛"))
	if r := f.lastReply(); r.Word != NoticeTeamMember || r.Number != 5 {
		t.Fatalf("look %+v", r)
	}
	f.send(f.text(chatA, "看看成员"))
	if r := f.lastReply(); r.Word != NoticeTeamMembers || len(r.Choices) != 1 {
		t.Fatalf("list %+v", r)
	}
	if len(calls) != 3 || calls[0] != "w-watch|" || calls[1] != "look|App" || calls[2] != "look|" {
		t.Fatalf("calls %v", calls)
	}
}

// 跟管家说一句（手机 ⑦⑨）：Butler 认出是给团队的话就回管家的话；认不出照常是一条消息。
func TestButlerSay(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	var said []string
	f.s.cfg.Butler = func(_ context.Context, text, _ string) (string, string, bool) {
		said = append(said, text)
		if text == "骑牛记：现在怎么样" {
			return "管家 · 骑牛记账本", "在做 1 件", true
		}
		return "", "", false
	}
	f.send(f.text(chatA, "骑牛记：现在怎么样"))
	if r := f.lastReply(); r.Word != NoticeTeamButler || r.Count != ButlerSaid || r.Reason != "管家 · 骑牛记账本" || r.Text != "在做 1 件" {
		t.Fatalf("%+v", r)
	}
	if len(said) != 1 {
		t.Fatalf("said %v", said)
	}
}

// 改需求：TeamWord 说这是一条等你定的变化时，回复画成带三个按钮的卡片。
func TestTeamChangeReply(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.s.cfg.TeamCard = func(context.Context, string) int64 { return 7 }
	f.s.cfg.TeamWord = func(_ context.Context, id int64, word, _ string, said string) (string, string, bool) {
		return "AI 团队 · T-7", "需求变了，计划要重排。", word == "change"
	}
	ev := f.text(chatA, "再加个按住说话")
	ev.QuotedID = "om_card"
	f.send(ev)
	if r := f.lastReply(); r.Word != NoticeTeamChange || r.Number != 7 {
		t.Fatalf("%+v", r)
	}
}
