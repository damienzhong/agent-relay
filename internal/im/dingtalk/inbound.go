package dingtalk

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/im"
)

// Inbound is a robot message after parsing, before the gate. Event's
// identity fields come from the platform's fields (conversationType,
// senderCorpId, senderStaffId, chatbotUserId, conversationId), never from
// what the sender wrote, the nickname or the avatar. sessionWebhook and the
// rest of the raw body are not kept.
type Inbound struct {
	Event im.Event // BindingID is 0: the gate sets it
	// ClientID is the app whose Stream connection delivered the message.
	ClientID string
	// RobotCode is the message's robotCode; "" when it has none. A robot
	// code other than ClientID makes the event no app's (Event.AppID "").
	RobotCode string
	// ChatbotUserID is the robot's chatbotUserId (part of Event.AppID).
	ChatbotUserID string
	// MsgType is msgtype: text, richText, picture, file, audio, video.
	MsgType string
	// At is createAt; the zero time when the message does not say.
	At time.Time
}

// botMessage is the data of a robot message callback (机器人接收消息: the
// fields AgentRelay reads; sessionWebhook, senderNick, the avatar and the
// conversation title are left out on purpose).
type botMessage struct {
	ConversationID   string          `json:"conversationId"`
	ConversationType string          `json:"conversationType"`
	ChatbotUserID    string          `json:"chatbotUserId"`
	MsgID            string          `json:"msgId"`
	SenderStaffID    string          `json:"senderStaffId"`
	SenderCorpID     string          `json:"senderCorpId"`
	CreateAt         flexInt         `json:"createAt"`
	RobotCode        string          `json:"robotCode"`
	MsgType          string          `json:"msgtype"`
	Text             *textContent    `json:"text"`
	Content          json.RawMessage `json:"content"`
}

type textContent struct {
	Content string `json:"content"`
}

// flexInt reads a number written as a JSON number or string (createAt is a
// number in the samples and a String in the field table).
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(bytes.TrimSpace(b)), `"`)
	if s == "" || s == "null" {
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil // not a time: ignored
	}
	*f = flexInt(n)
	return nil
}

// ParseMessage turns the data of a robot message callback, received on app
// clientID's connection, into an Inbound: the app (the connection's Client
// ID; a robotCode naming another robot leaves AppID empty, which no binding
// has) and chatbotUserId, the corp (senderCorpId),
// the sender (senderStaffId, only there once the app is published), the
// conversation (conversationId) and its type ("1" is a private chat,
// anything else a group), the message ID, the text and the attachment
// references (download codes). The dedup key is the platform, the app and
// msgId. DingTalk gives no quoted message (the receive documentation has no
// such field, P31), so QuotedID stays empty and the router's "#n" texts
// apply.
func ParseMessage(clientID string, data []byte) Inbound {
	in := Inbound{ClientID: clientID}
	ev := im.Event{Kind: im.EventMessage, Channel: ID, ChatType: im.ChatGroup}
	var m botMessage
	if json.Unmarshal(data, &m) != nil {
		in.Event = ev
		return in
	}
	in.RobotCode, in.ChatbotUserID, in.MsgType = m.RobotCode, m.ChatbotUserID, m.MsgType
	if m.RobotCode == "" || m.RobotCode == clientID {
		ev.AppID = AppID(clientID, m.ChatbotUserID)
	} // else another robot's message on this app's connection: no AppID, no binding matches
	ev.Tenant = m.SenderCorpID
	ev.SenderID = m.SenderStaffID
	ev.ChatID = m.ConversationID
	if m.ConversationType == "1" {
		ev.ChatType = im.ChatDirect
	}
	ev.MessageID = m.MsgID
	if m.MsgID != "" && clientID != "" {
		ev.DedupKey = im.DedupKey(ID, clientID, m.MsgID)
	}
	ev.Text, ev.Attachments = contentOf(m)
	if m.CreateAt > 0 {
		in.At = time.UnixMilli(int64(m.CreateAt))
	}
	in.Event = ev
	return in
}

// richItem is one element of a rich text message.
type richItem struct {
	Text                string `json:"text"`
	Type                string `json:"type"`
	DownloadCode        string `json:"downloadCode"`
	PictureDownloadCode string `json:"pictureDownloadCode"`
}

// fileContent is the content of picture, file, audio and video messages.
type fileContent struct {
	DownloadCode        string     `json:"downloadCode"`
	PictureDownloadCode string     `json:"pictureDownloadCode"`
	FileName            string     `json:"fileName"`
	VideoType           string     `json:"videoType"`
	RichText            []richItem `json:"richText"`
}

// contentOf reads a message's text and attachments: text; rich text (its
// text parts as lines, its pictures as images); a picture; a file with its
// name; audio and video as files.
func contentOf(m botMessage) (string, []im.Attachment) {
	if m.MsgType == "text" || m.MsgType == "" {
		if m.Text == nil {
			return "", nil
		}
		return strings.TrimSpace(m.Text.Content), nil
	}
	var c fileContent
	if json.Unmarshal(m.Content, &c) != nil {
		return "", nil
	}
	code := c.DownloadCode
	if code == "" {
		code = c.PictureDownloadCode
	}
	switch m.MsgType {
	case "richText":
		var lines []string
		var files []im.Attachment
		for _, it := range c.RichText {
			switch {
			case it.Text != "":
				lines = append(lines, it.Text)
			case it.DownloadCode != "":
				files = append(files, im.Attachment{Kind: im.AttachmentImage, ResourceKey: it.DownloadCode})
			case it.PictureDownloadCode != "":
				files = append(files, im.Attachment{Kind: im.AttachmentImage, ResourceKey: it.PictureDownloadCode})
			}
		}
		return strings.TrimSpace(strings.Join(lines, "\n")), files
	case "picture":
		if code == "" {
			return "", nil
		}
		return "", []im.Attachment{{Kind: im.AttachmentImage, ResourceKey: code}}
	case "file", "audio", "video":
		if code == "" {
			return "", nil
		}
		name := c.FileName
		switch {
		case name != "":
		case m.MsgType == "audio":
			name = "audio"
		case m.MsgType == "video":
			name = "video"
			if t := strings.ToLower(c.VideoType); t != "" && len(t) <= 8 && strings.Trim(t, "abcdefghijklmnopqrstuvwxyz0123456789") == "" {
				name += "." + t
			}
		}
		return "", []im.Attachment{{Kind: im.AttachmentFile, Name: name, ResourceKey: code}}
	}
	return "", nil
}
