package lark

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkapplication "github.com/larksuite/oapi-sdk-go/v3/service/application/v6"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"agentrelay/internal/im"
	"agentrelay/internal/im/lark/larktest"
)

// Synthetic identities.
const (
	appA    = "cli_synthetic_app_a"
	appB    = "cli_synthetic_app_b"
	secretA = "synthetic-secret-a-0001"
	tenantA = "tenant_synthetic_a"
	owner   = "ou_owner_synthetic_000001"
	chatA   = "oc_owner_chat_synthetic"
)

func decodeMessage(t *testing.T, m larktest.Msg) *larkim.P2MessageReceiveV1 {
	t.Helper()
	var e larkim.P2MessageReceiveV1
	if err := json.Unmarshal(larktest.MessageEvent(m), &e); err != nil {
		t.Fatal(err)
	}
	return &e
}

func decodeClick(t *testing.T, c larktest.Click) *callback.CardActionTriggerEvent {
	t.Helper()
	var e callback.CardActionTriggerEvent
	if err := json.Unmarshal(larktest.CallbackEvent(c), &e); err != nil {
		t.Fatal(err)
	}
	return &e
}

func ownerBinding() im.Binding {
	return im.Binding{ID: 7, Channel: ID, AppID: appA, Tenant: tenantA, OwnerID: owner, ChatID: chatA}
}

func ownerMsg(text string) larktest.Msg {
	return larktest.Msg{AppID: appA, Tenant: tenantA, OpenID: owner, ChatID: chatA, Text: text}
}

// Guard test (R6.3): only the bound owner's private chat with the bound
// app passes; a group, another account, another app, an external tenant
// and the bot's own echo are dropped with their reason, from the fields of
// the event itself.
func TestInboundMessageChecks(t *testing.T) {
	b := ownerBinding()
	cases := []struct {
		name string
		edit func(m *larktest.Msg)
		want string
	}{
		{"owner p2p", func(*larktest.Msg) {}, ""},
		{"group chat", func(m *larktest.Msg) { m.ChatType, m.ChatID = "group", "oc_group_synthetic" }, im.DropGroup},
		{"group with the owner's chat id", func(m *larktest.Msg) { m.ChatType = "group" }, im.DropGroup},
		{"another account", func(m *larktest.Msg) { m.OpenID = "ou_someone_else_synthetic" }, im.DropSender},
		{"another app", func(m *larktest.Msg) { m.AppID = appB }, im.DropApp},
		{"external tenant", func(m *larktest.Msg) { m.SenderTenant = "tenant_outside_synthetic" }, im.DropTenant},
		{"another tenant's app", func(m *larktest.Msg) { m.Tenant, m.SenderTenant = "tenant_other", "tenant_other" }, im.DropTenant},
		{"bot echo", func(m *larktest.Msg) { m.SenderType = "app" }, im.DropSender},
		{"another chat", func(m *larktest.Msg) { m.ChatID = "oc_other_p2p_synthetic" }, im.DropChat},
	}
	for _, c := range cases {
		m := ownerMsg("把周报整理一下")
		c.edit(&m)
		in := ParseMessage(decodeMessage(t, m))
		if got := im.Check(b, in.Event); got != c.want {
			t.Errorf("%s: Check = %q, want %q (event %+v)", c.name, got, c.want, in.Event)
		}
	}
	// A redelivered message has the same dedup key: platform, app and
	// message ID (the event ID differs).
	m := ownerMsg("改一下登录页")
	m.MessageID, m.EventID = "om_same_message", "ev-1"
	first := ParseMessage(decodeMessage(t, m))
	m.EventID = "ev-2"
	again := ParseMessage(decodeMessage(t, m))
	if first.Event.DedupKey == "" || first.Event.DedupKey != again.Event.DedupKey ||
		first.Event.DedupKey != im.DedupKey(ID, appA, "om_same_message") {
		t.Fatalf("dedup keys %q, %q", first.Event.DedupKey, again.Event.DedupKey)
	}
	// No message ID: no key, dropped.
	if got := im.Check(b, ParseMessage(&larkim.P2MessageReceiveV1{}).Event); got == "" {
		t.Fatal("an empty event passed")
	}
}

