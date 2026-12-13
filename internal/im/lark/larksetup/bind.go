package larksetup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"math/big"
	"strings"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/im/lark"
	"agentrelay/internal/setup"
)

// codeLife is how long a one-time code works (design「绑定」: 10 分钟内).
const codeLife = 10 * time.Minute

// codeWord is what older pages put in front of the one-time code, 「验证
// 4M8D-R2」. The page shows the code alone now, and a message with either
// form is taken.
const codeWord = "验证"

// Reasons a message with the code is not a binding candidate (Item.Code
// of the binding step).
const (
	CodeExpired     = "code_expired" // sent after the 10 minutes
	CodeUsed        = "code_used"    // the code already bound someone, was refused, or another message took it first
	CodeOtherApp    = "other_app"    // sent to another app's bot
	CodeFromBot     = "from_bot"     // not sent by a user
	CodeNotP2P      = "not_p2p"      // sent in a group, not the private chat
	CodeOtherTenant = "other_tenant" // the sender belongs to another tenant than the app
	CodeOtherSender = "other_sender" // the scan path: not the person who scanned
	CodeMalformed   = "malformed"    // the event lacks the chat or sender
)

// alphabet of codes: no 0, O, 1, I or L.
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

// challenge is a one-time code for the app being configured.
type challenge struct {
	code    string // "4M8D-R2"
	app     string
	expires time.Time
	used    bool
}

// candidate is the sender of a valid code, waiting for 「是我」.
type candidate struct {
	at       time.Time
	app      string
	tenant   string
	openID   string
	chatID   string
	scanner  string // the scan path's open_id it was compared with; "" when none came
	dedupKey string
}

// attempt is the latest message with a current or recent code that did
// not become a candidate, for the check's items.
type attempt struct {
	at     time.Time
	reason string
}

// normalize trims a message for matching a code: spaces (also full
// width), trailing full stops and exclamation marks.
func normalize(text string) string {
	t := strings.TrimSpace(strings.ReplaceAll(text, "\u3000", " "))
	return strings.TrimRight(t, "。.！! ")
}

// parseWord returns the code in text: the message itself ("4m8d-r2" →
// "4M8D-R2"), or what follows word (「验证 4M8D-R2」, the form older pages
// showed), spaces removed and upper-cased. Text that cannot be a code (a
// character outside the code alphabet, or longer than 16) is not one.
func parseWord(text, word string) (string, bool) {
	t := strings.TrimSpace(strings.TrimPrefix(normalize(text), word))
	rest := strings.ToUpper(strings.Join(strings.Fields(t), ""))
	if rest == "" || len(rest) > 16 || strings.Trim(rest, alphabet+"-") != "" {
		return "", false
	}
	return rest, true
}

