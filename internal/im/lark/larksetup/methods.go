package larksetup

import (
	"context"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/im/lark"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/setup"
	"agentrelay/internal/task"
)

// Candidate is the sender of the one-time code waiting for 「是我」: the
// time, the chat type and the last 6 characters of the open_id (the
// minimal scopes give no name); the App, open_id and chat under 详细信息.
func (p *Provider) Candidate(context.Context) (*setup.Candidate, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.activeContact(); c != nil {
		return p.contactCandidate(c), nil
	}
	return p.candidateLocked(), nil
}

// Bound marks the code used after setup stored the binding and its draft
// line, and sends the welcome text into the bound chat.
func (p *Provider) Bound(ctx context.Context, bindingID int64) error {
	b, _, err := lark.Binding(ctx, p.cfg.DB, bindingID)
	if err != nil {
		return err
	}
	if p.boundContact(ctx, b) {
		return nil // no welcome text: the first message is the first task
	}
	p.mu.Lock()
	if p.code != nil {
		p.code.used = true
	}
	p.cand, p.tried = nil, nil
	p.mu.Unlock()
	name, kind := task.WelcomeWorkspace(ctx, p.cfg.DB, bindingID)
	p.cards.Text(scheduler.Chat{BindingID: b.ID, Channel: lark.ID, ChatID: b.ChatID}, "", card.Welcome(lark.ID, name, kind))
	return nil
}

// Reject voids the candidate and its code (「不是我」); a new code is
// shown.
func (p *Provider) Reject(context.Context) error {
	if p.rejectContact() {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code != nil {
		p.code.used = true
	}
	p.cand, p.tried = nil, nil
	return nil
}

// StartVerify begins the verification of a bound draft: the owner sends
// 「验通 <token>」 from the phone; the formal path (dedup, the identity
// check against the draft binding) answers with the verification card,
// updates it once and waits for the button.
func (p *Provider) StartVerify(ctx context.Context, bindingID int64) (setup.Challenge, error) {
	b, ref, err := lark.Binding(ctx, p.cfg.DB, bindingID)
	if err != nil {
		return setup.Challenge{}, err
	}
	if service, account, ok := lark.ParseSecretRef(ref); ok {
		if sec, err := p.secrets.Get(service, account); err == nil && sec != "" {
			p.ch.Hold(b.AppID, sec)
		}
	}
	p.mu.Lock()
	if p.contactFor(bindingID) != nil {
		p.mu.Unlock()
		return setup.Challenge{}, nil // the first message is the verification
	}
	if !p.armedAt.IsZero() {
		// The page's third screen, after a restart lost the first message:
		// the owner's next message is it.
		if p.recontact == nil {
			p.recontact = map[int64]im.Binding{}
		}
		p.recontact[bindingID] = b
		p.mu.Unlock()
		return setup.Challenge{}, nil
	}
	p.mu.Unlock()
	t := &trial{bindingID: bindingID, binding: b, token: randomCode(4), verifyID: randomID(), seen: map[string]bool{}}
	p.mu.Lock()
	p.trials[bindingID] = t
	p.mu.Unlock()
	return setup.Challenge{Text: verifyWord + " " + t.token, Hint: "从手机发到你和机器人的私聊"}, nil
}

// VerifyStatus is the check function of 「试一下」: the message arrived
// with the bound identity, the card was sent, the card was updated, the
// button's callback arrived.
func (p *Provider) VerifyStatus(_ context.Context, bindingID int64) (setup.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.contactFor(bindingID); c != nil {
		return contactResult(c), nil
	}
	if _, ok := p.recontact[bindingID]; ok {
		return chainResult(contactLabels, 0, setup.Waiting, ""), nil
	}
	return trialResult(p.trials[bindingID]), nil
}

// onMenu notes a bound owner's menu click for the menu step; the event
// goes on to the gate.
func (p *Provider) onMenu(ctx context.Context, in lark.Inbound) bool {
	ev := in.Event
	if ev.Kind != im.EventMenu || ev.SenderID == "" || ev.AppID == "" {
		return false
	}
	var n int
	err := p.cfg.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM binding WHERE channel = ? AND app_id = ? AND owner_user_id = ? AND tenant_id = ?`,
		string(lark.ID), ev.AppID, ev.SenderID, ev.Tenant).Scan(&n)
	if err == nil && n > 0 {
		p.mu.Lock()
		p.menuSeen = p.now()
		p.mu.Unlock()
	}
	return false
}

var _ setup.Reconfigurable = (*Provider)(nil)

// Reconfigure is 「重新配置应用」: the existing-app path with no app yet, so
// 「填写 App ID 和 Secret」 takes the line's app (a new secret) or another
// app. The line keeps its connection (an effective line's app is connected
// without Hold).
func (p *Provider) Reconfigure(context.Context) error {
	p.mu.Lock()
	p.cancelScanLocked()
	old := p.st.AppID
	p.setApp(ModeExisting, "", "", "")
	p.mu.Unlock()
	if old != "" {
		p.ch.Release(old)
	}
	return nil
}

// Entered reports whether credentials were accepted since Reconfigure,
// and whether they are bindingApp's.
func (p *Provider) Entered(bindingApp string) (entered, same bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.st.AppID != "", p.st.AppID != "" && p.st.AppID == bindingApp
}

// Connection is the app's long connection: online, or the reason it is
// not (lark.ConnNoSecret and the other connection codes).
func (p *Provider) Connection(app string) (bool, string) {
	st := p.ch.Status(app)
	return st.Online(), st.Code
}
