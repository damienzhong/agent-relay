package dingtalksetup

import (
	"context"
	"errors"
	"fmt"
	"time"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/setup"
	"agentrelay/internal/task"
)

// Candidate is the sender of the one-time code waiting for 「是我」: the
// time, the chat type and the last 6 characters of the staffId; the app,
// corp, staffId, conversation and robot under 详细信息.
func (p *Provider) Candidate(context.Context) (*setup.Candidate, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.candidateLocked(), nil
}

// Bound marks the code used after setup stored the binding and its draft
// line, and sends the welcome text into the bound chat.
func (p *Provider) Bound(ctx context.Context, bindingID int64) error {
	b, _, err := dingtalk.Binding(ctx, p.cfg.DB, bindingID)
	if err != nil {
		return err
	}
	p.mu.Lock()
	if p.code != nil {
		p.code.used = true
	}
	p.cand, p.tried = nil, nil
	p.mu.Unlock()
	name, kind := task.WelcomeWorkspace(ctx, p.cfg.DB, bindingID)
	p.cards.Text(scheduler.Chat{BindingID: b.ID, Channel: dingtalk.ID, ChatID: b.ChatID}, "", card.Welcome(dingtalk.ID, name, kind))
	return nil
}

// Reject voids the candidate and its code (「不是我」); a new code is
// shown.
func (p *Provider) Reject(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code != nil {
		p.code.used = true
	}
	p.cand, p.tried = nil, nil
	return nil
}

// verifyWord is what older pages put in front of the verification token,
// 「验通 7KQ2」. The page shows the token alone now; both forms are taken.
const verifyWord = "验通"

// Verification failure codes (VerifyStatus items).
const (
	CodeCardSend   = "card_send_failed"
	CodeCardUpdate = "card_update_failed"
	CodeNoTrial    = "no_trial"
)

// verifyTimeout bounds each card step of the verification (the card
// renderer retries until then).
var verifyTimeout = 2 * time.Minute

// trial is the verification of a bound draft (design「验通」).
type trial struct {
	bindingID int64
	binding   im.Binding
	token     string // "7KQ2"
	at        time.Time
	cardID    int64
	sent      bool
	updated   bool
	buttons   bool // the line has a card template: the card has 「收到了」 (cleared when the button card is refused)
	button    bool // its callback arrived
	done      bool // the card says 已验通
	failCode  string
	failErr   error // why, for the page
	seen      map[string]bool
}

func (t *trial) chat() scheduler.Chat {
	return scheduler.Chat{BindingID: t.bindingID, Channel: dingtalk.ID, ChatID: t.binding.ChatID}
}

// StartVerify begins the verification of a bound draft: the owner sends
// 「验通 <token>」 from the phone; the formal path (the dedup key, the
// identity check of im.Check against the draft binding) answers with the
// verification card and updates it once.
func (p *Provider) StartVerify(ctx context.Context, bindingID int64) (setup.Challenge, error) {
	b, ref, err := dingtalk.Binding(ctx, p.cfg.DB, bindingID)
	if err != nil {
		return setup.Challenge{}, err
	}
	if service, account, ok := dingtalk.ParseSecretRef(ref); ok {
		if sec, err := p.secrets.Get(service, account); err == nil && sec != "" {
			p.ch.Hold(dingtalk.ClientOf(b.AppID), sec)
		}
	}
	t := &trial{bindingID: bindingID, binding: b, token: randomCode(4), seen: map[string]bool{}, buttons: p.ch.CardButtons(b.ChatID)}
	p.mu.Lock()
	p.trials[bindingID] = t
	p.mu.Unlock()
	return setup.Challenge{Text: t.token, Hint: "从手机发到你和机器人的单聊"}, nil
}

// VerifyStatus is the check function of 「试一下」: the message arrived
// with the bound identity, the card was sent, the card was updated, and
// on a line with a card template the 「收到了」 button's callback arrived
// (a StandardCard has no button, so it has no fourth item: a line whose
// button card was refused loses it once the fallback card is updated).
func (p *Provider) VerifyStatus(_ context.Context, bindingID int64) (setup.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return trialResult(p.trials[bindingID]), nil
}

