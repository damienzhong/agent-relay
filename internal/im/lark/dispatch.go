package lark

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkapplication "github.com/larksuite/oapi-sdk-go/v3/service/application/v6"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	cardlark "agentrelay/internal/card/lark"
	"agentrelay/internal/im"
)

// errNotReceiving answers an admitted event while nothing receives: the
// platform delivers it again later.
var errNotReceiving = errors.New("lark: no receiver yet")

// notOwner is the toast of a button someone else tapped.
const notOwner = "只有绑定的本人能操作这张卡片"

func (c *Channel) onMessage(ctx context.Context, e *larkim.P2MessageReceiveV1) error {
	return c.deliver(ctx, c.tapByText(ctx, ParseMessage(e)))
}

// tapRE is 「点了「<按钮>」」: the other computer taps a button for the
// owner (两台电脑平级, v29). It cannot read a card's button values (Lark
// hides them from other apps), so it replies to the card with the
// button's text.
var tapRE = regexp.MustCompile(`^点了「([^「」\n]{1,40})」$`)

// tapByText turns a text reply 「点了「<按钮>」」 to one of this
// AgentRelay's cards into that button's callback, when the card has
// exactly one enabled button with that text now (Latest). The gate then
// checks it as a tap: the owner, in the bound private chat. Anything else
// stays the message it is.
func (c *Channel) tapByText(ctx context.Context, in Inbound) Inbound {
	ev := in.Event
	if ev.Kind != im.EventMessage || ev.QuotedID == "" || len(ev.Attachments) > 0 || c.cfg.Latest == nil {
		return in
	}
	m := tapRE.FindStringSubmatch(strings.TrimSpace(ev.Text))
	if m == nil {
		return in
	}
	lctx, cancel := context.WithTimeout(ctx, latestWait)
	defer cancel()
	card, err := c.cfg.Latest(lctx, ev.QuotedID)
	if err != nil {
		return in
	}
	var found []im.Callback
	pick := func(b im.Button) {
		if !b.Disabled && strings.TrimSpace(b.Text) == m[1] {
			found = append(found, b.Callback)
		}
	}
	for _, b := range card.Buttons {
		pick(b)
	}
	for _, r := range card.Rows {
		if r.Button != nil {
			pick(*r.Button)
		}
	}
	if len(found) != 1 {
		return in
	}
	cb := found[0]
	ev.Kind, ev.Callback = im.EventCallback, &cb
	ev.Text, ev.MessageID = "", ""
	in.CardMessage, ev.QuotedID = ev.QuotedID, ""
	in.Event = ev
	return in
}

func (c *Channel) onMenu(ctx context.Context, e *larkapplication.P2BotMenuV6) error {
	return c.deliver(ctx, ParseMenu(e))
}

// deliver runs a message or menu event through the hooks and the gate and
// hands an admitted one to Receive's handler in its own goroutine, so the
// platform gets its acknowledgement at once. A dropped event is
// acknowledged too (it must not come back).
func (c *Channel) deliver(ctx context.Context, in Inbound) error {
	if c.runHooks(ctx, in) {
		return nil
	}
	ev, ok, err := c.admit(ctx, in)
	if err != nil || !ok {
		return err
	}
	h := c.handler()
	if h == nil {
		return errNotReceiving
	}
	go h(ev)
	return nil
}

// Redeliver hands an event a hook took earlier to the gate and the
// scheduler, as if it had just arrived without the hooks (the setup page's
// first message, once its line is in effect). It reports whether the gate
// admitted it.
func (c *Channel) Redeliver(ctx context.Context, in Inbound) (bool, error) {
	ev, ok, err := c.admit(ctx, in)
	if err != nil || !ok {
		return false, err
	}
	h := c.handler()
	if h == nil {
		return false, errNotReceiving
	}
	go h(ev)
	return true, nil
}

