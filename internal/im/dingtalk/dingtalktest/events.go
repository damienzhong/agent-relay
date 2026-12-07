package dingtalktest

import "encoding/json"

// Message is a synthetic robot message callback, with the fields of the
// documentation (机器人接收消息 and the Stream protocol's sample):
// identities, the conversation, the session webhook and its expiry, the
// nickname, and one of the message types.
type Message struct {
	ConversationID   string
	ConversationType string // "1" private, "2" group
	ChatbotCorpID    string
	ChatbotUserID    string
	MsgID            string
	SenderNick       string
	SenderStaffID    string // empty: the app is not published
	SenderCorpID     string
	SenderID         string
	RobotCode        string
	SessionWebhook   string
	CreateAt         int64
	Title            string // conversationTitle of a group

	// One of these: Text (msgtype text), or MsgType with Content (picture,
	// file, audio, video, richText).
	Text    string
	MsgType string
	Content any
}

// JSON is the callback's data.
func (m Message) JSON() []byte {
	d := map[string]any{
		"conversationId":            m.ConversationID,
		"conversationType":          m.ConversationType,
		"chatbotCorpId":             m.ChatbotCorpID,
		"chatbotUserId":             m.ChatbotUserID,
		"msgId":                     m.MsgID,
		"senderNick":                m.SenderNick,
		"isAdmin":                   false,
		"senderCorpId":              m.SenderCorpID,
		"senderId":                  m.SenderID,
		"sessionWebhook":            m.SessionWebhook,
		"sessionWebhookExpiredTime": m.CreateAt + 5400000,
		"createAt":                  m.CreateAt,
		"isInAtList":                true,
		"atUsers":                   []any{},
	}
	if m.SenderStaffID != "" {
		d["senderStaffId"] = m.SenderStaffID
	}
	if m.RobotCode != "" {
		d["robotCode"] = m.RobotCode
	}
	if m.Title != "" {
		d["conversationTitle"] = m.Title
	}
	if m.MsgType == "" || m.MsgType == "text" {
		d["msgtype"] = "text"
		d["text"] = map[string]string{"content": m.Text}
	} else {
		d["msgtype"] = m.MsgType
		d["content"] = m.Content
	}
	b, _ := json.Marshal(d)
	return b
}

// Picture is the content of a picture message.
func Picture(code string) map[string]string { return map[string]string{"downloadCode": code} }

// FileContent is the content of a file message.
func FileContent(code, name string) map[string]string {
	return map[string]string{"downloadCode": code, "fileName": name}
}

// Rich is the content of a rich text message: strings are text parts,
// Image values pictures.
func Rich(parts ...any) map[string]any {
	var items []map[string]string
	for _, p := range parts {
		switch v := p.(type) {
		case string:
			items = append(items, map[string]string{"text": v})
		case Image:
			items = append(items, map[string]string{"downloadCode": string(v), "type": "picture"})
		}
	}
	return map[string]any{"richText": items}
}

// Image is a picture of a rich text message, by download code.
type Image string
