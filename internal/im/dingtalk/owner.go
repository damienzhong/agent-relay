// Package dingtalk receives DingTalk enterprise-app robot direct messages over
// Stream mode and accepts only the bound owner.
package dingtalk

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// Message is the subset of a robot callback used for identity checks.
type Message struct {
	MsgID            string
	ConversationType string // "1" is a direct chat
	ConversationID   string
	ChatbotCorpID    string
	ChatbotUserID    string
	SenderCorpID     string
	SenderStaffID    string
	SenderID         string
	Text             string
}

// Owner is the persisted binding of one person to one robot.
type Owner struct {
	ChatbotCorpID string `json:"chatbot_corp_id"`
	ChatbotUserID string `json:"chatbot_user_id"`
	SenderCorpID  string `json:"sender_corp_id"`
	SenderStaffID string `json:"sender_staff_id"`
	SenderID      string `json:"sender_id"`
}

func (o Owner) Bound() bool {
	return o.ChatbotUserID != "" && (o.SenderStaffID != "" || o.SenderID != "")
}

// Matches reports whether m is a direct message from o to o's robot.
func (o Owner) Matches(m Message) bool {
	if !o.Bound() || m.ConversationType != "1" {
		return false
	}
	if m.ChatbotCorpID != o.ChatbotCorpID || m.ChatbotUserID != o.ChatbotUserID || m.SenderCorpID != o.SenderCorpID {
		return false
	}
	if o.SenderStaffID != "" {
		return m.SenderStaffID == o.SenderStaffID
	}
	return m.SenderID == o.SenderID
}

// Challenge is a one-time binding code shown in the local terminal.
type Challenge struct {
	Code    string
	Expires time.Time
	used    bool
}

func NewChallenge(ttl time.Duration) (*Challenge, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return nil, err
	}
	return &Challenge{Code: fmt.Sprintf("%06d", n.Int64()), Expires: time.Now().Add(ttl)}, nil
}

// Redeem binds the sender of m if m is a direct message carrying the code
// before expiry. A challenge works once.
func (c *Challenge) Redeem(m Message, now time.Time) (Owner, error) {
	switch {
	case c == nil || c.used:
		return Owner{}, fmt.Errorf("没有待用的绑定码")
	case now.After(c.Expires):
		return Owner{}, fmt.Errorf("绑定码已过期")
	case m.ConversationType != "1":
		return Owner{}, fmt.Errorf("只能在单聊中绑定")
	case subtle.ConstantTimeCompare([]byte(strings.TrimSpace(m.Text)), []byte("绑定 "+c.Code)) != 1:
		return Owner{}, fmt.Errorf("绑定码不正确")
	case m.ChatbotUserID == "" || (m.SenderStaffID == "" && m.SenderID == ""):
		return Owner{}, fmt.Errorf("消息缺少身份字段")
	}
	c.used = true
	return Owner{ChatbotCorpID: m.ChatbotCorpID, ChatbotUserID: m.ChatbotUserID, SenderCorpID: m.SenderCorpID,
		SenderStaffID: m.SenderStaffID, SenderID: m.SenderID}, nil
}
