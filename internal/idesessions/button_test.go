package idesessions

import (
	"fmt"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

const sessB = "sess_00000000-0000-4000-8000-00000000000b"

// tap is the owner tapping 接着做 on a /list card for session id.
func (f *fixture) tap(id string) im.Event {
	f.t.Helper()
	n := f.seq.Add(1)
	ev := im.Event{Kind: im.EventCallback, Channel: "lark", AppID: "app-a", SenderID: "owner-a", ChatID: "chat-a",
		DedupKey: im.DedupKey("lark", "app-a", fmt.Sprintf("cb-%d", n)), BindingID: 1,
		Callback: &im.Callback{Object: im.CallbackSession, ID: id}}
	f.handle(ev)
	return ev
}

// R9.1, R9.2 (task 27): /list gives each entry its session ID for the
// card's 接着做; tapping it takes that session over like /use <n>; a
// second tap, and a redelivered tap, make no second task; /use <n> on the
// same session still imports it again.
func TestListButtonTakesOverOnce(t *testing.T) {
	f := newFixture(t, task.Kiro)
	f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now().Add(-time.Hour), say("assistant", "好"))
	f.session(sessB, "写周报", []string{f.notes}, f.clock.Now(), say("assistant", "好"))
	f.send("/list")
	rs := f.rec.replies()
	l := rs[len(rs)-1].Sessions
	if l == nil || l.Executor != "Kiro" || len(l.Items) != 2 || l.Items[0].ID != sessB || l.Items[1].ID != sessA ||
		l.Items[1].N != 2 || l.Items[1].Workspace != "notes" || l.Items[1].When != "今天 14:00" {
		t.Fatalf("/list %+v", l)
	}
	ev := f.tap(sessA)
	if got := f.lastReply(); got != "已接手「修登录页」，#1。发消息接着做。" {
		t.Fatalf("tap reply %q", got)
	}
	n := len(f.rec.replies())
	f.handle(ev)
	if len(f.rec.replies()) != n {
		t.Fatalf("redelivered tap answered %q", f.lastReply())
	}
	f.tap(sessA)
	if got := f.lastReply(); got != "已经接手过「修登录页」了，就是 #1。发消息接着做。" {
		t.Fatalf("second tap reply %q", got)
	}
	if n := f.count(`SELECT COUNT(*) FROM task`); n != 1 {
		t.Fatalf("%d tasks after two taps", n)
	}
	f.send("/use 2")
	if n := f.count(`SELECT COUNT(*) FROM task`); n != 2 {
		t.Fatalf("/use 2 after the taps: %d tasks", n)
	}
}

// A tap on an entry of an older list that the latest /list no longer has
// takes nothing over; neither does a tap before any /list.
func TestListButtonOfAnOldList(t *testing.T) {
	f := newFixture(t, task.Kiro)
	f.tap(sessA)
	if got := f.lastReply(); got != textStaleList {
		t.Fatalf("tap before /list %q", got)
	}
	f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now(), say("assistant", "好"))
	f.send("/list")
	f.tap("sess_not-in-the-list")
	if got := f.lastReply(); got != textStaleList {
		t.Fatalf("tap on an old entry %q", got)
	}
	if n := f.count(`SELECT COUNT(*) FROM task`); n != 0 {
		t.Fatalf("%d tasks", n)
	}
}