// onCallback answers card.action.trigger within the platform's 3 seconds:
// a hook's or the owner's click is answered with the card as it is after
// the click (Latest), once the handler took it or 2 seconds passed;
// someone else's click is dropped and answered with the card unchanged
// and a toast. A repeated or stale click reaches the scheduler, which
// keeps the first result; the answer shows it.
func (c *Channel) onCallback(ctx context.Context, e *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
	in := ParseCallback(e)
	if c.runHooks(ctx, in) {
		return c.answer(in, ""), nil
	}
	ev, ok, err := c.admit(ctx, in)
	if err != nil {
		return nil, err
	}
	if !ok {
		return c.answer(in, notOwner), nil
	}
	h := c.handler()
	if h == nil {
		return nil, errNotReceiving
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h(ev)
	}()
	t := time.NewTimer(callbackWait)
	select {
	case <-done:
	case <-t.C:
	}
	t.Stop()
	return c.answer(in, ""), nil
}

// admit checks in against the effective lines of its app; ev has the
// binding's ID when it was admitted. A database error is returned so the
// platform delivers the event again.
func (c *Channel) admit(ctx context.Context, in Inbound) (im.Event, bool, error) {
	ev := in.Event
	if ev.AppID == "" {
		ok := c.gate.Admit(im.Binding{Channel: ID}, &ev)
		return ev, ok, nil
	}
	ls, err := lines(ctx, c.cfg.DB, ev.AppID)
	if err == nil && len(ls) == 0 {
		// No line of this app: check against the others, so the drop is
		// counted as another app's traffic when there is a line.
		ls, err = lines(ctx, c.cfg.DB, "")
	}
	if err != nil {
		c.logf("lark: reading the lines: %v", err)
		return ev, false, err
	}
	b := im.Binding{Channel: ID}
	for _, l := range ls {
		if im.Check(l.binding, ev) == "" {
			b = l.binding
			break
		}
	}
	if b.ID == 0 && len(ls) > 0 {
		b = ls[0].binding // counted under the first line's reason
	}
	ok := c.gate.Admit(b, &ev)
	return ev, ok, nil
}

func (c *Channel) handler() func(im.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.handle
}

func (c *Channel) runHooks(ctx context.Context, in Inbound) bool {
	c.mu.Lock()
	hooks := make([]Hook, 0, len(c.hooks))
	for id := 1; id <= c.hookSeq; id++ {
		if h := c.hooks[id]; h != nil {
			hooks = append(hooks, h)
		}
	}
	c.mu.Unlock()
	for _, h := range hooks {
		if h(ctx, in) {
			return true
		}
	}
	return false
}

// answer is the callback's response: the tapped card as Latest has it
// (lark.CallbackResponse) and a toast. Without Latest, or when the card is
// not known or the answer would be over 30 KB, only the toast goes back
// and the card stays as it is until the next update.
func (c *Channel) answer(in Inbound, toast string) *callback.CardActionTriggerResponse {
	resp := &callback.CardActionTriggerResponse{}
	if toast != "" {
		resp.Toast = &callback.Toast{Type: "info", Content: toast}
	}
	if c.cfg.Latest == nil || in.CardMessage == "" {
		return resp
	}
	ctx, cancel := context.WithTimeout(c.ctx, latestWait)
	defer cancel()
	card, err := c.cfg.Latest(ctx, in.CardMessage)
	if err != nil {
		return resp
	}
	body, err := cardlark.CallbackResponse(card, toast)
	if err != nil {
		return resp
	}
	var raw struct {
		Toast *callback.Toast `json:"toast"`
		Card  *struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		} `json:"card"`
	}
	if json.Unmarshal(body, &raw) != nil || raw.Card == nil {
		return resp
	}
	full := &callback.CardActionTriggerResponse{Toast: raw.Toast, Card: &callback.Card{Type: raw.Card.Type, Data: raw.Card.Data}}
	// The SDK sends the answer as json.Marshal makes it.
	if b, err := json.Marshal(full); err != nil || len(b) > cardlark.MaxBodyBytes {
		return resp
	}
	return full
}
