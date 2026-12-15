package larksetup

import (
	"context"
	"fmt"
	"regexp"
	"time"
	"unicode/utf8"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/im/lark"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/setup"
)

// The first message (the setup page's third screen 「发消息试试」, design
// 「绑定和验通合成一步」): the owner's first private message to the new bot is
// a real task. It is answered with a card 「是你本人吗？」; the tap on 「是我，
// 开始干活」 (and, unless the sender is the person who scanned the QR code,
// the setup page's 「是我」 too) binds the owner, and that one exchange proves
// receiving, sending, updating a card and the button. Once the line is in
// effect the message goes to the scheduler as the first task.

var _ setup.FirstContact = (*Provider)(nil)

// AppLink opens the private chat with an app's bot (Lark applink 「打开机器人
// 会话」, verification/probes.md P49).
const AppLink = "https://applink.larksuite.com/client/bot/open?appId="

// armWindow is how long the setup page's third screen keeps the first
// message armed after the page last showed it.
const armWindow = 2 * time.Hour

// maxContacts bounds the first messages kept (one per sender).
const maxContacts = 5

// contact is a first message waiting for its 「是我」.
type contact struct {
	id      string // the button's verify_id
	in      lark.Inbound
	app     string
	tenant  string
	sender  string
	chat    string
	text    string // the first 40 characters
	at      time.Time
	cardID  int64
	sent    bool
	sendErr error // the card did not go out
	phone   bool  // the owner tapped 「是我，开始干活」
	desktop bool  // the setup page stored the binding (Bound)
	binding int64 // the binding, once stored
	// The card's updates in place: want is the state it should show
	// (card.VerifyUpdated or VerifyDone), shown the state an update put on
	// the platform, pending the updates still waiting for the platform,
	// lastErr the last one that failed. updErr is set once none is pending
	// and the card does not show want: the page offers 「重试」.
	want    string
	shown   string
	pending int
	lastErr error
	updErr  error
	done    bool // the card shows 「✓ 是我」
	replay  bool // handed to the scheduler
}

// stateRank orders the card's states.
func stateRank(state string) int {
	switch state {
	case card.VerifyUpdated:
		return 1
	case card.VerifyDone:
		return 2
	}
	return 0
}

var contactLabels = [][2]string{{"message", "收到你的消息"}, {"card_sent", "回了一张卡片"}, {"button", "在 Lark 上点了「是我」"},
	{"card_updated", "卡片已更新"}}

// OpenChat is the applink of the app being set up and its bot's name; it
// arms the first message.
func (p *Provider) OpenChat(ctx context.Context) (string, string, bool) {
	p.mu.Lock()
	app := p.st.AppID
	if app == "" {
		p.mu.Unlock()
		return "", "", false
	}
	p.armedAt = p.now()
	name, known := p.botNames[app]
	p.mu.Unlock()
	if !known {
		p.fetchBotName(app)
	}
	return AppLink + app, name, true
}

// fetchBotName asks the platform for the bot's name in the background.
func (p *Provider) fetchBotName(app string) {
	p.mu.Lock()
	if p.botNames == nil {
		p.botNames = map[string]string{}
	}
	if _, ok := p.botNames[app]; ok {
		p.mu.Unlock()
		return
	}
	p.botNames[app] = ""
	p.mu.Unlock()
	go func() {
		sec, err := p.secrets.Get(lark.KeychainService, app)
		if err != nil || sec == "" {
			return
		}
		ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
		defer cancel()
		if b, err := p.ch.AppBot(ctx, app, sec); err == nil {
			p.mu.Lock()
			p.botNames[app] = b.Name
			p.mu.Unlock()
		}
	}()
}

