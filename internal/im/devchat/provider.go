package devchat

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/setup"
	"agentrelay/internal/task"
)

// Words of the setup messages, as on the real channels.
const (
	codeWord   = "验证" // 「验证 4M8D-R2」: what older pages put in front of the one-time code
	verifyWord = "验通" // 「验通 7KQ2」: the same for the verification token
	codeLife   = 10 * time.Minute
)

// Step IDs (setup keys "<channel>/<step>").
const (
	StepChat = "dc-chat"
	StepCode = "dc-code"
)

// Codes of the binding check.
const (
	CodeExpired     = "code_expired"
	CodeUsed        = "code_used"
	CodeOtherSender = "other_sender" // not the simulated owner
	CodeNotP2P      = "not_p2p"
)

// Provider is one style's part of the setup page: an explanation step,
// the one-time code binding and the verification. Safe for concurrent use.
type Provider struct {
	s  *Server
	id Identity

	mu     sync.Mutex
	code   *challenge
	cand   *candidate
	tried  string // why the last message with the code did not count
	trials map[int64]*trial
}

type challenge struct {
	code    string
	expires time.Time
	used    bool
}

type candidate struct {
	at       time.Time
	sender   string
	chat     string
	dedupKey string
}

type trial struct {
	bindingID int64
	binding   im.Binding
	token     string
	verifyID  string
	at        time.Time
	cardID    int64
	sent      bool
	updated   bool
	button    bool
	done      bool
	failCode  string
}

const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func randomCode(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		k, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(err)
		}
		b.WriteByte(alphabet[k.Int64()])
	}
	return b.String()
}