// onVerify is the hook of 「试一下」: the verification message of an
// active trial (its token) is taken and, when the identity check passes on
// the formal path (im.Check against the draft binding, the dedup key),
// answered with the verification card, which is then updated once.
func (p *Provider) onVerify(_ context.Context, in dingtalk.Inbound) bool {
	ev := in.Event
	if ev.Kind == im.EventCallback {
		return p.onVerifyButton(ev)
	}
	if ev.Kind != im.EventMessage {
		return false
	}
	token, ok := parseWord(ev.Text, verifyWord)
	if !ok {
		return false
	}
	p.mu.Lock()
	var t *trial
	for _, x := range p.trials {
		if sameCode(x.token, token) {
			t = x
		}
	}
	if t == nil {
		p.mu.Unlock()
		return false
	}
	start := false
	if ev.DedupKey != "" && !t.seen[ev.DedupKey] && im.Check(t.binding, ev) == "" && t.at.IsZero() {
		t.seen[ev.DedupKey] = true
		t.at = p.now()
		start = true
	}
	p.mu.Unlock()
	if start {
		go p.runTrial(t)
	}
	return true
}

// onVerifyButton takes the 「收到了」 callback of a trial's card: the
// bound owner's tap (im.Check against the draft binding) marks the button
// and, once the card was updated, turns it 已验通. Someone else's tap goes
// on to the gate, which drops it.
func (p *Provider) onVerifyButton(ev im.Event) bool {
	if ev.Callback == nil || ev.Callback.Object != im.CallbackVerify {
		return false
	}
	p.mu.Lock()
	var t *trial
	for _, x := range p.trials {
		if x.token == ev.Callback.ID {
			t = x
		}
	}
	if t == nil || !t.buttons || im.Check(t.binding, ev) != "" {
		p.mu.Unlock()
		return false
	}
	first := !t.button
	t.button = true
	ready := t.updated && !t.done
	p.mu.Unlock()
	if first && ready {
		ctx, cancel := context.WithTimeout(p.ctx, verifyTimeout)
		go func() {
			defer cancel()
			p.verifyDone(ctx, t)
		}()
	}
	return true
}

// verifyDone turns the trial's card 已验通.
func (p *Provider) verifyDone(ctx context.Context, t *trial) {
	p.mu.Lock()
	id := t.cardID
	p.mu.Unlock()
	if _, err := p.cards.Verify(ctx, card.VerifyCard{Chat: t.chat(), CardID: id, VerifyID: t.token, State: card.VerifyDone, At: t.at}); err != nil {
		p.logf("dingtalk setup: verification card not marked done yet: %v", err)
	}
	p.mu.Lock()
	t.done = true
	p.mu.Unlock()
}

// runTrial sends the verification card (unless it went out before a
// 「重试」) and updates it once, then shows 已验通 when the button's callback
// came meanwhile.
func (p *Provider) runTrial(t *trial) {
	ctx, cancel := context.WithTimeout(p.ctx, verifyTimeout)
	defer cancel()
	p.mu.Lock()
	id, sent := t.cardID, t.sent
	p.mu.Unlock()
	if !sent {
		d, err := p.cards.Verify(ctx, card.VerifyCard{Chat: t.chat(), VerifyID: t.token, State: card.VerifyReceived, At: t.at})
		p.mu.Lock()
		if err != nil {
			t.failCode, t.failErr = CodeCardSend, err
			p.mu.Unlock()
			p.logf("dingtalk setup: verification card not sent: %v", err)
			return
		}
		t.cardID, t.sent = d.CardID, true
		id = d.CardID
		p.mu.Unlock()
	}
	_, err := p.cards.Verify(ctx, card.VerifyCard{Chat: t.chat(), CardID: id, VerifyID: t.token, State: card.VerifyUpdated, At: t.at})
	p.mu.Lock()
	if err != nil {
		t.failCode, t.failErr = CodeCardUpdate, err
		p.mu.Unlock()
		p.logf("dingtalk setup: verification card not updated: %v", err)
		return
	}
	t.updated = true
	p.mu.Unlock()
	// The button card may have been refused meanwhile (the template or the
	// card permission): the channel then sent a card without a button, and
	// there is no tap to wait for. Ask again now, not at the start.
	buttons := p.ch.CardButtons(t.binding.ChatID)
	p.mu.Lock()
	t.buttons = t.buttons && buttons
	pressed := t.button && !t.done
	p.mu.Unlock()
	if pressed {
		p.verifyDone(ctx, t)
	}
}

