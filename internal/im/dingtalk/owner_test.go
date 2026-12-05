package dingtalk

import (
	"testing"
	"time"
)

func dm(text string) Message {
	return Message{MsgID: "m1", ConversationType: "1", ChatbotCorpID: "corp", ChatbotUserID: "bot",
		SenderCorpID: "corp", SenderStaffID: "staff", SenderID: "sender", Text: text}
}

func TestChallengeBindsOnce(t *testing.T) {
	c, err := NewChallenge(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := c.Redeem(dm("绑定 000000x"), now); err == nil {
		t.Error("wrong code accepted")
	}
	group := dm("绑定 " + c.Code)
	group.ConversationType = "2"
	if _, err := c.Redeem(group, now); err == nil {
		t.Error("group chat accepted")
	}
	o, err := c.Redeem(dm("  绑定 "+c.Code+" "), now)
	if err != nil || !o.Bound() {
		t.Fatalf("redeem = %+v, %v", o, err)
	}
	if _, err := c.Redeem(dm("绑定 "+c.Code), now); err == nil {
		t.Error("replayed code accepted")
	}
}

func TestChallengeExpires(t *testing.T) {
	c, _ := NewChallenge(time.Minute)
	if _, err := c.Redeem(dm("绑定 "+c.Code), time.Now().Add(2*time.Minute)); err == nil {
		t.Error("expired code accepted")
	}
}

func TestOwnerMatches(t *testing.T) {
	c, _ := NewChallenge(time.Minute)
	o, err := c.Redeem(dm("绑定 "+c.Code), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !o.Matches(dm("hi")) {
		t.Fatal("owner rejected")
	}
	for name, mut := range map[string]func(*Message){
		"group":      func(m *Message) { m.ConversationType = "2" },
		"other user": func(m *Message) { m.SenderStaffID = "other" },
		"other corp": func(m *Message) { m.SenderCorpID = "x" },
		"other bot":  func(m *Message) { m.ChatbotUserID = "bot2" },
		"bot corp":   func(m *Message) { m.ChatbotCorpID = "x" },
	} {
		m := dm("hi")
		mut(&m)
		if o.Matches(m) {
			t.Errorf("%s accepted", name)
		}
	}
	if (Owner{}).Matches(dm("hi")) {
		t.Error("unbound owner matched")
	}
}
