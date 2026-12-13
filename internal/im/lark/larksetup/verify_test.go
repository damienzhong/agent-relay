package larksetup

import (
	"encoding/json"
	"strings"
	"testing"

	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/setup"
)

// bindOwner takes the existing-app path to a bound draft and returns its
// binding ID.
func (f *fx) bindOwner() int64 {
	f.t.Helper()
	f.configureExisting()
	f.push(appA, larktest.MessageEvent(codeMsg(f.codeText(stepCode))))
	f.waitFor("the candidate", func() bool { c, _ := f.p.Candidate(f.ctx); return c != nil })
	c, _ := f.p.Candidate(f.ctx)
	id := f.storeBinding(c)
	if err := f.p.Bound(f.ctx, id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// cardTitle reads the header title of a card JSON content.
func cardTitle(content string) string {
	var c struct {
		Header struct {
			Title struct {
				Content string `json:"content"`
			} `json:"title"`
		} `json:"header"`
	}
	_ = json.Unmarshal([]byte(content), &c)
	return c.Header.Title.Content
}

// Guard test (R4.1): the verification goes through the formal path: the
// owner's 「验通」 message (someone else's does not count) gets the
// verification card, which is updated in place once; the owner's tap on
// 「收到了」 (someone else's does not count) comes back as the callback
// and the answer shows 已验通. The page sees each link.
func TestVerificationFourLinks(t *testing.T) {
	f := newFx(t)
	id := f.bindOwner()
	ch, err := f.p.StartVerify(f.ctx, id)
	if err != nil || len(ch.Text) != 4 || strings.Contains(ch.Text, "验通") {
		t.Fatalf("challenge %+v, %v", ch, err)
	}
	status := func() setup.Result {
		r, err := f.p.VerifyStatus(f.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := status(); item(r, "message").Status != setup.Waiting {
		t.Fatalf("before the message: %s", show(r))
	}
	other := codeMsg(ch.Text)
	other.OpenID = "ou_someone_else_synthetic"
	f.push(appA, larktest.MessageEvent(other))
	if r := status(); item(r, "message").Status != setup.Waiting {
		t.Fatalf("someone else's message counted: %s", show(r))
	}
	f.push(appA, larktest.MessageEvent(codeMsg(ch.Text)))
	f.waitFor("the card sent and updated", func() bool {
		r := status()
		return item(r, "card_updated").Status == setup.Pass
	})
	msgs, patches, _, _ := f.srv.Snapshot()
	var cardID string
	for _, m := range msgs {
		if m.MsgType == "interactive" && m.ChatID == chatA && strings.HasPrefix(cardTitle(m.Content), "验通") {
			cardID = m.ID
		}
	}
	if cardID == "" || len(patches) == 0 || patches[len(patches)-1].ID != cardID || cardTitle(patches[len(patches)-1].Content) != "验通：卡片能更新" {
		t.Fatalf("messages %+v, patches %+v", msgs, patches)
	}
	if r := status(); item(r, "button").Status != setup.Waiting || item(r, "message").Status != setup.Pass || item(r, "card_sent").Status != setup.Pass {
		t.Fatalf("before the tap: %s", show(r))
	}
	var verifyID string
	f.p.mu.Lock()
	verifyID = f.p.trials[id].verifyID
	f.p.mu.Unlock()
	tap := larktest.Click{AppID: appA, Tenant: tenantA, OpenID: "ou_someone_else_synthetic", ChatID: chatA, MessageID: cardID,
		Value: map[string]any{"verify_id": verifyID}}
	f.push(appA, larktest.CallbackEvent(tap))
	if r := status(); item(r, "button").Status != setup.Waiting {
		t.Fatalf("someone else's tap counted: %s", show(r))
	}
	tap.OpenID = owner
	data := f.push(appA, larktest.CallbackEvent(tap))
	var a struct {
		Card *struct {
			Data json.RawMessage `json:"data"`
		} `json:"card"`
	}
	if err := json.Unmarshal(data, &a); err != nil || a.Card == nil || cardTitle(string(a.Card.Data)) != "已验通" {
		t.Fatalf("the tap's answer %s", data)
	}
	if r := status(); !passed(r) {
		t.Fatalf("after the tap: %s", show(r))
	}
	if len(f.admitted()) != 0 {
		t.Fatalf("verification traffic reached the scheduler: %+v", f.admitted())
	}
	// No trial (a restart): the page is told to start again.
	if r, _ := f.p.VerifyStatus(f.ctx, id+100); r.Failure() == nil || r.Failure().Code != CodeNoTrial {
		t.Fatalf("no trial: %s", show(r))
	}
}