func randomHex() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// parseWord returns the code in text: the message itself, or what follows
// word (the form older pages showed), spaces removed, upper-cased. Text with
// a character outside the code alphabet is not a code.
func parseWord(text, word string) (string, bool) {
	t := strings.TrimSpace(strings.TrimPrefix(strings.TrimRight(strings.TrimSpace(text), "。.！! "), word))
	rest := strings.ToUpper(strings.Join(strings.Fields(t), ""))
	return rest, rest != "" && len(rest) <= 16 && strings.Trim(rest, alphabet+"-") == ""
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// ID implements setup.ChannelProvider.
func (p *Provider) ID() string { return string(p.id.Channel) }

// Choice implements setup.ChannelProvider.
func (p *Provider) Choice() setup.Choice {
	name, desc := "模拟 Lark", "本机模拟渠道，Lark 式卡片（有按钮）。只在 serve --foreground --dev 时出现。"
	if !p.id.Buttons {
		name, desc = "模拟钉钉", "本机模拟渠道，钉钉式卡片（没有按钮，长按回复和 #n）。只在 serve --foreground --dev 时出现。"
	}
	return setup.Choice{Title: name, Desc: desc, Icon: "D", Color: string(p.id.Channel), Tags: []string{"开发", "不出本机"}}
}

// codeFor returns the current code, made anew when there is none, it
// expired or was used. The caller holds p.mu.
func (p *Provider) codeFor() *challenge {
	now := p.s.now()
	if p.code == nil || p.code.used || !now.Before(p.code.expires) {
		p.code = &challenge{code: randomCode(4) + "-" + randomCode(2), expires: now.Add(codeLife)}
	}
	return p.code
}

// Steps implements setup.ChannelProvider.
func (p *Provider) Steps(context.Context) ([]setup.ChannelStep, error) {
	p.mu.Lock()
	code := p.codeFor().code
	p.mu.Unlock()
	api := p.s.URL()
	send := `POST ` + api + `/api/send {"channel":"` + string(p.id.Channel) + `","text":"` + code + `"}`
	return []setup.ChannelStep{
		{Step: setup.Step{ID: StepChat, Title: "本机模拟渠道", Heading: "用本机模拟渠道扮演手机",
			Why:   "这是开发用的模拟渠道：本机 HTTP 接口 `" + api + "` 扮演你和聊天工具，消息不出这台 Mac。",
			How:   []string{"用 `" + api + "/api/send` 以本人身份发私聊", "用 `" + api + "/api/messages` 看机器人发出的消息和卡片"},
			Check: "检查一下"}, Done: true},
		{Step: setup.Step{ID: StepCode, Title: "发验证码", Heading: "从模拟渠道发验证码",
			Why: "和真实渠道一样用一次性验证码确认本人，验证码 10 分钟内有效、只用一次。", Widget: setup.WidgetBind,
			Check: "我已发送，检查一下", Wait: "等你从模拟渠道发验证码…", Pend: "还没收到验证码"},
			Data: map[string]string{"code": code, "hint": send}},
	}, nil
}

var codeLabels = [][2]string{{"message", "收到验证码"}, {"code", "验证码有效、没用过"}, {"sender", "是模拟的本人发的私聊"}}

// Check implements setup.ChannelProvider.
func (p *Provider) Check(_ context.Context, step string) (setup.Result, error) {
	switch step {
	case StepChat:
		return setup.Result{Items: []setup.Item{{ID: "api", Label: "模拟渠道的接口在运行", Status: setup.Pass, Detail: p.s.URL()}}}, nil
	case StepCode:
		p.mu.Lock()
		defer p.mu.Unlock()
		p.codeFor()
		switch {
		case p.cand != nil:
			return chain(codeLabels, len(codeLabels), setup.Pass, ""), nil
		case p.tried != "":
			at := 1
			if p.tried == CodeOtherSender || p.tried == CodeNotP2P {
				at = 2
			}
			r := chain(codeLabels, at, setup.Fail, p.tried)
			r.Items[at].Fix = &setup.Fix{Title: "这条验证码没有算数", Text: "用页面上现在的验证码，以本人身份从私聊再发一次。"}
			return r, nil
		}
		return chain(codeLabels, 0, setup.Waiting, ""), nil
	}
	return setup.Result{}, setup.ErrUnknownStep
}

// chain is items labels: the ones before at passed, at has status st and
// code, the rest wait.
func chain(labels [][2]string, at int, st setup.Status, code string) setup.Result {
	var r setup.Result
	for i, l := range labels {
		it := setup.Item{ID: l[0], Label: l[1], Status: setup.Waiting}
		switch {
		case i < at:
			it.Status = setup.Pass
		case i == at:
			it.Status, it.Code = st, code
		}
		r.Items = append(r.Items, it)
	}
	return r
}

// Submit implements setup.ChannelProvider: devchat has no form.
func (p *Provider) Submit(context.Context, string, map[string]string, map[string]string) (setup.Result, error) {
	return setup.Result{}, setup.ErrUnknownStep
}

// Act implements setup.ChannelProvider: devchat has no extra buttons.
func (p *Provider) Act(context.Context, string, string) error { return setup.ErrUnknownStep }

// Candidate implements setup.ChannelProvider.
func (p *Provider) Candidate(context.Context) (*setup.Candidate, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.cand
	if c == nil {
		return nil, nil
	}
	return &setup.Candidate{
		Summary: c.at.Format("15:04") + " 收到单聊消息，发送人末 6 位 " + last6(c.sender),
		Details: "模拟渠道 " + string(p.id.Channel) + "，App " + p.id.AppID + "，私聊 " + c.chat,
		Binding: setup.BindingRecord{Platform: Platform, AppID: p.id.AppID, KeychainRef: "agentrelay.devchat/" + string(p.id.Channel),
			TenantID: p.id.Tenant, OwnerUserID: c.sender, OwnerChatID: c.chat},
	}, nil
}

func last6(s string) string {
	if len(s) <= 6 {
		return s
	}
	return s[len(s)-6:]
}

// Bound implements setup.ChannelProvider: the code is used up and the
// owner gets the welcome text (card.Welcome).
func (p *Provider) Bound(ctx context.Context, bindingID int64) error {
	p.mu.Lock()
	if p.code != nil {
		p.code.used = true
	}
	p.cand, p.tried = nil, ""
	p.mu.Unlock()
	name, kind := task.WelcomeWorkspace(ctx, p.s.cfg.DB, bindingID)
	var chat string
	if err := p.s.cfg.DB.QueryRowContext(ctx, `SELECT owner_chat_id FROM binding WHERE id=?`, bindingID).Scan(&chat); err != nil {
		return err
	}
	if c := p.s.cardsOf(); c != nil {
		c.Text(scheduler.Chat{BindingID: bindingID, Channel: p.id.Channel, ChatID: chat}, "", card.Welcome(p.id.Channel, name, kind))
	}
	return nil
}

// Reject implements setup.ChannelProvider.
func (p *Provider) Reject(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.code != nil {
		p.code.used = true
	}
	p.cand = nil
	return nil
}

// StartVerify implements setup.ChannelProvider.
func (p *Provider) StartVerify(ctx context.Context, bindingID int64) (setup.Challenge, error) {
	b := im.Binding{ID: bindingID, Channel: p.id.Channel}
	var channel string
	err := p.s.cfg.DB.QueryRowContext(ctx, `SELECT channel, app_id, tenant_id, owner_user_id, owner_chat_id FROM binding WHERE id=?`, bindingID).
		Scan(&channel, &b.AppID, &b.Tenant, &b.OwnerID, &b.ChatID)
	if err != nil {
		return setup.Challenge{}, err
	}
	if channel != string(p.id.Channel) {
		return setup.Challenge{}, errors.New("devchat: the binding is another channel's")
	}
	t := &trial{bindingID: bindingID, binding: b, token: randomCode(4), verifyID: randomHex()}
	p.mu.Lock()
	p.trials[bindingID] = t
	p.mu.Unlock()
	return setup.Challenge{Text: t.token,
		Hint: `用模拟渠道发出：POST ` + p.s.URL() + `/api/send {"channel":"` + string(p.id.Channel) + `","text":"` + t.token + `"}`}, nil
}

func (p *Provider) verifyLabels() [][2]string {
	l := [][2]string{{"message", "收到你的消息（身份匹配）"}, {"card_sent", "卡片已发出"}, {"card_updated", "卡片已更新"}}
	if p.id.Buttons {
		l = append(l, [2]string{"button", "按钮回调已收到"})
	}
	return l
}

// VerifyStatus implements setup.ChannelProvider.
func (p *Provider) VerifyStatus(_ context.Context, bindingID int64) (setup.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.verifyLabels()
	t := p.trials[bindingID]
	switch {
	case t == nil:
		return chain(l, 0, setup.Fail, "no_trial"), nil
	case t.at.IsZero():
		return chain(l, 0, setup.Waiting, ""), nil
	case t.failCode == "card_send_failed":
		return chain(l, 1, setup.Fail, t.failCode), nil
	case !t.sent:
		return chain(l, 1, setup.Waiting, ""), nil
	case t.failCode == "card_update_failed":
		return chain(l, 2, setup.Fail, t.failCode), nil
	case !t.updated:
		return chain(l, 2, setup.Waiting, ""), nil
	case p.id.Buttons && !t.button:
		return chain(l, 3, setup.Waiting, ""), nil
	}
	return chain(l, len(l), setup.Pass, ""), nil
}

// take is the setup hook in front of the gate: a message with the current
// code becomes the binding candidate (or records why not), a verification
// message of a trial starts it, and the verification card's button marks
// it. Taken events never reach the scheduler.
func (p *Provider) take(ctx context.Context, ev im.Event) bool {
	switch ev.Kind {
	case im.EventMessage:
		// The code and the token are told apart by value now, not by the word in
		// front of them: a message that is not the code may be the token.
		if code, ok := parseWord(ev.Text, codeWord); ok && p.takeCode(ev, code) {
			return true
		}
		if token, ok := parseWord(ev.Text, verifyWord); ok {
			return p.takeVerify(ev, token)
		}
	case im.EventCallback:
		if ev.Callback != nil && ev.Callback.Object == im.CallbackVerify {
			return p.takeButton(ctx, ev)
		}
	}
	return false
}

func (p *Provider) takeCode(ev im.Event, code string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.code
	if c == nil || !same(c.code, code) {
		return false
	}
	switch {
	case c.used || p.cand != nil:
		p.tried = CodeUsed
	case !p.s.now().Before(c.expires):
		p.tried = CodeExpired
	case ev.SenderID != p.id.OwnerID:
		p.tried = CodeOtherSender
	case ev.ChatType != im.ChatDirect:
		p.tried = CodeNotP2P
	default:
		p.cand, p.tried = &candidate{at: p.s.now(), sender: ev.SenderID, chat: ev.ChatID, dedupKey: ev.DedupKey}, ""
	}
	return true
}

func (p *Provider) takeVerify(ev im.Event, token string) bool {
	p.mu.Lock()
	var t *trial
	for _, x := range p.trials {
		if same(x.token, token) {
			t = x
		}
	}
	if t == nil {
		p.mu.Unlock()
		return false
	}
	start := t.at.IsZero() && im.Check(t.binding, ev) == ""
	if start {
		t.at = p.s.now()
	}
	p.mu.Unlock()
	if start {
		go p.runTrial(t)
	}
	return true
}

func (p *Provider) takeButton(ctx context.Context, ev im.Event) bool {
	p.mu.Lock()
	var t *trial
	for _, x := range p.trials {
		if x.verifyID == ev.Callback.ID {
			t = x
		}
	}
	if t == nil || im.Check(t.binding, ev) != "" {
		p.mu.Unlock()
		return false
	}
	first := !t.button
	t.button = true
	ready := t.updated && !t.done
	p.mu.Unlock()
	if first && ready {
		wctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		p.verifyDone(wctx, t)
		cancel()
	}
	return true
}

func (t *trial) chat() scheduler.Chat {
	return scheduler.Chat{BindingID: t.bindingID, Channel: t.binding.Channel, ChatID: t.binding.ChatID}
}

// runTrial sends the verification card and updates it once (on the
// Lark style the button then turns it 已验通).
func (p *Provider) runTrial(t *trial) {
	c := p.s.cardsOf()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if c == nil {
		p.mu.Lock()
		t.failCode = "card_send_failed"
		p.mu.Unlock()
		return
	}
	d, err := c.Verify(ctx, card.VerifyCard{Chat: t.chat(), VerifyID: t.verifyID, State: card.VerifyReceived, At: t.at})
	p.mu.Lock()
	if err != nil {
		t.failCode = "card_send_failed"
		p.mu.Unlock()
		p.s.logf("devchat %s: verification card not sent: %v", p.id.Channel, err)
		return
	}
	t.cardID, t.sent = d.CardID, true
	p.mu.Unlock()
	_, err = c.Verify(ctx, card.VerifyCard{Chat: t.chat(), CardID: d.CardID, VerifyID: t.verifyID, State: card.VerifyUpdated, At: t.at})
	p.mu.Lock()
	if err != nil {
		t.failCode = "card_update_failed"
		p.mu.Unlock()
		p.s.logf("devchat %s: verification card not updated: %v", p.id.Channel, err)
		return
	}
	t.updated = true
	pressed := t.button && !t.done
	p.mu.Unlock()
	if pressed {
		p.verifyDone(ctx, t)
	}
}

func (p *Provider) verifyDone(ctx context.Context, t *trial) {
	c := p.s.cardsOf()
	p.mu.Lock()
	id := t.cardID
	p.mu.Unlock()
	if c != nil {
		if _, err := c.Verify(ctx, card.VerifyCard{Chat: t.chat(), CardID: id, VerifyID: t.verifyID, State: card.VerifyDone, At: t.at}); err != nil {
			p.s.logf("devchat %s: verification card not marked done yet: %v", p.id.Channel, err)
		}
	}
	p.mu.Lock()
	t.done = true
	p.mu.Unlock()
}

// state is what the API shows of the provider.
type state struct {
	Code      string `json:"code,omitempty"`      // the current one-time code message
	Candidate bool   `json:"candidate,omitempty"` // a code arrived and waits for 「是我」
	Tried     string `json:"tried,omitempty"`
	Verify    string `json:"verify,omitempty"` // the latest verification message
}

func (p *Provider) state() state {
	p.mu.Lock()
	defer p.mu.Unlock()
	var st state
	st.Code = p.codeFor().code
	st.Candidate, st.Tried = p.cand != nil, p.tried
	var latest int64
	for id, t := range p.trials {
		if id > latest {
			latest, st.Verify = id, t.token
		}
	}
	return st
}