var verifyLabels = [][2]string{{"message", "收到你的消息（身份匹配）"}, {"card_sent", "卡片已发出"}, {"card_updated", "卡片已更新"}}

// buttonLabels are verifyLabels with the button of a line with a card
// template.
var buttonLabels = append(append([][2]string{}, verifyLabels...), [2]string{"button", "按钮回调已收到"})

// trialResult is VerifyStatus of t. The caller holds p.mu.
func trialResult(t *trial) setup.Result {
	verifyLabels := verifyLabels
	if t != nil && t.buttons {
		verifyLabels = buttonLabels
	}
	switch {
	case t == nil:
		r := chainResult(verifyLabels, 0, setup.Fail, CodeNoTrial)
		r.Items[0].Fix = &setup.Fix{Title: "验证还没开始", Text: "点「换一条」拿一条新的验通消息，再从手机发出。"}
		return r
	case t.at.IsZero():
		return chainResult(verifyLabels, 0, setup.Waiting, "")
	case t.failCode == CodeCardSend:
		r := chainResult(verifyLabels, 1, setup.Fail, CodeCardSend)
		r.Items[1].Fix = &setup.Fix{Title: "验通卡片没发出去",
			Text: "多半是还没开通机器人发消息的权限，或者权限还在审批。回到「开通权限」这一步，开通后点「重试」。" + why(t.failErr),
			Jump: key(stepPermset), Action: "retry", Button: "重试"}
		r.Items[1].Detail = detail(t.failErr)
		return r
	case !t.sent:
		return chainResult(verifyLabels, 1, setup.Waiting, "")
	case t.failCode == CodeCardUpdate:
		r := chainResult(verifyLabels, 2, setup.Fail, CodeCardUpdate)
		r.Items[2].Fix = &setup.Fix{Title: "卡片没能原地更新",
			Text: why(t.failErr) + "点「重试」再试一次；还是不行，点「复制诊断信息」发给帮你安装的人。", Action: "retry", Button: "重试"}
		r.Items[2].Detail = detail(t.failErr)
		return r
	case !t.updated:
		return chainResult(verifyLabels, 2, setup.Waiting, "")
	case t.buttons && !t.button:
		r := chainResult(verifyLabels, 3, setup.Waiting, "")
		r.Items[3].Detail = "点手机上卡片里的「收到了」；卡片上没有按钮，说明模板没生效，回到「卡片按钮」检查模板 ID 和互动卡片权限"
		return r
	}
	return chainResult(verifyLabels, len(verifyLabels), setup.Pass, "")
}

// RetryVerify is 「重试」 on the third screen: the verification card is
// sent or updated again.
func (p *Provider) RetryVerify(_ context.Context, bindingID int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.trials[bindingID]
	if t == nil || t.failCode == "" || t.at.IsZero() {
		return nil
	}
	if t.failCode == CodeCardSend {
		t.sent, t.cardID = false, 0
	}
	t.failCode, t.failErr = "", nil
	go p.runTrial(t)
	return nil
}

// why is a card failure's reason in everyday words, "" when there is
// nothing more to say than the title.
func why(err error) string {
	var de *dingtalk.Error
	switch {
	case errors.As(err, &de) && de.Err != nil:
		return "这台 Mac 连不上钉钉，检查网络、代理或 VPN。"
	case errors.As(err, &de) && de.Code != "":
		return fmt.Sprintf("钉钉拒绝了（错误码 %s）。", de.Code)
	case errors.Is(err, context.DeadlineExceeded):
		return "试了两分钟都没成功，多半是这台 Mac 连钉钉太慢或连不上。"
	}
	return ""
}

// detail is err for 「复制诊断信息」.
func detail(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
