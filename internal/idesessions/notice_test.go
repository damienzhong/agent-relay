package idesessions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/task"
)

// waitPushes waits for the pushes IDENotify started.
func (f *fixture) waitPushes() {
	f.t.Helper()
	done := make(chan struct{})
	go func() { f.svc.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		f.t.Fatal("pushes did not finish")
	}
}

func hookEvent(session, cwd string) []byte {
	return []byte(fmt.Sprintf(`{"hook_event_name":"Stop","session_id":%q,"cwd":%q}`, session, cwd))
}

// The guard test of design「数据模型」ide_notice: the same hook event
// delivered three times at once (a window with three roots) pushes one
// message; a changed reply pushes another; the same reply again none.
func TestPushOncePerSessionAndReply(t *testing.T) {
	f := newFixture(t, task.Kiro)
	dir := f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now(), say("user", "改按钮"), say("assistant", "按钮改好了"))
	ev := hookEvent(sessA, f.notes)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f.svc.IDENotify(f.ctx, ev, false); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	f.waitPushes()
	ns := f.rec.notices()
	if len(ns) != 1 {
		t.Fatalf("%d pushes", len(ns))
	}
	n := ns[0]
	if n.Title != "修登录页" || n.Conclusion != "按钮改好了" || n.Workspace != "notes" || n.Chat.ChatID != "chat-a" || n.SessionID != sessA {
		t.Fatalf("push %+v", n)
	}
	if got := f.str(`SELECT kind || ' ' || ide_session_id || ' ' || platform_id FROM card WHERE id=?`, n.CardID); got != "ide_notice "+sessA+" "+pf(n.CardID) {
		t.Fatalf("card %q", got)
	}
	if got := f.count(`SELECT COUNT(*) FROM ide_notice WHERE card_id=? AND sent_at IS NOT NULL AND workspace_id=1`, n.CardID); got != 1 {
		t.Fatalf("ide_notice rows linked to the card: %d", got)
	}

	fh, err := os.OpenFile(filepath.Join(dir, messagesFile), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(fh, say("user", "再调一下颜色"))
	fmt.Fprintln(fh, say("assistant", "颜色也调好了"))
	fh.Close()
	for i := 0; i < 2; i++ {
		if err := f.svc.IDENotify(f.ctx, ev, false); err != nil {
			t.Fatal(err)
		}
		f.waitPushes()
	}
	ns = f.rec.notices()
	if len(ns) != 2 || ns[1].Conclusion != "颜色也调好了" {
		t.Fatalf("pushes after the reply changed: %+v", ns)
	}
	if n := f.count(`SELECT COUNT(*) FROM ide_notice`); n != 2 {
		t.Fatalf("%d ide_notice rows", n)
	}
}

// Without the session ID the event's cwd finds the newest session of that
// folder (or of a folder above it), like the old bridge.
func TestPushFindsSessionByCwd(t *testing.T) {
	f := newFixture(t, task.Kiro)
	f.session("sess_00000000-0000-4000-8000-0000000000b1", "旧的", []string{f.notes}, f.clock.Now().Add(-time.Hour), say("assistant", "旧回复"))
	f.session("sess_00000000-0000-4000-8000-0000000000b2", "新的", []string{f.notes}, f.clock.Now(), say("assistant", "新回复"))
	if err := f.svc.Push(f.ctx, []byte(`{"hook_event_name":"Stop","cwd":"`+filepath.Join(f.notes, "src")+`"}`)); err != nil {
		t.Fatal(err)
	}
	ns := f.rec.notices()
	if len(ns) != 1 || ns[0].Title != "新的" || ns[0].Conclusion != "新回复" {
		t.Fatalf("pushes %+v", ns)
	}
	// A sess_ ID anywhere in raw, even truncated, input wins.
	if err := f.svc.Push(f.ctx, []byte(`{"x":"sess_00000000-0000-4000-8000-0000000000b1", "cwd": "`)); err != nil {
		t.Fatal(err)
	}
	if ns := f.rec.notices(); len(ns) != 2 || ns[1].Title != "旧的" {
		t.Fatalf("pushes %+v", ns)
	}
}