func sameCode(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// codeFor returns the current challenge for the app, made anew when there
// is none, it expired or was used. The caller holds p.mu.
func (p *Provider) codeFor(app string) *challenge {
	now := p.now()
	c := p.code
	if c == nil || c.used || c.app != app || !now.Before(c.expires) {
		if c != nil && c.app == app {
			p.prevCode = c
		}
		c = &challenge{code: randomCode(4) + "-" + randomCode(2), app: app, expires: now.Add(codeLife)}
		p.code = c
		p.voided = p.prevCode != nil && p.prevCode.used
	}
	return c
}

// onCode is the hook of the binding step: a message whose text is the
// current (or the previous) code is taken, whatever its outcome, and
// either becomes the binding candidate or records why not. Other messages
// go on to the gate.
func (p *Provider) onCode(_ context.Context, in lark.Inbound) bool {
	ev := in.Event
	if ev.Kind != im.EventMessage {
		return false
	}
	code, ok := parseWord(ev.Text, codeWord)
	if !ok {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var ch *challenge
	for _, c := range []*challenge{p.code, p.prevCode} {
		if c != nil && sameCode(c.code, code) {
			ch = c
			break
		}
	}
	if ch == nil {
		return false
	}
	if ev.DedupKey != "" && p.cand != nil && p.cand.dedupKey == ev.DedupKey {
		return true // the platform delivered it again
	}
	now := p.now()
	reason := ""
	switch {
	case ch.used:
		reason = CodeUsed
	case ch != p.code || !now.Before(ch.expires):
		reason = CodeExpired // replaced after its 10 minutes, or just past them
	case p.cand != nil:
		reason = CodeUsed // another message took it first
	case ev.AppID != p.st.AppID || ev.AppID == "":
		reason = CodeOtherApp
	case in.FromBot || ev.SenderID == "":
		reason = CodeFromBot
	case ev.ChatType != im.ChatDirect:
		reason = CodeNotP2P
	case in.External || ev.Tenant == "" || ev.Tenant != in.AppTenant:
		reason = CodeOtherTenant
	case ev.ChatID == "":
		reason = CodeMalformed
	case p.st.mode() == ModeScan && p.st.Scanner != "" && ev.SenderID != p.st.Scanner:
		reason = CodeOtherSender
	}
	if reason != "" {
		p.tried = &attempt{at: now, reason: reason}
		return true
	}
	p.cand = &candidate{at: now, app: ev.AppID, tenant: ev.Tenant, openID: ev.SenderID, chatID: ev.ChatID,
		scanner: p.scannerFor(), dedupKey: ev.DedupKey}
	p.tried = nil
	return true
}

// scannerFor is the open_id the candidate was compared with.
func (p *Provider) scannerFor() string {
	if p.st.mode() == ModeScan {
		return p.st.Scanner
	}
	return ""
}

func last6(s string) string {
	if len(s) <= 6 {
		return s
	}
	return s[len(s)-6:]
}

// checkBind is the check function of the binding step.
func (p *Provider) checkBind() setup.Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	labels := [][2]string{{"message", "收到验证码"}, {"code", "验证码有效、没用过"}, {"chat", "是你和机器人的私聊"}}
	scanPath := p.st.mode() == ModeScan
	if scanPath {
		labels = append(labels, [2]string{"sender", "发送人就是刚才扫码的人"})
	}
	if p.st.AppID == "" {
		r := chainResult(labels, 0, setup.Fail, CodeNoApp)
		r.Items[0].Fix = &setup.Fix{Title: "还没有机器人", Text: "先完成前面的步骤，建好机器人。", Jump: p.firstStepKey()}
		return r
	}
	p.codeFor(p.st.AppID)
	if c := p.cand; c != nil {
		r := chainResult(labels, len(labels), setup.Pass, "")
		if scanPath && c.scanner == "" {
			r.Items[len(r.Items)-1].Status = setup.Recorded
			r.Items[len(r.Items)-1].Detail = "扫码时没有返回可比较的 open_id，只用验证码和「是我」确认"
		}
		return r
	}
	t := p.tried
	if t == nil {
		r := chainResult(labels, 0, setup.Waiting, "")
		return r
	}
	switch t.reason {
	case CodeExpired, CodeUsed:
		r := chainResult(labels, 1, setup.Fail, t.reason)
		text := "验证码 10 分钟内有效，页面上已经换了一个新的，发新的那一串。"
		if t.reason == CodeUsed {
			text = "这串验证码已经用过或作废了，发页面上现在显示的那一串。"
		}
		r.Items[1].Fix = &setup.Fix{Title: "验证码不能用", Text: text}
		return r
	case CodeOtherSender:
		r := chainResult(labels, 3, setup.Fail, t.reason)
		r.Items[3].Fix = &setup.Fix{Title: "发验证码的账号和扫码的账号不一样",
			Text: "请用刚才扫码的 Lark 账号发。确实换了账号的话，回到「扫码创建机器人」重新扫码。", Jump: key(stepScan)}
		return r
	}
	r := chainResult(labels, 2, setup.Fail, t.reason)
	fix := &setup.Fix{Title: "不是你和机器人的私聊", Text: "在手机 Lark 里打开和机器人的私聊（不是群），再发一次。"}
	switch t.reason {
	case CodeOtherApp:
		fix = &setup.Fix{Title: "发给了另一个机器人", Text: "这串验证码要发给刚才建好的机器人：在手机 Lark 里搜它的名字，打开私聊再发。"}
	case CodeOtherTenant:
		fix = &setup.Fix{Title: "发送人不在这个应用的租户里", Text: "请用这个应用所在企业（租户）的 Lark 账号发。"}
	case CodeFromBot:
		fix = &setup.Fix{Title: "不是本人发的", Text: "请自己从手机上发这串验证码。"}
	}
	r.Items[2].Fix = fix
	return r
}

// candidateLocked is setup's binding candidate. The caller holds p.mu.
func (p *Provider) candidateLocked() *setup.Candidate {
	c := p.cand
	if c == nil {
		return nil
	}
	summary := fmt.Sprintf("%s 收到验证码 · 会话类型：私聊（p2p）· 发送人 open_id 末 6 位：%s", c.at.In(p.loc).Format("15:04:05"), last6(c.openID))
	details := fmt.Sprintf("App ID：%s\n租户：%s\nopen_id：%s\n私聊 ID：%s", c.app, c.tenant, c.openID, c.chatID)
	if p.st.mode() == ModeScan {
		if c.scanner != "" {
			details += "\n扫码人核对：发送人就是扫码的人"
		} else {
			details += "\n扫码人核对：扫码时没有返回可比较的 open_id，只用验证码和「是我」确认"
		}
	}
	return &setup.Candidate{Summary: summary, Details: details, Binding: setup.BindingRecord{Platform: lark.Platform, AppID: c.app,
		KeychainRef: lark.SecretRef(c.app), TenantID: c.tenant, OwnerUserID: c.openID, OwnerChatID: c.chatID}}
}

// chainResult builds a check result from (id, label) pairs: the items
// before upTo pass, the one at upTo gets st and code, the rest are todo.
func chainResult(labels [][2]string, upTo int, st setup.Status, code string) setup.Result {
	out := make([]setup.Item, len(labels))
	for i, l := range labels {
		out[i] = setup.Item{ID: l[0], Label: l[1], Status: setup.Todo}
		switch {
		case i < upTo:
			out[i].Status = setup.Pass
		case i == upTo:
			out[i].Status, out[i].Code = st, code
		}
	}
	return setup.Result{Items: out}
}
