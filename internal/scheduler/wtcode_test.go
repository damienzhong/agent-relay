package scheduler

import (
	"context"
	"testing"

	"agentrelay/internal/task"
)

// While a work site login waits for the owner's one-time code, a message
// that is the code goes there (and once: a redelivery does nothing); any
// other message, or the code when nothing waits, is a task as always.
func TestOneTimeCodeReplyGoesToTheWorkSite(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	waiting := true
	var got []string
	f.s.cfg.WorkSiteCodeWanted = func(text string) bool { return waiting && text == "246810" }
	f.s.cfg.WorkSiteCode = func(_ context.Context, text string) string {
		got = append(got, text)
		return "收到，正在用这个验证码登录「StableDB」。"
	}
	ev := f.send(f.text(chatA, "246810"))
	if r := f.lastReply(); r.Kind != ReplyWorkSiteCode || r.Text != "收到，正在用这个验证码登录「StableDB」。" || len(got) != 1 || f.tasks() != 0 {
		t.Fatalf("reply %+v, codes %q, tasks %d", r, got, f.tasks())
	}
	f.send(ev) // redelivered
	if len(got) != 1 || f.tasks() != 0 {
		t.Fatalf("redelivery: codes %q, tasks %d", got, f.tasks())
	}
	waiting = false
	f.send(f.text(chatA, "246810"))
	f.started(task.Kiro)
	if f.tasks() != 1 || len(got) != 1 {
		t.Fatalf("nothing waits: tasks %d, codes %q", f.tasks(), got)
	}
}
