package lark

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkapplication "github.com/larksuite/oapi-sdk-go/v3/service/application/v6"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	cardlark "agentrelay/internal/card/lark"
	"agentrelay/internal/im"
)

// Inbound is a platform event after parsing, before the gate. Event's
// identity fields come from the event itself (never from text the sender
// wrote); a sender of another tenant or a bot gets a Tenant or SenderID
// that no binding has, so im.Check drops it.
type Inbound struct {
	Event im.Event // BindingID is 0: the gate sets it
	// AppTenant is the header's tenant_key: the tenant the app belongs to.
	AppTenant string
	// External: the sender or operator belongs to another tenant than the
	// app (an external contact). Event.Tenant is then "external:<tenant>".
	External bool
	// FromBot: the sender is not a user (sender_type is not "user"), for
	// example the bot's own echo. Event.SenderID is then empty.
	FromBot bool
	// CardMessage is the message of the tapped card (callbacks only):
	// context.open_message_id.
	CardMessage string
	// At is when the platform says the message was sent or the button
	// tapped; the zero time when it does not say.
	At time.Time
}

// header returns the v2 event header, or an empty one.
func header(b *larkevent.EventV2Base) larkevent.EventHeader {
	if b == nil || b.Header == nil {
		return larkevent.EventHeader{}
	}
	return *b.Header
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// tenantOf is Event.Tenant for an actor of tenant actor in an app of
// tenant app: the app's tenant, or an external marker no binding matches.
// An actor tenant the platform does not give is taken as the app's.
func tenantOf(app, actor string) (tenant string, external bool) {
	if actor == "" || actor == app {
		return app, false
	}
	return "external:" + actor, true
}

// millis reads a millisecond timestamp string.
func millis(s string) time.Time {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(n)
}

// ParseMessage turns im.message.receive_v1 into an Inbound: the sender's
// open_id (only when sender_type is user), the app and tenant, the chat
// and its type (p2p is direct, anything else a group), the message ID and
// parent_id (the quoted message of a long-press reply), the text and the
// attachment references. The dedup key is the platform, the app and the
// message ID (a redelivery has the same message ID).
func ParseMessage(e *larkim.P2MessageReceiveV1) Inbound {
	h := header(e.EventV2Base)
	in := Inbound{AppTenant: h.TenantKey}
	ev := im.Event{Kind: im.EventMessage, Channel: ID, AppID: h.AppID, Tenant: h.TenantKey, ChatType: im.ChatGroup}
	if e.Event == nil || e.Event.Message == nil {
		in.Event = ev
		return in
	}
	m := e.Event.Message
	if s := e.Event.Sender; s != nil {
		ev.Tenant, in.External = tenantOf(h.TenantKey, str(s.TenantKey))
		in.FromBot = str(s.SenderType) != "user"
		if !in.FromBot && s.SenderId != nil {
			ev.SenderID = str(s.SenderId.OpenId)
		}
	} else {
		in.FromBot = true
	}
	ev.ChatID = str(m.ChatId)
	if str(m.ChatType) == "p2p" {
		ev.ChatType = im.ChatDirect
	}
	ev.MessageID = str(m.MessageId)
	ev.QuotedID = str(m.ParentId)
	ev.Text, ev.Attachments = content(str(m.MessageType), str(m.Content))
	if ev.MessageID != "" && ev.AppID != "" {
		ev.DedupKey = im.DedupKey(ID, ev.AppID, ev.MessageID)
	}
	// A button sent as text by the other computer (cardlark.ButtonText):
	// the callback of that button, as if tapped in this chat.
	if str(m.MessageType) == "text" && len(ev.Attachments) == 0 {
		if cb, ok := cardlark.ParseButtonText(ev.Text); ok {
			ev.Kind, ev.Callback = im.EventCallback, &cb
			ev.Text, ev.MessageID, ev.QuotedID = "", "", ""
		}
	}
	in.At = millis(str(m.CreateTime))
	in.Event = ev
	return in
}

// leadingMentions are the "@_user_1" placeholders the platform writes for
// @-mentions at the start of a text (the owner @-ing the bot in the
// private chat): dropped, so 「@AgentRelay 停止」 is the 停止 command.
var leadingMentions = regexp.MustCompile(`^(\s*@_user_\d+)+\s*`)

// content reads a received message's content (接收消息内容): the text of
// text and rich text (post) messages, and the images and files to
// download: an image message, the images and videos of a post, a file,
// an audio or a video message.
func content(kind, raw string) (string, []im.Attachment) {
	switch kind {
	case "text":
		var c struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(raw), &c)
		return leadingMentions.ReplaceAllString(c.Text, ""), nil
	case "image":
		var c struct {
			ImageKey string `json:"image_key"`
		}
		if json.Unmarshal([]byte(raw), &c) != nil || c.ImageKey == "" {
			return "", nil
		}
		return "", []im.Attachment{{Kind: im.AttachmentImage, ResourceKey: c.ImageKey}}
	case "file", "media", "audio":
		var c struct {
			FileKey  string `json:"file_key"`
			FileName string `json:"file_name"`
		}
		if json.Unmarshal([]byte(raw), &c) != nil || c.FileKey == "" {
			return "", nil
		}
		if c.FileName == "" && kind == "audio" {
			c.FileName = "audio.opus"
		}
		return "", []im.Attachment{{Kind: im.AttachmentFile, Name: c.FileName, ResourceKey: c.FileKey}}
	case "post":
		return post(raw)
	}
	return "", nil
}

