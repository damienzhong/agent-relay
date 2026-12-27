package lark

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/im/lark/larktest"
)

// Over the SDK's long connection (a fake platform speaking its frames):
// the owner's message reaches the handler with the binding set; a group,
// another account, another app, an external sender, the bot's echo are
// acknowledged and dropped, counted by reason; a redelivery reaches the
// handler with the same dedup key (the scheduler keeps the first).
func TestReceiveOverLongConnection(t *testing.T) {
	f := newFixture(t)
	f.receive()
	m := ownerMsg("修一下登录页")
	m.MessageID = "om_owner_1"
	f.push(larktest.MessageEvent(m))
	f.push(larktest.MessageEvent(m)) // redelivery
	for _, edit := range []func(m *larktest.Msg){
		func(m *larktest.Msg) { m.ChatType, m.ChatID = "group", "oc_group_synthetic" },
		func(m *larktest.Msg) { m.OpenID = "ou_someone_else_synthetic" },
		func(m *larktest.Msg) { m.AppID = appB },
		func(m *larktest.Msg) { m.SenderTenant = "tenant_outside_synthetic" },
		func(m *larktest.Msg) { m.SenderType = "app" },
	} {
		x := ownerMsg("rm -rf 别做")
		edit(&x)
		f.push(larktest.MessageEvent(x))
	}
	f.push(larktest.MenuEvent(larktest.Menu{AppID: appA, Tenant: tenantA, OpenID: owner, Key: "status"}))
	f.waitFor("three events", func() bool { return len(f.got()) >= 3 })
	time.Sleep(50 * time.Millisecond)
	evs := f.got()
	if len(evs) != 3 {
		t.Fatalf("%d events reached the handler: %+v", len(evs), evs)
	}
	var menus, msgs int
	for _, ev := range evs {
		if ev.BindingID != 7 {
			t.Fatalf("event without the binding: %+v", ev)
		}
		switch ev.Kind {
		case im.EventMessage:
			msgs++
			if ev.Text != "修一下登录页" || ev.DedupKey != im.DedupKey(ID, appA, "om_owner_1") || ev.ChatType != im.ChatDirect {
				t.Fatalf("message %+v", ev)
			}
		case im.EventMenu:
			menus++
		}
	}
	if msgs != 2 || menus != 1 {
		t.Fatalf("messages %d, menus %d", msgs, menus)
	}
	d := f.ch.Dropped()
	want := map[string]int{im.DropGroup: 1, im.DropSender: 2, im.DropApp: 1, im.DropTenant: 1}
	for k, v := range want {
		if d[k] != v {
			t.Fatalf("dropped %v, want %v", d, want)
		}
	}
}

// A button callback is answered with the card as it is once the handler
// took the click (Latest), within the platform's 3 seconds; someone else's
// click never reaches the handler and is answered with the card unchanged
// and a toast; a repeated or stale click reaches the handler again (the
// scheduler keeps the first decision) and is answered with the current
// card.
func TestCallbackAnswersWithTheUpdatedCard(t *testing.T) {
	f := newFixture(t)
	f.latest["om_card_1"] = im.Card{Title: "等你确认：推送分支", Status: "ask"}
	f.onEvent = func(ev im.Event) {
		if ev.Kind != im.EventCallback {
			return
		}
		time.Sleep(200 * time.Millisecond) // the scheduler's decision
		f.mu.Lock()
		f.latest["om_card_1"] = im.Card{Title: "已同意 · 09:00", Status: "decided"}
		f.mu.Unlock()
	}
	f.receive()
	click := larktest.Click{AppID: appA, Tenant: tenantA, OpenID: owner, ChatID: chatA, MessageID: "om_card_1",
		Value: map[string]any{"approval_id": "12", "decision": "approve"}}
	start := time.Now()
	a := decodeAnswer(t, f.push(larktest.CallbackEvent(click)))
	if took := time.Since(start); took > 2900*time.Millisecond {
		t.Fatalf("answered after %v", took)
	}
	if a.Card == nil || a.Card.Type != "raw" || a.Card.Data.Header.Title.Content != "已同意 · 09:00" || a.Card.Data.Schema != "2.0" ||
		!a.Card.Data.Config.UpdateMulti || a.Toast != nil {
		t.Fatalf("answer %+v", a)
	}
	evs := f.got()
	if len(evs) != 1 || evs[0].Kind != im.EventCallback || evs[0].BindingID != 7 ||
		*evs[0].Callback != (im.Callback{Object: im.CallbackApproval, ID: "12", Option: im.OptionApprove}) {
		t.Fatalf("events %+v", evs)
	}
	// Someone else: dropped, the card as it is, a toast.
	other := click
	other.OpenID = "ou_someone_else_synthetic"
	a = decodeAnswer(t, f.push(larktest.CallbackEvent(other)))
	if a.Toast == nil || a.Toast.Content != notOwner || a.Card == nil || a.Card.Data.Header.Title.Content != "已同意 · 09:00" {
		t.Fatalf("someone else's answer %+v", a)
	}
	// The owner taps again (repeated), and an old card's button (stale).
	a = decodeAnswer(t, f.push(larktest.CallbackEvent(click)))
	stale := click
	stale.Value = map[string]any{"task_id": "3", "action": "stop"}
	stale.MessageID = "om_unknown_card"
	b := decodeAnswer(t, f.push(larktest.CallbackEvent(stale)))
	if a.Card == nil || a.Card.Data.Header.Title.Content != "已同意 · 09:00" || b.Card != nil || b.Toast != nil {
		t.Fatalf("repeated %+v, stale %+v", a, b)
	}
	if n := len(f.got()); n != 3 {
		t.Fatalf("%d callbacks reached the handler, want 3 (owner's three, not the other's)", n)
	}
}