// Nothing is pushed while the push is off, without a notification chat,
// for a session outside the added workspaces, or for one without reply.
func TestPushSkips(t *testing.T) {
	f := newFixture(t, task.Kiro)
	f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now(), say("assistant", "好了"))
	f.session("sess_00000000-0000-4000-8000-0000000000c1", "别处", []string{f.other}, f.clock.Now(), say("assistant", "好了"))
	f.session("sess_00000000-0000-4000-8000-0000000000c2", "没回复", []string{f.notes}, f.clock.Now(), say("user", "在吗"))
	f.settings.Store(Settings{NotifyBinding: 1, IDEPush: false})
	f.svc.Push(f.ctx, hookEvent(sessA, f.notes))
	f.settings.Store(Settings{NotifyBinding: 0, IDEPush: true})
	f.svc.Push(f.ctx, hookEvent(sessA, f.notes))
	f.settings.Store(Settings{NotifyBinding: 1, IDEPush: true})
	f.svc.Push(f.ctx, hookEvent("sess_00000000-0000-4000-8000-0000000000c1", f.other))
	f.svc.Push(f.ctx, hookEvent("sess_00000000-0000-4000-8000-0000000000c2", f.notes))
	f.svc.Push(f.ctx, []byte(`not json, no session`))
	if ns := f.rec.notices(); len(ns) != 0 {
		t.Fatalf("pushes %+v", ns)
	}
	if n := f.count(`SELECT COUNT(*) FROM ide_notice`); n != 0 {
		t.Fatalf("%d ide_notice rows", n)
	}
}

// A long-press reply on the push is /use of that session with the reply
// as the first round (R9.3), without a takeover reply first.
func TestReplyToPushImportsTheSession(t *testing.T) {
	f := newFixture(t, task.Kiro)
	orig := f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now(), say("assistant", "按钮改好了"))
	before := snapshot(t, orig)
	if err := f.svc.Push(f.ctx, hookEvent(sessA, f.notes)); err != nil {
		t.Fatal(err)
	}
	n := f.rec.notices()[0]
	ev := f.event("把按钮再调大一点")
	ev.QuotedID = pf(n.CardID)
	f.handle(ev)
	r := f.lastRound() // the task card is the only message: no takeover reply (kiro-bridge)
	f.waitDone(r)
	reqs := f.kiro.requests()
	if len(reqs) != 1 || reqs[0].SessionID != sessA || reqs[0].Prompt != "把按钮再调大一点" || reqs[0].Workspace != f.notes {
		t.Fatalf("runs %+v", reqs)
	}
	f.handle(ev) // redelivered: nothing new
	if n := f.count(`SELECT COUNT(*) FROM task`) + f.count(`SELECT COUNT(*) FROM round`); n != 2 {
		t.Fatalf("tasks + rounds = %d", n)
	}
	if after := snapshot(t, orig); len(after) != len(before) || after[messagesFile] != before[messagesFile] {
		t.Fatal("the original session changed")
	}
	if strings.Contains(f.str(`SELECT COALESCE(GROUP_CONCAT(target), '') FROM audit_event`), "按钮") {
		t.Fatal("message text in the audit")
	}
}

// IDE 做完推到群 (kiro-bridge's lark-notify.target): to the group only, to
// both (the private chat's card is the one replies come from), or, with
// no group chosen, to the private chat.
func TestPushToGroup(t *testing.T) {
	for _, c := range []struct {
		to, group string
		want      []string // chat:group
	}{
		{PushGroup, "oc_group", []string{"oc_group:true"}},
		{PushBoth, "oc_group", []string{"chat-a:false", "oc_group:true"}},
		{PushGroup, "", []string{"chat-a:false"}},
		{"", "oc_group", []string{"chat-a:false"}},
	} {
		f := newFixture(t, task.Kiro)
		f.settings.Store(Settings{NotifyBinding: 1, IDEPush: true, PushTo: c.to, PushGroupChat: c.group})
		f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now(), say("user", "改按钮"), say("assistant", "按钮改好了"))
		if err := f.svc.IDENotify(f.ctx, hookEvent(sessA, f.notes), false); err != nil {
			t.Fatal(err)
		}
		f.waitPushes()
		var got []string
		for _, n := range f.rec.notices() {
			got = append(got, fmt.Sprintf("%s:%v", n.Chat.ChatID, n.Group))
			if n.Conclusion != "按钮改好了" || n.CardID == 0 {
				t.Fatalf("%s/%s: push %+v", c.to, c.group, n)
			}
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Fatalf("%s/%s: pushes %v, want %v", c.to, c.group, got, c.want)
		}
		want := "chat-a"
		if c.want[0] == "oc_group:true" {
			want = "oc_group"
		}
		if chat := f.str(`SELECT c.chat_id FROM ide_notice n JOIN card c ON c.id = n.card_id`); chat != want {
			t.Fatalf("%s/%s: the notice's card is in %q", c.to, c.group, chat)
		}
	}
}