// The content of text, rich text, image, file, audio and video messages;
// parent_id is the quoted message of a long-press reply.
func TestInboundContent(t *testing.T) {
	post := `{"title":"周报","content":[[{"tag":"text","text":"看一下 "},{"tag":"a","text":"这个","href":"https://example.invalid/a"},{"tag":"at","user_id":"@_user_1","user_name":"AgentRelay"}],` +
		`[{"tag":"img","image_key":"img_post_1"}],[{"tag":"code_block","language":"GO","text":"func main() {}"}],[{"tag":"media","file_key":"file_media_1","image_key":"img_cover"}]]}`
	cases := []struct {
		kind, content string
		text          string
		files         []im.Attachment
	}{
		{"text", `{"text":"修一下 #12"}`, "修一下 #12", nil},
		{"text", `{"text":"@_user_1 停止"}`, "停止", nil},
		{"text", `{"text":"看看 @_user_2 写的"}`, "看看 @_user_2 写的", nil},
		{"image", `{"image_key":"img_v2_synthetic"}`, "", []im.Attachment{{Kind: im.AttachmentImage, ResourceKey: "img_v2_synthetic"}}},
		{"file", `{"file_key":"file_v2_synthetic","file_name":"合同.pdf"}`, "", []im.Attachment{{Kind: im.AttachmentFile, Name: "合同.pdf", ResourceKey: "file_v2_synthetic"}}},
		{"audio", `{"file_key":"file_audio","duration":2000}`, "", []im.Attachment{{Kind: im.AttachmentFile, Name: "audio.opus", ResourceKey: "file_audio"}}},
		{"media", `{"file_key":"file_video","image_key":"img_cover","file_name":"演示.mp4"}`, "", []im.Attachment{{Kind: im.AttachmentFile, Name: "演示.mp4", ResourceKey: "file_video"}}},
		{"post", post, "周报\n看一下 这个 (https://example.invalid/a)@AgentRelay\n```go\nfunc main() {}\n```",
			[]im.Attachment{{Kind: im.AttachmentImage, ResourceKey: "img_post_1"}, {Kind: im.AttachmentFile, ResourceKey: "file_media_1"}}},
		{"sticker", `{"file_key":"sticker"}`, "", nil},
	}
	for _, c := range cases {
		m := ownerMsg("")
		m.MsgType, m.Content, m.ParentID = c.kind, c.content, "om_quoted_card"
		ev := ParseMessage(decodeMessage(t, m)).Event
		if ev.Text != c.text || !reflect.DeepEqual(ev.Attachments, c.files) {
			t.Errorf("%s: text %q, files %+v", c.kind, ev.Text, ev.Attachments)
		}
		if ev.QuotedID != "om_quoted_card" {
			t.Errorf("%s: quoted %q", c.kind, ev.QuotedID)
		}
	}
}

