package dingtalk

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/im/dingtalk/dingtalktest"
)

// TestInboundMessageChecks: the owner's private message passes the gate
// with the binding's ID and the identity fields from the platform's fields;
// a group, another organization, another employee, an unpublished app (no
// senderStaffId), another robot (chatbotUserId or robotCode), another
// conversation and an unreadable body are dropped by reason; a redelivery
// has the same dedup key (platform, app, msgId).
func TestInboundMessageChecks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	admit := func(m dingtalktest.Message) (im.Event, bool) {
		t.Helper()
		ev, ok, err := f.ch.admit(ctx, ParseMessage(clientA, m.JSON()))
		if err != nil {
			t.Fatal(err)
		}
		return ev, ok
	}
	own := ownerMsg("msgOwner01", "  修一下登录页 ")
	ev, ok := admit(own)
	if !ok {
		t.Fatalf("the owner's message was dropped: %v", f.ch.Dropped())
	}
	want := im.Event{Kind: im.EventMessage, Channel: ID, AppID: AppID(clientA, botA), Tenant: corpA, SenderID: staffA, ChatID: convA,
		ChatType: im.ChatDirect, MessageID: "msgOwner01", Text: "修一下登录页", DedupKey: im.DedupKey(ID, clientA, "msgOwner01"), BindingID: 7}
	if fmt.Sprintf("%#v", ev) != fmt.Sprintf("%#v", want) {
		t.Fatalf("event\n%#v\nwant\n%#v", ev, want)
	}
	if ev.DedupKey != "im:dingtalk:"+clientA+":msgOwner01" {
		t.Fatalf("dedup key %q", ev.DedupKey)
	}
	again, ok := admit(own)
	if !ok || again.DedupKey != ev.DedupKey {
		t.Fatalf("redelivery: %v %q", ok, again.DedupKey)
	}
	cases := []struct {
		name   string
		mut    func(*dingtalktest.Message)
		reason string
	}{
		{"group", func(m *dingtalktest.Message) { m.ConversationType, m.Title = "2", "合成群" }, im.DropGroup},
		{"group with the owner's conversation", func(m *dingtalktest.Message) { m.ConversationType = "2" }, im.DropGroup},
		{"no conversation type", func(m *dingtalktest.Message) { m.ConversationType = "" }, im.DropGroup},
		{"another organization", func(m *dingtalktest.Message) { m.SenderCorpID = "dingcorpother" }, im.DropTenant},
		{"another employee", func(m *dingtalktest.Message) { m.SenderStaffID = "staff-someone-else" }, im.DropSender},
		{"not published (no senderStaffId)", func(m *dingtalktest.Message) { m.SenderStaffID = "" }, im.DropSender},
		{"another robot", func(m *dingtalktest.Message) { m.ChatbotUserID = "$:LWCP_v1:$otherBot" }, im.DropApp},
		{"another robot code", func(m *dingtalktest.Message) { m.RobotCode = "dingotherrobot" }, im.DropApp},
		{"another conversation", func(m *dingtalktest.Message) { m.ConversationID = "cidOther==" }, im.DropChat},
		{"nickname is the owner's but the staff is not", func(m *dingtalktest.Message) {
			m.SenderNick, m.SenderStaffID = "合成昵称", "staff-impostor"
		}, im.DropSender},
	}
	for i, c := range cases {
		m := ownerMsg(fmt.Sprintf("msgOther%02d", i), "hi")
		c.mut(&m)
		before := f.ch.Dropped()[c.reason]
		if _, ok := admit(m); ok {
			t.Errorf("%s: admitted", c.name)
			continue
		}
		if f.ch.Dropped()[c.reason] != before+1 {
			t.Errorf("%s: dropped as %v, want %s", c.name, f.ch.Dropped(), c.reason)
		}
	}
	if _, ok, _ := f.ch.admit(ctx, ParseMessage(clientA, []byte("{not json"))); ok {
		t.Fatal("an unreadable body was admitted")
	}
	// The message came on another app's connection: no line of that app.
	if _, ok, _ := f.ch.admit(ctx, ParseMessage("dingotherapp", own.JSON())); ok {
		t.Fatal("a message on another app's connection was admitted")
	}
}

