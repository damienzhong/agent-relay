package scheduler

import (
	"context"
	"testing"

	"agentrelay/internal/im"
)

// A button of an AI team result card goes to TeamTask once (a redelivered
// tap is not answered again); 安排补验's answer offers the next buttons.
func TestTeamTaskButton(t *testing.T) {
	f := newFixture(t, "lark", "kiro")
	var calls []string
	f.s.cfg.TeamTask = func(_ context.Context, id int64, option, request string, binding int64) (string, string, bool) {
		if binding == 0 {
			t.Errorf("tap without its binding")
		}
		calls = append(calls, option)
		if id != 18 || request == "" {
			t.Errorf("task %d request %q", id, request)
		}
		return "轻舟账本 · 报表导出验收", "只补验 Excel", option == im.OptionSupplement
	}
	ev := f.send(f.button(chatA, im.Callback{Object: im.CallbackTeam, ID: "18", Option: im.OptionSupplement}))
	if err := f.s.Handle(f.ctx, ev); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("calls %v", calls)
	}
	var got []Reply
	for _, r := range f.rec.replies() {
		if r.Kind == ReplyNotice {
			got = append(got, r)
		}
	}
	if len(got) != 1 || got[0].Word != NoticeTeamSupplement || got[0].Reason != "轻舟账本 · 报表导出验收" || got[0].Number != 18 || got[0].Text != "只补验 Excel" {
		t.Fatalf("replies %+v", got)
	}
	f.send(f.button(chatA, im.Callback{Object: im.CallbackTeam, ID: "18", Option: im.OptionLater}))
	if len(calls) != 2 || calls[1] != im.OptionLater {
		t.Fatalf("calls %v", calls)
	}
}