// Button callbacks: the value shapes of internal/card/lark become
// im.Callback; any other value leaves no callback (dropped as malformed);
// the callback has no chat type, so the bound private chat passes and
// another chat does not; another operator, an external operator and
// another app are dropped.
func TestInboundCallbackChecks(t *testing.T) {
	b := ownerBinding()
	click := func(edit func(c *larktest.Click)) Inbound {
		c := larktest.Click{AppID: appA, Tenant: tenantA, OpenID: owner, ChatID: chatA, MessageID: "om_card_1",
			Value: map[string]any{"approval_id": "12", "decision": "approve"}}
		edit(&c)
		return ParseCallback(decodeClick(t, c))
	}
	in := click(func(*larktest.Click) {})
	if got := im.Check(b, in.Event); got != "" || in.CardMessage != "om_card_1" ||
		*in.Event.Callback != (im.Callback{Object: im.CallbackApproval, ID: "12", Option: im.OptionApprove}) {
		t.Fatalf("owner click: %q %+v", got, in)
	}
	cases := []struct {
		name string
		edit func(c *larktest.Click)
		want string
	}{
		{"someone else", func(c *larktest.Click) { c.OpenID = "ou_someone_else_synthetic" }, im.DropSender},
		{"external operator", func(c *larktest.Click) { c.OperatorTenant = "tenant_outside" }, im.DropTenant},
		{"another app", func(c *larktest.Click) { c.AppID = appB }, im.DropApp},
		{"another chat", func(c *larktest.Click) { c.ChatID = "oc_group_synthetic" }, im.DropChat},
		{"unknown value", func(c *larktest.Click) {
			c.Value = map[string]any{"approval_id": "12", "decision": "approve", "x": "1"}
		}, im.DropMalformed},
		{"no value", func(c *larktest.Click) { c.Value = nil }, im.DropMalformed},
	}
	for _, c := range cases {
		if got := im.Check(b, click(c.edit).Event); got != c.want {
			t.Errorf("%s: Check = %q, want %q", c.name, got, c.want)
		}
	}
	values := map[string]im.Callback{
		`{"task_id":"3","action":"stop"}`: {Object: im.CallbackTask, ID: "3", Option: im.OptionStop},
		`{"verify_id":"a1b2c3"}`:          {Object: im.CallbackVerify, ID: "a1b2c3"},
	}
	for raw, want := range values {
		var v map[string]any
		_ = json.Unmarshal([]byte(raw), &v)
		in := click(func(c *larktest.Click) { c.Value = v })
		if in.Event.Callback == nil || *in.Event.Callback != want {
			t.Errorf("%s: %+v", raw, in.Event.Callback)
		}
	}
}

// A button sent as text by the other computer (两台电脑平级) is that
// button's callback, under the same checks as a tap: the owner, in the
// bound private chat. Anything else stays a message.
func TestInboundButtonText(t *testing.T) {
	b := ownerBinding()
	m := ownerMsg("点了「按 A 做」 [ar: action=bn-0 team_task=13]")
	m.MessageID = "om_text_btn_1"
	in := ParseMessage(decodeMessage(t, m))
	ev := in.Event
	if got := im.Check(b, ev); got != "" || ev.Kind != im.EventCallback || ev.Callback == nil ||
		*ev.Callback != (im.Callback{Object: im.CallbackTeam, ID: "13", Option: "bn-0"}) ||
		ev.Text != "" || ev.MessageID != "" || ev.DedupKey != im.DedupKey(ID, appA, "om_text_btn_1") {
		t.Fatalf("button text: %q %+v", got, ev)
	}
	other := m
	other.OpenID = "ou_someone_else_synthetic"
	if got := im.Check(b, ParseMessage(decodeMessage(t, other)).Event); got != im.DropSender {
		t.Errorf("someone else: %q", got)
	}
	group := m
	group.ChatType, group.ChatID = "group", "oc_group_synthetic"
	if got := im.Check(b, ParseMessage(decodeMessage(t, group)).Event); got != im.DropGroup {
		t.Errorf("group: %q", got)
	}
	for _, text := range []string{"按 A 做", "点了「按 A 做」 [ar: action=nope team_task=13]"} {
		if ev := ParseMessage(decodeMessage(t, ownerMsg(text))).Event; ev.Kind != im.EventMessage || ev.Text != text {
			t.Errorf("%q: %+v", text, ev)
		}
	}
}

// Menu events carry the event_key and the operator; they have no chat.
func TestInboundMenu(t *testing.T) {
	var e larkapplication.P2BotMenuV6
	if err := json.Unmarshal(larktest.MenuEvent(larktest.Menu{AppID: appA, Tenant: tenantA, OpenID: owner, Key: "status", EventID: "menu-1"}), &e); err != nil {
		t.Fatal(err)
	}
	in := ParseMenu(&e)
	if in.Event.Kind != im.EventMenu || in.Event.MenuKey != "status" || in.Event.DedupKey != im.DedupKey(ID, appA, "menu-1") {
		t.Fatalf("%+v", in.Event)
	}
	if got := im.Check(ownerBinding(), in.Event); got != "" {
		t.Fatalf("owner's menu click dropped: %q", got)
	}
	in.Event.SenderID = "ou_someone_else"
	if got := im.Check(ownerBinding(), in.Event); got != im.DropSender {
		t.Fatalf("someone else's menu click: %q", got)
	}
}