// TestInboundContent: text, rich text (text parts as lines, pictures as
// images), pictures, files with their names, audio and video as files;
// createAt as a number or a string; no quoted message (P31).
func TestInboundContent(t *testing.T) {
	m := ownerMsg("msgC1", "")
	for _, c := range []struct {
		name  string
		typ   string
		body  any
		text  string
		files []im.Attachment
	}{
		{"rich text", "richText", dingtalktest.Rich("第一段", dingtalktest.Image("dlPic1"), "第二段"), "第一段\n第二段",
			[]im.Attachment{{Kind: im.AttachmentImage, ResourceKey: "dlPic1"}}},
		{"picture", "picture", dingtalktest.Picture("dlPic2"), "", []im.Attachment{{Kind: im.AttachmentImage, ResourceKey: "dlPic2"}}},
		{"file", "file", dingtalktest.FileContent("dlFile1", "合同.pdf"), "",
			[]im.Attachment{{Kind: im.AttachmentFile, Name: "合同.pdf", ResourceKey: "dlFile1"}}},
		{"audio", "audio", map[string]any{"downloadCode": "dlAudio", "duration": 4000, "recognition": "识别的文字"}, "",
			[]im.Attachment{{Kind: im.AttachmentFile, Name: "audio", ResourceKey: "dlAudio"}}},
		{"video", "video", map[string]any{"downloadCode": "dlVideo", "duration": 4000, "videoType": "mp4"}, "",
			[]im.Attachment{{Kind: im.AttachmentFile, Name: "video.mp4", ResourceKey: "dlVideo"}}},
		{"picture without a code", "picture", map[string]string{}, "", nil},
		{"unknown type", "sticker", map[string]string{"x": "y"}, "", nil},
	} {
		m.MsgType, m.Content = c.typ, c.body
		in := ParseMessage(clientA, m.JSON())
		if in.Event.Text != c.text || fmt.Sprint(in.Event.Attachments) != fmt.Sprint(c.files) || in.MsgType != c.typ {
			t.Errorf("%s: text %q files %v type %q", c.name, in.Event.Text, in.Event.Attachments, in.MsgType)
		}
		if in.Event.QuotedID != "" {
			t.Errorf("%s: quoted %q", c.name, in.Event.QuotedID)
		}
	}
	in := ParseMessage(clientA, ownerMsg("msgC2", "x").JSON())
	if !in.At.Equal(time.UnixMilli(1765098000000)) || in.RobotCode != clientA || in.ChatbotUserID != botA {
		t.Fatalf("inbound %+v", in)
	}
	str := strings.Replace(string(ownerMsg("msgC3", "x").JSON()), `"createAt":1765098000000`, `"createAt":"1765098000001"`, 1)
	if in := ParseMessage(clientA, []byte(str)); !in.At.Equal(time.UnixMilli(1765098000001)) {
		t.Fatalf("createAt as a string: %v", in.At)
	}
}

// TestReceiveOverStream: over the fake gateway and websocket, the endpoint
// request subscribes to the bot messages (and the SYSTEM ping and
// disconnect); the owner's message reaches the handler with the binding,
// and again on redelivery with the same key; the others are acknowledged
// and counted, never handed on; the platform's ping is answered with its
// opaque data.
func TestReceiveOverStream(t *testing.T) {
	f := newFixture(t)
	f.receive()
	subs := fmt.Sprint(f.srv.Subscriptions(clientA))
	for _, s := range []string{"{CALLBACK " + dingtalktest.TopicBotMessage + "}", "{SYSTEM ping}", "{SYSTEM disconnect}"} {
		if !strings.Contains(subs, s) {
			t.Errorf("subscriptions %s lack %s", subs, s)
		}
	}
	f.push(ownerMsg("msgR1", "第一条"))
	f.push(ownerMsg("msgR1", "第一条"))
	group := ownerMsg("msgR2", "群里的")
	group.ConversationType = "2"
	other := ownerMsg("msgR3", "别人的")
	other.SenderStaffID = "staff-someone-else"
	corp := ownerMsg("msgR4", "别的组织")
	corp.SenderCorpID = "dingcorpother"
	bot := ownerMsg("msgR5", "别的机器人")
	bot.ChatbotUserID = "$:LWCP_v1:$otherBot"
	for _, m := range []dingtalktest.Message{group, other, corp, bot} {
		f.push(m)
	}
	f.waitFor("two admitted events", func() bool { return len(f.got()) == 2 })
	time.Sleep(50 * time.Millisecond)
	evs := f.got()
	if len(evs) != 2 || evs[0].BindingID != 7 || evs[0].Text != "第一条" || evs[0].DedupKey != evs[1].DedupKey {
		t.Fatalf("events %+v", evs)
	}
	d := f.ch.Dropped()
	if d[im.DropGroup] != 1 || d[im.DropSender] != 1 || d[im.DropTenant] != 1 || d[im.DropApp] != 1 {
		t.Fatalf("dropped %v", d)
	}
	ack, err := f.srv.Ping(clientA, "opaque-7")
	if err != nil || ack.Code != 200 || ack.Data != `{"opaque":"opaque-7"}` || ack.Headers["messageId"] == "" {
		t.Fatalf("ping ack %+v %v", ack, err)
	}
}

// TestNoReceiver: an admitted message while Receive is not running is
// acknowledged as failed (robot messages are not delivered again) and
// logged without content.
func TestNoReceiver(t *testing.T) {
	f := newFixture(t)
	f.ch.Hold(clientA, secretA)
	f.waitFor("online", func() bool { return f.ch.Status(clientA).Online() && f.srv.Conns(clientA) == 1 })
	code, err := f.srv.Push(clientA, ownerMsg("msgN1", "没人收").JSON())
	if err != nil || code != 500 {
		t.Fatalf("ack %d %v", code, err)
	}
	if l := f.log.all(); !strings.Contains(l, "nothing receives") || strings.Contains(l, "没人收") {
		t.Fatalf("log %q", l)
	}
}
