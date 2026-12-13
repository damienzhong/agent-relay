package dingtalksetup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"math/big"
	"strings"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/setup"
)

// codeLife is how long a one-time code works (owner.go and design「绑定」:
// 10 分钟内).
const codeLife = 10 * time.Minute

// codeWord is what older pages put in front of the one-time code, 「验证
// 4M8D-R2」. The page shows the code alone now, and a message with either
// form is taken.
const codeWord = "验证"

// Reasons a message with the code is not a binding candidate (Item.Code
// of the binding step).
const (
	CodeExpired   = "code_expired"                    // sent after the 10 minutes
	CodeUsed      = "code_used"                       // the code already bound someone, was refused, or another message took it first
	CodeOtherApp  = "other_app"                       // sent to another app's robot (another connection or robotCode)
	CodeNotDirect = "not_single_chat"                 // sent in a group, not the private chat
	CodeNoStaff   = "no_staff_id"                     // no senderStaffId: the app has no published version yet
	CodeMalformed = "malformed"                       // the message lacks the corp, the robot or the conversation
	CodeNoMessage = "no_message"                      // a code expired and no message with it came at all
	alphabet      = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // no 0, O, 1, I or L
)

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
	app     string // Client ID
	expires time.Time
	used    bool
	tried   bool // a message with it came
}

// candidate is the sender of a valid code, waiting for 「是我」.
type candidate struct {
	at       time.Time
	client   string // Client ID
	bot      string // chatbotUserId
	corp     string // senderCorpId
	staff    string // senderStaffId
	chat     string // conversationId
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
			p.unseen = !c.used && !c.tried && p.cand == nil && p.tried == nil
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
func (p *Provider) onCode(_ context.Context, in dingtalk.Inbound) bool {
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
	ch.tried = true
	p.unseen = false
	now := p.now()
	reason := ""
	switch {
	case ch.used:
		reason = CodeUsed
	case ch != p.code || !now.Before(ch.expires):
		reason = CodeExpired // replaced after its 10 minutes, or just past them
	case p.cand != nil:
		reason = CodeUsed // another message took it first
	case in.ClientID == "" || in.ClientID != p.st.AppID || in.RobotCode != "" && in.RobotCode != in.ClientID:
		reason = CodeOtherApp
	case ev.ChatType != im.ChatDirect:
		reason = CodeNotDirect
	case ev.SenderID == "":
		reason = CodeNoStaff
	case ev.Tenant == "" || in.ChatbotUserID == "" || ev.ChatID == "" || ev.DedupKey == "":
		reason = CodeMalformed
	}
	if reason != "" {
		p.tried = &attempt{at: now, reason: reason}
		return true
	}
	p.cand = &candidate{at: now, client: in.ClientID, bot: in.ChatbotUserID, corp: ev.Tenant, staff: ev.SenderID, chat: ev.ChatID,
		dedupKey: ev.DedupKey}
	p.tried = nil
	return true
}

func last6(s string) string {
	r := []rune(s)
	if len(r) <= 6 {
		return s
	}
	return string(r[len(r)-6:])
}

var bindLabels = [][2]string{{"message", "收到验证码"}, {"code", "验证码有效、没用过"}, {"chat", "是你和机器人的单聊"},
	{"staff", "消息里有员工 ID（说明已发布）"}}

// checkBind is the check function of the binding step.
func (p *Provider) checkBind() setup.Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.st.AppID == "" {
		r := chainResult(bindLabels, 0, setup.Fail, CodeNoApp)
		r.Items[0].Fix = &setup.Fix{Title: "还没有应用", Text: "先完成前面的步骤，贴好 Client ID 和 Client Secret。", Jump: key(stepCred)}
		return r
	}
	p.codeFor(p.st.AppID)
	if p.cand != nil {
		return chainResult(bindLabels, len(bindLabels), setup.Pass, "")
	}
	t := p.tried
	if t == nil {
		if p.unseen {
			r := chainResult(bindLabels, 0, setup.Fail, CodeNoMessage)
			r.Items[0].Fix = &setup.Fix{Title: "搜不到机器人？",
				Text: "10 分钟内没收到验证码。一般是还没发布，或者可见范围不包含你。检查「发布」这一步，再发页面上新的验证码。", Jump: key(stepPub)}
			return r
		}
		return chainResult(bindLabels, 0, setup.Waiting, "")
	}
	switch t.reason {
	case CodeExpired, CodeUsed:
		r := chainResult(bindLabels, 1, setup.Fail, t.reason)
		text := "验证码 10 分钟内有效，页面上已经换了一个新的，发新的那一串。"
		if t.reason == CodeUsed {
			text = "这串验证码已经用过或作废了，发页面上现在显示的那一串。"
		}
		r.Items[1].Fix = &setup.Fix{Title: "验证码不能用", Text: text}
		return r
	case CodeNotDirect:
		r := chainResult(bindLabels, 2, setup.Fail, t.reason)
		r.Items[2].Fix = &setup.Fix{Title: "不是你和机器人的单聊", Text: "在手机钉钉里搜索 AgentRelay，打开和它的单聊（不是群），再发一次。"}
		return r
	case CodeNoStaff:
		r := chainResult(bindLabels, 3, setup.Fail, t.reason)
		r.Items[3].Fix = &setup.Fix{Title: "没有员工 ID", Text: "应用还没发布线上版本，钉钉不告诉我们发消息的人是谁。回到「发布」这一步，发布后重新发送验证码。",
			Jump: key(stepPub)}
		return r
	}
	r := chainResult(bindLabels, 0, setup.Fail, t.reason)
	r.Items[0].Fix = &setup.Fix{Title: "收到的消息不对", Text: "消息里缺少组织、机器人或会话的信息。在和 AgentRelay 的单聊里再发一次。"}
	if t.reason == CodeOtherApp {
		r.Items[0].Fix = &setup.Fix{Title: "发给了另一个机器人", Text: "这串验证码要发给刚才贴了凭据的那个应用的机器人：在手机钉钉里搜它的名字，打开单聊再发。"}
	}
	return r
}

// candidateLocked is setup's binding candidate. The caller holds p.mu.
func (p *Provider) candidateLocked() *setup.Candidate {
	c := p.cand
	if c == nil {
		return nil
	}
	summary := fmt.Sprintf("%s 收到验证码 · 会话类型：单聊 · 发送人员工 ID 末 6 位：%s", c.at.In(p.loc).Format("15:04:05"), last6(c.staff))
	details := fmt.Sprintf("Client ID：%s\n组织（senderCorpId）：%s\n员工 ID（senderStaffId）：%s\n单聊（conversationId）：%s\n机器人（chatbotUserId）：%s",
		c.client, c.corp, c.staff, c.chat, c.bot)
	return &setup.Candidate{Summary: summary, Details: details, Binding: setup.BindingRecord{Platform: dingtalk.Platform,
		AppID: dingtalk.AppID(c.client, c.bot), KeychainRef: dingtalk.SecretRef(c.client), TenantID: c.corp, OwnerUserID: c.staff,
		OwnerChatID: c.chat, CardTemplateID: p.st.CardTemplate}}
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