// A handler that is slow (a put-back writing files) does not hold the
// answer past the platform's 3 seconds: the card as it was goes back, the
// next PATCH shows the result.
func TestSlowHandlerDoesNotDelayTheAnswer(t *testing.T) {
	old := callbackWait
	callbackWait = 300 * time.Millisecond
	t.Cleanup(func() { callbackWait = old })
	f := newFixture(t)
	f.latest["om_card_2"] = im.Card{Title: "做完了", Status: "done"}
	release := make(chan struct{})
	f.onEvent = func(im.Event) { <-release }
	t.Cleanup(func() { close(release) })
	f.receive()
	start := time.Now()
	a := decodeAnswer(t, f.push(larktest.CallbackEvent(larktest.Click{AppID: appA, Tenant: tenantA, OpenID: owner, ChatID: chatA,
		MessageID: "om_card_2", Value: map[string]any{"task_id": "3", "round_id": "1", "action": "put_back"}})))
	if took := time.Since(start); took > 2*time.Second || a.Card == nil || a.Card.Data.Header.Title.Content != "做完了" {
		t.Fatalf("answer after %v: %+v", took, a)
	}
}

// A hook (the setup provider) takes events before the gate: a taken
// message never reaches the handler; others go on.
func TestHooksTakeEventsFirst(t *testing.T) {
	f := newFixture(t)
	var seen []string
	remove := f.ch.AddHook(func(_ context.Context, in Inbound) bool {
		seen = append(seen, in.Event.Text)
		return strings.HasPrefix(in.Event.Text, "验证")
	})
	f.receive()
	f.push(larktest.MessageEvent(ownerMsg("验证 4M8D-R2")))
	f.push(larktest.MessageEvent(ownerMsg("你好")))
	f.waitFor("the second message", func() bool { return len(f.got()) == 1 })
	if f.got()[0].Text != "你好" || len(seen) != 2 {
		t.Fatalf("events %+v, hook saw %q", f.got(), seen)
	}
	remove()
	f.push(larktest.MessageEvent(ownerMsg("验证 4M8D-R2")))
	f.waitFor("the code message after the hook left", func() bool { return len(f.got()) == 2 })
}

// An admitted event while nothing receives is answered with an error, so
// the platform delivers it again; a dropped one is acknowledged.
func TestNoReceiverAsksForRedelivery(t *testing.T) {
	f := newFixture(t)
	f.ch.Hold(appA, secretA)
	if err := f.srv.WaitOnline(appA); err != nil {
		t.Fatal(err)
	}
	code, _, err := f.srv.Push(appA, larktest.MessageEvent(ownerMsg("在吗")))
	if err != nil || code == 200 {
		t.Fatalf("admitted event without a receiver: code %d, %v", code, err)
	}
	x := ownerMsg("在吗")
	x.OpenID = "ou_someone_else_synthetic"
	if code, _, err := f.srv.Push(appA, larktest.MessageEvent(x)); err != nil || code != 200 {
		t.Fatalf("dropped event: code %d, %v", code, err)
	}
}

// Bad credentials stop the connection with a code the setup page shows;
// a dropped connection comes back by itself and calls Reconnected.
func TestConnectionStates(t *testing.T) {
	f := newFixture(t)
	f.ch.Hold(appA, "wrong-secret-synthetic")
	f.waitFor("the refusal", func() bool {
		st := f.ch.Status(appA)
		return st.State == StateFailed && st.Code == ConnBadCredentials
	})
	if err := f.ch.CheckCredentials(context.Background(), appA, "wrong-secret-synthetic"); err != ErrBadCredentials {
		t.Fatalf("CheckCredentials: %v", err)
	}
	if err := f.ch.CheckCredentials(context.Background(), appA, secretA); err != nil {
		t.Fatalf("CheckCredentials with the right secret: %v", err)
	}
	f.ch.Hold(appA, secretA)
	f.waitFor("online", func() bool { return f.ch.Status(appA).Online() })
	f.srv.Drop(appA)
	f.waitFor("the reconnect", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.reconnects > 0
	})
	f.waitFor("online again", func() bool { return f.ch.Status(appA).Online() })
	if f.srv.Connects(appA) < 2 {
		t.Fatalf("status %+v after %d connects", f.ch.Status(appA), f.srv.Connects(appA))
	}
}

