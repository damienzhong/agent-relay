package larksetup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/im/lark"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/setup"
)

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

// buttonWait is how long a verification button's callback waits for its
// card update before it is answered.
var buttonWait = 1800 * time.Millisecond

// trial is the verification of a bound draft (design「验通」).
type trial struct {
	bindingID int64
	binding   im.Binding
	token     string // "7KQ2"
	verifyID  string // the button's verify_id
	at        time.Time
	cardID    int64
	sent      bool
	updated   bool
	button    bool // the owner's tap on 「收到了」 arrived
	done      bool // the card shows 已验通
	failCode  string
	seen      map[string]bool
}

func randomID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func (t *trial) chat() scheduler.Chat {
	return scheduler.Chat{BindingID: t.bindingID, Channel: lark.ID, ChatID: t.binding.ChatID}
}

// onVerify is the hook of 「试一下」: the verification message of an
// active trial (its token) is taken and, when the identity check passes
// on the formal path (im.Check against the draft binding), answered with
// the verification card, which is then updated once; the card's button
// from the bound owner marks the callback and turns the card 「已验通」.
func (p *Provider) onVerify(ctx context.Context, in lark.Inbound) bool {
	ev := in.Event
	switch ev.Kind {
	case im.EventMessage:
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
	case im.EventCallback:
		if ev.Callback == nil || ev.Callback.Object != im.CallbackVerify {
			return false
		}
		p.mu.Lock()
		var t *trial
		for _, x := range p.trials {
			if x.verifyID == ev.Callback.ID {
				t = x
			}
		}
		if t == nil || im.Check(t.binding, ev) != "" {
			p.mu.Unlock()
			return false // the gate answers: someone else, or no trial
		}
		first := !t.button
		t.button = true
		ready := t.updated && !t.done
		p.mu.Unlock()
		if first && ready {
			wctx, cancel := context.WithTimeout(ctx, buttonWait)
			p.verifyDone(wctx, t)
			cancel()
		}
		return true
	}
	return false
}

// runTrial sends the verification card and updates it once, then shows
// 已验通 when the button's callback came meanwhile.
func (p *Provider) runTrial(t *trial) {
	ctx, cancel := context.WithTimeout(p.ctx, verifyTimeout)
	defer cancel()
	d, err := p.cards.Verify(ctx, card.VerifyCard{Chat: t.chat(), VerifyID: t.verifyID, State: card.VerifyReceived, At: t.at})
	p.mu.Lock()
	if err != nil {
		t.failCode = CodeCardSend
		p.mu.Unlock()
		p.logf("lark setup: verification card not sent: %v", err)
		return
	}
	t.cardID, t.sent = d.CardID, true
	p.mu.Unlock()
	_, err = p.cards.Verify(ctx, card.VerifyCard{Chat: t.chat(), CardID: d.CardID, VerifyID: t.verifyID, State: card.VerifyUpdated, At: t.at})
	p.mu.Lock()
	if err != nil {
		t.failCode = CodeCardUpdate
		p.mu.Unlock()
		p.logf("lark setup: verification card not updated: %v", err)
		return
	}
	t.updated = true
	pressed := t.button && !t.done
	p.mu.Unlock()
	if pressed {
		p.verifyDone(ctx, t)
	}
}

// verifyDone turns the card 「已验通」.
func (p *Provider) verifyDone(ctx context.Context, t *trial) {
	p.mu.Lock()
	id := t.cardID
	p.mu.Unlock()
	if _, err := p.cards.Verify(ctx, card.VerifyCard{Chat: t.chat(), CardID: id, VerifyID: t.verifyID, State: card.VerifyDone, At: t.at}); err != nil {
		p.logf("lark setup: verification card not marked done yet: %v", err)
	}
	p.mu.Lock()
	t.done = true
	p.mu.Unlock()
}

var verifyLabels = [][2]string{{"message", "收到你的消息（身份匹配）"}, {"card_sent", "卡片已发出"}, {"card_updated", "卡片已更新"},
	{"button", "按钮回调已收到"}}

// trialResult is VerifyStatus of t. The caller holds p.mu.
func trialResult(t *trial) setup.Result {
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
			Text: "检查应用已开通 im:message:send_as_bot、版本已发布，然后点「换一条」重新验证。"}
		return r
	case !t.sent:
		return chainResult(verifyLabels, 1, setup.Waiting, "")
	case t.failCode == CodeCardUpdate:
		r := chainResult(verifyLabels, 2, setup.Fail, CodeCardUpdate)
		r.Items[2].Fix = &setup.Fix{Title: "卡片没能原地更新", Text: "AgentRelay 会接着重试；还是不行，点「换一条」重新验证，或复制诊断信息。"}
		return r
	case !t.updated:
		return chainResult(verifyLabels, 2, setup.Waiting, "")
	case !t.button:
		return chainResult(verifyLabels, 3, setup.Waiting, "")
	}
	return chainResult(verifyLabels, len(verifyLabels), setup.Pass, "")
}