// unbound reports whether no binding has app yet.
func (p *Provider) unbound(ctx context.Context, app string) bool {
	var n int
	err := p.cfg.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM binding WHERE channel = ? AND app_id = ?`, string(lark.ID), app).Scan(&n)
	return err == nil && n == 0
}

// onFirst is the hook of the first message and of its card's button.
func (p *Provider) onFirst(ctx context.Context, in lark.Inbound) bool {
	ev := in.Event
	switch ev.Kind {
	case im.EventMessage:
		return p.firstMessage(ctx, in)
	case im.EventCallback:
		if ev.Callback == nil || ev.Callback.Object != im.CallbackVerify {
			return false
		}
		return p.contactButton(ctx, in)
	}
	return false
}

// codeShape is the one-time code, 「4M8D-R2」: a message of this shape is a code
// that went to the wrong place (expired), never somebody's first message.
var codeShape = regexp.MustCompile(`^[A-Z0-9]{4}-[A-Z0-9]{2}$`)

// setupMessage reports whether text is meant for a setup step and not a first
// message: a code of that shape, or the token of a verification trial that is
// running. A four-letter first message such as "test" is neither.
func (p *Provider) setupMessage(text string) bool {
	if code, ok := parseWord(text, codeWord); ok && codeShape.MatchString(code) {
		return true
	}
	token, ok := parseWord(text, verifyWord)
	if !ok {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, t := range p.trials {
		if sameCode(t.token, token) {
			return true
		}
	}
	return false
}

func (p *Provider) firstMessage(ctx context.Context, in lark.Inbound) bool {
	ev := in.Event
	if p.setupMessage(ev.Text) {
		return false // a one-time code of 「重新配置应用」 or a live verification token
	}
	if in.FromBot || ev.SenderID == "" || ev.ChatType != im.ChatDirect || in.External || ev.Tenant == "" ||
		ev.Tenant != in.AppTenant || ev.ChatID == "" || ev.AppID == "" {
		return false // the gate drops it: groups and other tenants never run anything
	}
	p.mu.Lock()
	app := p.st.AppID
	armed := app != "" && ev.AppID == app && !p.armedAt.IsZero() && p.now().Sub(p.armedAt) < armWindow
	var again *contact // the draft whose first message was lost (a restart)
	for id, b := range p.recontact {
		if b.AppID == ev.AppID && im.Check(b, ev) == "" {
			again = &contact{binding: id, desktop: true}
		}
	}
	refused := p.refused[ev.SenderID]
	for _, c := range p.contacts {
		if c.sender == ev.SenderID && c.app == ev.AppID {
			p.mu.Unlock()
			return true // one first message per sender; repeats and redeliveries are dropped
		}
	}
	p.mu.Unlock()
	if refused || (!armed && again == nil) {
		return false
	}
	if again == nil && !p.unbound(ctx, ev.AppID) {
		return false
	}
	text := ev.Text
	if utf8.RuneCountInString(text) > 40 {
		text = string([]rune(text)[:40]) + "…"
	}
	c := &contact{id: randomID(), in: in, app: ev.AppID, tenant: ev.Tenant, sender: ev.SenderID, chat: ev.ChatID, text: text, at: p.now()}
	if again != nil {
		c.desktop, c.binding = true, again.binding
	}
	p.mu.Lock()
	if len(p.contacts) >= maxContacts {
		p.mu.Unlock()
		return true
	}
	p.contacts = append(p.contacts, c)
	if again != nil {
		delete(p.recontact, again.binding)
	}
	p.mu.Unlock()
	go p.sendContact(c)
	return true
}

func (p *Provider) chatOf(c *contact) scheduler.Chat {
	return scheduler.Chat{BindingID: c.binding, Channel: lark.ID, ChatID: c.chat}
}

// sendContact answers the first message with the card.
func (p *Provider) sendContact(c *contact) {
	p.ch.Associate(c.chat, c.app)
	ctx, cancel := context.WithTimeout(p.ctx, verifyTimeout)
	defer cancel()
	p.mu.Lock()
	chat := p.chatOf(c)
	p.mu.Unlock()
	d, err := p.cards.Verify(ctx, card.VerifyCard{Chat: chat, VerifyID: c.id, State: card.VerifyReceived, At: c.at, Contact: true})
	p.mu.Lock()
	if err != nil {
		c.sendErr = err
		p.mu.Unlock()
		p.logf("lark setup: the first message's card was not sent: %v", err)
		return
	}
	c.cardID, c.sent, c.sendErr = d.CardID, true, nil
	// A card sent again (「重试」) after the owner tapped on the old one
	// shows what the old one should have.
	state := ""
	if c.phone && !c.done {
		state = card.VerifyUpdated
		if c.desktop || p.autoLocked(c) {
			state = card.VerifyDone
		}
	}
	p.mu.Unlock()
	if state != "" {
		p.contactCard(ctx, c, state)
	}
}

// autoLocked: the phone's tap alone binds (the sender scanned the QR code).
func (p *Provider) autoLocked(c *contact) bool {
	return p.st.mode() == ModeScan && p.st.Scanner != "" && c.sender == p.st.Scanner && c.app == p.st.AppID
}

// contactCard updates the card in place and waits until the platform has
// it or ctx ends (the card renderer retries meanwhile).
func (p *Provider) contactCard(ctx context.Context, c *contact, state string) {
	p.mu.Lock()
	id, chat := c.cardID, p.chatOf(c)
	if id == 0 {
		p.mu.Unlock()
		return
	}
	c.pending++
	// Never back: an update asked for before a later one (the phone's tap
	// racing the page's binding, a 「重试」) shows the latest state too.
	if stateRank(state) > stateRank(c.want) {
		c.want = state
	}
	state = c.want
	c.updErr, c.lastErr = nil, nil
	p.mu.Unlock()
	_, err := p.cards.Verify(ctx, card.VerifyCard{Chat: chat, CardID: id, VerifyID: c.id, State: state, At: c.at, Contact: true})
	p.mu.Lock()
	defer p.mu.Unlock()
	c.pending--
	switch {
	case err != nil:
		p.logf("lark setup: the first message's card was not updated: %v", err)
		if stateRank(state) > stateRank(c.shown) {
			c.lastErr = err
		}
	case stateRank(state) > stateRank(c.shown):
		c.shown = state
	}
	if state == card.VerifyDone && err == nil {
		c.done = true
	}
	if c.pending == 0 && stateRank(c.shown) < stateRank(c.want) {
		c.updErr = c.lastErr
		if c.updErr == nil {
			c.updErr = context.DeadlineExceeded
		}
	}
}

// retryContact is 「重试」 for a first message: its card is sent again, or
// updated again to the state it should show; a card recalled or deleted
// in Lark is sent anew. It reports whether there was something to retry.
// The caller holds p.mu.
func (p *Provider) retryContact(c *contact) bool {
	switch {
	case c.sendErr != nil || (c.updErr != nil && gone(c.updErr)):
		c.sendErr, c.updErr, c.lastErr, c.sent, c.cardID, c.shown, c.done = nil, nil, nil, false, 0, "", false
		go p.sendContact(c)
	case c.updErr != nil:
		state := c.want
		c.updErr = nil
		c.pending++ // until contactCard counts itself: the page shows it waiting, not failed
		go func() {
			ctx, cancel := context.WithTimeout(p.ctx, verifyTimeout)
			defer cancel()
			p.contactCard(ctx, c, state)
			p.mu.Lock()
			c.pending--
			if c.pending == 0 && stateRank(c.shown) < stateRank(c.want) && c.updErr == nil {
				c.updErr = c.lastErr
				if c.updErr == nil {
					c.updErr = context.DeadlineExceeded
				}
			}
			p.mu.Unlock()
		}()
	default:
		return false
	}
	return true
}

func (p *Provider) contactButton(ctx context.Context, in lark.Inbound) bool {
	ev := in.Event
	p.mu.Lock()
	var c *contact
	for _, x := range p.contacts {
		if x.id == ev.Callback.ID {
			c = x
		}
	}
	if c == nil {
		p.mu.Unlock()
		return false
	}
	if ev.SenderID != c.sender || ev.AppID != c.app || in.External || ev.Tenant != c.tenant {
		p.mu.Unlock()
		return false // someone else: the gate answers 「只有绑定的本人能操作这张卡片」
	}
	first := !c.phone
	c.phone = true
	state := card.VerifyUpdated
	if c.desktop || p.autoLocked(c) {
		state = card.VerifyDone
	}
	p.mu.Unlock()
	if first {
		// The callback is answered with the card as it will be (Latest);
		// the update is waited for here only briefly, and goes on after
		// the answer: a slow network is not a failed update.
		done := make(chan struct{})
		go func() {
			defer close(done)
			uctx, cancel := context.WithTimeout(p.ctx, verifyTimeout)
			defer cancel()
			p.contactCard(uctx, c, state)
		}()
		t := time.NewTimer(buttonWait)
		select {
		case <-done:
		case <-t.C:
		}
		t.Stop()
	}
	return true
}

// activeContact is the first message waiting for its binding; the caller
// holds p.mu.
func (p *Provider) activeContact() *contact {
	for _, c := range p.contacts {
		if c.binding == 0 {
			return c
		}
	}
	return nil
}

func (p *Provider) contactFor(bindingID int64) *contact {
	for _, c := range p.contacts {
		if c.binding == bindingID {
			return c
		}
	}
	return nil
}

// contactCandidate is the binding candidate of a first message; the caller
// holds p.mu.
func (p *Provider) contactCandidate(c *contact) *setup.Candidate {
	at := c.at.In(p.loc).Format("15:04")
	return &setup.Candidate{
		Summary: fmt.Sprintf("收到一句话：「%s」（%s）", c.text, at),
		Details: fmt.Sprintf("App ID：%s\n租户：%s\nopen_id：%s\n私聊 ID：%s", c.app, c.tenant, c.sender, c.chat),
		Binding: setup.BindingRecord{Platform: lark.Platform, AppID: c.app, KeychainRef: lark.SecretRef(c.app), TenantID: c.tenant,
			OwnerUserID: c.sender, OwnerChatID: c.chat},
		Text: c.text, At: c.at.UnixMilli(), Phone: c.phone, Auto: p.autoLocked(c), Fail: contactFail(c)}
}

// contactFail is the failed link of a first message before its binding:
// its card did not go out.
func contactFail(c *contact) *setup.Item {
	if c.sendErr == nil {
		return nil
	}
	return &setup.Item{ID: "card_sent", Label: contactLabels[1][1], Status: setup.Fail, Code: CodeCardSend,
		Detail: detail(c.sendErr), Fix: cardTrouble(c.sendErr, true)}
}

// boundContact is Bound for a first message: the card turns 「✓ 是我」 once
// the phone tapped too. It reports whether bindingID was a first message.
func (p *Provider) boundContact(ctx context.Context, b im.Binding) bool {
	p.mu.Lock()
	var c *contact
	for _, x := range p.contacts {
		if x.binding == 0 && x.sender == b.OwnerID && x.chat == b.ChatID && x.app == b.AppID {
			c = x
		}
	}
	if c == nil {
		p.mu.Unlock()
		return false
	}
	c.desktop, c.binding = true, b.ID
	kept := []*contact{c}
	p.contacts = kept
	finish := c.phone && c.sent && !c.done
	p.mu.Unlock()
	if finish {
		go func() {
			ctx, cancel := context.WithTimeout(p.ctx, verifyTimeout)
			defer cancel()
			p.contactCard(ctx, c, card.VerifyDone)
		}()
	}
	return true
}

// rejectContact is 「不是我」 for a first message: the sender is refused
// for the rest of this setup. It reports whether there was one.
func (p *Provider) rejectContact() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.activeContact()
	if c == nil {
		return false
	}
	if p.refused == nil {
		p.refused = map[string]bool{}
	}
	p.refused[c.sender] = true
	out := p.contacts[:0]
	for _, x := range p.contacts {
		if x != c {
			out = append(out, x)
		}
	}
	p.contacts = out
	return true
}

// contactResult is the verification of a first message.
func contactResult(c *contact) setup.Result {
	switch {
	case c.sendErr != nil:
		r := chainResult(contactLabels, 1, setup.Fail, CodeCardSend)
		r.Items[1].Fix, r.Items[1].Detail = cardTrouble(c.sendErr, true), detail(c.sendErr)
		return r
	case !c.sent:
		return chainResult(contactLabels, 1, setup.Waiting, "")
	case !c.phone:
		return chainResult(contactLabels, 2, setup.Waiting, "")
	case c.updErr != nil:
		r := chainResult(contactLabels, 3, setup.Fail, CodeCardUpdate)
		r.Items[3].Fix, r.Items[3].Detail = cardTrouble(c.updErr, false), detail(c.updErr)
		return r
	case !c.done:
		return chainResult(contactLabels, 3, setup.Waiting, "")
	}
	return chainResult(contactLabels, len(contactLabels), setup.Pass, "")
}

// Activated hands the first message to the scheduler once its line is in
// effect.
func (p *Provider) Activated(ctx context.Context, bindingID int64) {
	p.mu.Lock()
	c := p.contactFor(bindingID)
	if c == nil || c.replay {
		p.mu.Unlock()
		return
	}
	c.replay = true
	in := c.in
	p.contacts = nil
	p.mu.Unlock()
	if ok, err := p.ch.Redeliver(ctx, in); err != nil || !ok {
		p.logf("lark setup: the first message did not reach the scheduler (admitted %v): %v", ok, err)
	}
}