// Events an app may be subscribed to but AgentRelay does not use (read
// receipts, recalls, reactions) are acknowledged, so Lark does not
// deliver them again; an event type nobody handles is not.
func TestUnusedEventsAreAcknowledged(t *testing.T) {
	f := newFixture(t)
	f.ch.Hold(appA, secretA)
	if err := f.srv.WaitOnline(appA); err != nil {
		t.Fatal(err)
	}
	event := func(typ string) []byte {
		b, _ := json.Marshal(map[string]any{"schema": "2.0",
			"header": map[string]any{"event_id": "ev-" + typ, "event_type": typ, "create_time": "0", "token": "", "app_id": appA, "tenant_key": tenantA},
			"event":  map[string]any{}})
		return b
	}
	for _, typ := range []string{"im.message.message_read_v1", "im.message.recalled_v1", "im.message.reaction.created_v1", "im.message.reaction.deleted_v1"} {
		if code, _, err := f.srv.Push(appA, event(typ)); err != nil || code != 200 {
			t.Errorf("%s: code %d, %v", typ, code, err)
		}
	}
	if code, _, err := f.srv.Push(appA, event("im.chat.updated_v1")); err != nil || code == 200 {
		t.Errorf("an event without a handler: code %d, %v", code, err)
	}
}

// The other computer taps a button for the owner by replying to the card
// with 「点了「<按钮>」」 (两台电脑平级): it becomes that button's callback,
// checked as a tap. A text naming no button, a disabled or an ambiguous
// one, or no quoted card stays a message; someone else's is dropped.
func TestTapByTextReply(t *testing.T) {
	f := newFixture(t)
	team := func(o string) im.Callback { return im.Callback{Object: im.CallbackTeam, ID: "13", Option: o} }
	f.latest["om_card_9"] = im.Card{Title: "等你选做法", Buttons: []im.Button{
		{Text: "按 A 做", Primary: true, Callback: team("bn-0")}, {Text: "按 B 做", Callback: team("bn-1")},
		{Text: "先不汇总", Disabled: true, Callback: team("bn-2")}, {Text: "两个", Callback: team("bn-3")}},
		Rows: []im.CardRow{{Text: "x", Button: &im.Button{Text: "两个", Callback: team("br-ok")}}}}
	f.receive()
	reply := func(id, parent, text string) larktest.Msg {
		m := ownerMsg(text)
		m.MessageID, m.ParentID = id, parent
		return m
	}
	f.push(larktest.MessageEvent(reply("om_t1", "om_card_9", "点了「按 B 做」")))
	f.push(larktest.MessageEvent(reply("om_t2", "om_card_9", "点了「按 C 做」")))
	f.push(larktest.MessageEvent(reply("om_t3", "om_card_9", "点了「先不汇总」")))
	f.push(larktest.MessageEvent(reply("om_t4", "om_card_9", "点了「两个」")))
	f.push(larktest.MessageEvent(reply("om_t5", "", "点了「按 B 做」")))
	f.push(larktest.MessageEvent(reply("om_t6", "om_unknown", "点了「按 B 做」")))
	x := reply("om_t7", "om_card_9", "点了「按 A 做」")
	x.OpenID = "ou_someone_else_synthetic"
	f.push(larktest.MessageEvent(x))
	f.waitFor("six events", func() bool { return len(f.got()) >= 6 })
	time.Sleep(50 * time.Millisecond)
	evs := f.got()
	if len(evs) != 6 {
		t.Fatalf("%d events: %+v", len(evs), evs)
	}
	for _, ev := range evs {
		tap := ev.DedupKey == im.DedupKey(ID, appA, "om_t1")
		switch {
		case tap && (ev.Kind != im.EventCallback || ev.Callback == nil || *ev.Callback != team("bn-1") || ev.Text != "" || ev.BindingID != 7):
			t.Errorf("tap: %+v", ev)
		case !tap && (ev.Kind != im.EventMessage || !strings.HasPrefix(ev.Text, "点了「")):
			t.Errorf("not a tap: %+v", ev)
		}
	}
	if d := f.ch.Dropped(); d[im.DropSender] != 1 {
		t.Errorf("dropped %v", d)
	}
}