type postElement struct {
	Tag      string `json:"tag"`
	Text     string `json:"text"`
	Href     string `json:"href"`
	UserName string `json:"user_name"`
	ImageKey string `json:"image_key"`
	FileKey  string `json:"file_key"`
	Language string `json:"language"`
}

// post reads a rich text message: the title and the paragraphs as lines
// of text, the images (img) and videos (media) as attachments.
func post(raw string) (string, []im.Attachment) {
	var c struct {
		Title   string          `json:"title"`
		Content [][]postElement `json:"content"`
	}
	if json.Unmarshal([]byte(raw), &c) != nil {
		return "", nil
	}
	var lines []string
	if strings.TrimSpace(c.Title) != "" {
		lines = append(lines, c.Title)
	}
	var files []im.Attachment
	for _, para := range c.Content {
		var b strings.Builder
		for _, el := range para {
			switch el.Tag {
			case "text":
				b.WriteString(el.Text)
			case "a":
				b.WriteString(el.Text)
				if el.Href != "" && el.Href != el.Text {
					b.WriteString(" (" + el.Href + ")")
				}
			case "at":
				b.WriteString("@" + el.UserName)
			case "code_block":
				if b.Len() > 0 {
					lines = append(lines, b.String())
					b.Reset()
				}
				lines = append(lines, "```"+strings.ToLower(el.Language), el.Text, "```")
			case "hr":
				if b.Len() > 0 {
					lines = append(lines, b.String())
					b.Reset()
				}
				lines = append(lines, "---")
			case "img":
				if el.ImageKey != "" {
					files = append(files, im.Attachment{Kind: im.AttachmentImage, ResourceKey: el.ImageKey})
				}
			case "media":
				if el.FileKey != "" {
					files = append(files, im.Attachment{Kind: im.AttachmentFile, ResourceKey: el.FileKey})
				}
			}
		}
		if b.Len() > 0 {
			lines = append(lines, b.String())
		}
	}
	return strings.Join(lines, "\n"), files
}

// ParseCallback turns card.action.trigger into an Inbound: the operator's
// open_id and tenant, the app, the card's chat (open_chat_id; the callback
// does not say the chat type, so it stays empty), the button value (only
// the shapes internal/card/lark makes; another value leaves Callback nil)
// and the card's message. The dedup key is the platform, the app and the
// callback's event ID.
func ParseCallback(e *callback.CardActionTriggerEvent) Inbound {
	h := header(e.EventV2Base)
	in := Inbound{AppTenant: h.TenantKey, At: millis(h.CreateTime)}
	ev := im.Event{Kind: im.EventCallback, Channel: ID, AppID: h.AppID, Tenant: h.TenantKey}
	if h.EventID != "" && h.AppID != "" {
		ev.DedupKey = im.DedupKey(ID, h.AppID, h.EventID)
	}
	if e.Event == nil {
		in.Event = ev
		return in
	}
	if op := e.Event.Operator; op != nil {
		ev.SenderID = op.OpenID
		ev.Tenant, in.External = tenantOf(h.TenantKey, str(op.TenantKey))
	}
	if cx := e.Event.Context; cx != nil {
		ev.ChatID = cx.OpenChatID
		in.CardMessage = cx.OpenMessageID
	}
	if a := e.Event.Action; a != nil && a.Value != nil {
		if cb, err := cardlark.ParseValue(a.Value); err == nil {
			ev.Callback = &cb
		}
	}
	in.Event = ev
	return in
}

// ParseMenu turns application.bot.menu_v6 into an Inbound: the operator's
// open_id, the app and tenant and the menu item's event_key. A menu event
// has no chat. The dedup key is the platform, the app and the event ID.
func ParseMenu(e *larkapplication.P2BotMenuV6) Inbound {
	h := header(e.EventV2Base)
	in := Inbound{AppTenant: h.TenantKey, At: millis(h.CreateTime)}
	ev := im.Event{Kind: im.EventMenu, Channel: ID, AppID: h.AppID, Tenant: h.TenantKey}
	if h.EventID != "" && h.AppID != "" {
		ev.DedupKey = im.DedupKey(ID, h.AppID, h.EventID)
	}
	if e.Event != nil {
		ev.MenuKey = str(e.Event.EventKey)
		if op := e.Event.Operator; op != nil && op.OperatorId != nil {
			ev.SenderID = str(op.OperatorId.OpenId)
		}
	}
	in.Event = ev
	return in
}
