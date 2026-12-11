package app_test

import (
	"database/sql"
	"errors"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/card"
	"agentrelay/internal/im/devchat"
)

// sendOpts are the extras of a message.
type sendOpts struct {
	quote  string
	files  []string
	sender string
	group  bool
}

// send posts a private-chat message as the owner and returns its ID after
// the scheduler handled it.
func (b *backend) send(text string, o ...sendOpts) string {
	b.t.Helper()
	var opt sendOpts
	if len(o) > 0 {
		opt = o[0]
	}
	var r struct {
		MessageID string `json:"message_id"`
		Result    string `json:"result"`
	}
	b.post("/api/send", map[string]any{"channel": b.style, "text": text, "quote": opt.quote, "files": opt.files,
		"sender": opt.sender, "group": opt.group}, &r)
	if opt.sender == "" && !opt.group && r.Result != devchat.ResultAdmitted {
		b.t.Fatalf("message %q: %s", text, r.Result)
	}
	return r.MessageID
}

// result posts a message and returns what the gate did with it.
func (b *backend) result(text string, o sendOpts) string {
	b.t.Helper()
	var r struct {
		Result string `json:"result"`
	}
	b.post("/api/send", map[string]any{"channel": b.style, "text": text, "sender": o.sender, "group": o.group}, &r)
	return r.Result
}

// click presses a button of a Lark-style card.
func (b *backend) click(msgID, button string) {
	b.t.Helper()
	var r struct {
		Result string `json:"result"`
	}
	b.post("/api/click", map[string]any{"channel": b.style, "message_id": msgID, "button": button}, &r)
	if r.Result != devchat.ResultAdmitted {
		b.t.Fatalf("click %q on %s: %s", button, msgID, r.Result)
	}
}

func (b *backend) messages() []devchat.Message {
	b.t.Helper()
	var r struct {
		Messages []devchat.Message `json:"messages"`
	}
	b.get("/api/messages?channel="+string(b.style), &r)
	return r.Messages
}

func (b *backend) message(id string) devchat.Message {
	b.t.Helper()
	var m devchat.Message
	b.get("/api/messages/"+id, &m)
	return m
}

func (b *backend) lark() bool { return b.style == devchat.Lark }

// eventually polls cond for 20 seconds.
func (b *backend) eventually(what string, cond func() bool) {
	b.t.Helper()
	wait := b.wait
	if wait == 0 {
		wait = 20 * time.Second
	}
	deadline := time.Now().Add(wait)
	for !cond() {
		if time.Now().After(deadline) {
			b.t.Fatalf("timed out waiting for %s\n--- log ---\n%s", what, tail(b.logs.String(), 40))
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func tail(s string, n int) string {
	ls := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.Join(ls, "\n")
}

func (b *backend) one(q string, args ...any) string {
	b.t.Helper()
	var v sql.NullString
	err := b.sys.DB.QueryRow(q, args...).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if err != nil {
		b.t.Fatalf("%s: %v", q, err)
	}
	return v.String
}

func (b *backend) n(q string, args ...any) int {
	b.t.Helper()
	var v int
	if err := b.sys.DB.QueryRow(q, args...).Scan(&v); err != nil {
		b.t.Fatalf("%s: %v", q, err)
	}
	return v
}

// lastTask is the newest task's number.
func (b *backend) lastTask() int64 {
	b.t.Helper()
	var n sql.NullInt64
	if err := b.sys.DB.QueryRow(`SELECT MAX(number) FROM task`).Scan(&n); err != nil {
		b.t.Fatal(err)
	}
	return n.Int64
}

// cardMsg waits for the newest card of kind of task n to be delivered and
// returns its devchat message.
func (b *backend) cardMsg(n int64, kind string) devchat.Message {
	b.t.Helper()
	var id string
	b.eventually("a delivered "+kind+" card of #"+itoa(n), func() bool {
		id = b.one(`SELECT c.platform_id FROM card c JOIN task t ON t.id = c.task_id WHERE t.number = ? AND c.kind = ?
			AND c.platform_id IS NOT NULL AND c.sent_rev > 0 ORDER BY c.id DESC LIMIT 1`, n, kind)
		return id != ""
	})
	return b.message(id)
}

// waitCard waits until the newest card of kind of task n has status
// (im.Card.Status: queued, running, ask, done, error, stopped, needs_owner, put,
// conflict) and returns it.
func (b *backend) waitCard(n int64, kind, status string) devchat.Message {
	b.t.Helper()
	var m devchat.Message
	b.eventually("#"+itoa(n)+" "+kind+" card "+status, func() bool {
		id := b.one(`SELECT c.platform_id FROM card c JOIN task t ON t.id = c.task_id WHERE t.number = ? AND c.kind = ?
			AND c.platform_id IS NOT NULL ORDER BY c.id DESC LIMIT 1`, n, kind)
		if id == "" {
			return false
		}
		m = b.message(id)
		return m.Card != nil && m.Card.Status == status
	})
	return m
}

// taskCard waits for the newest task card of #n to show status. An ended
// round shows in its result message (design「卡片」结果消息), the task card
// turns grey and only points to it: that message is returned then.
func (b *backend) taskCard(n int64, status string) devchat.Message {
	b.t.Helper()
	var m devchat.Message
	pointer := false
	b.eventually("#"+itoa(n)+" task card "+status, func() bool {
		id := b.one(`SELECT c.platform_id FROM card c JOIN task t ON t.id = c.task_id WHERE t.number = ? AND c.kind = 'task'
			AND c.platform_id IS NOT NULL ORDER BY c.id DESC LIMIT 1`, n)
		if id == "" {
			return false
		}
		m = b.message(id)
		if m.Card == nil {
			return false
		}
		pointer = m.Card.Status == "decided" && strings.HasSuffix(m.Card.Body, card.PointerBody)
		return pointer || m.Card.Status == status
	})
	if !pointer {
		return m
	}
	return b.waitCard(n, "reminder", status)
}

// waitText waits for a bot reply after seq that contains sub: a text,
// or on Lark a command reply card (its statuses are only theirs), read
// without markup.
func (b *backend) waitText(after int64, sub string) devchat.Message {
	b.t.Helper()
	var found devchat.Message
	b.eventually("a text with "+sub, func() bool {
		for _, m := range b.messages() {
			if m.Seq <= after || m.From != "bot" {
				continue
			}
			text := m.Text
			if m.Kind == "card" && m.Card != nil && replyStatuses[m.Card.Status] {
				text = cardText(m.Card)
			} else if m.Kind != "text" {
				continue
			}
			if strings.Contains(text, sub) {
				found = m
				return true
			}
		}
		return false
	})
	return found
}

// replyStatuses are the statuses of Lark's command reply cards.
var replyStatuses = map[string]bool{"info": true, "ok": true, "warn": true, "error": true, "quiet": true}

var markup = regexp.MustCompile(`\*\*|</?font[^>]*>`)

// cardText is what a card shows, without markdown and entities.
func cardText(c *devchat.CardView) string {
	parts := []string{c.Title, c.Subtitle, c.Body}
	for _, r := range c.Rows {
		parts = append(parts, r.Text, r.Note)
	}
	parts = append(parts, c.Footer)
	return html.UnescapeString(markup.ReplaceAllString(strings.Join(parts, "\n"), ""))
}

// clickRow presses the button of the first row of card m whose text
// contains sub.
func (b *backend) clickRow(m devchat.Message, sub string) {
	b.t.Helper()
	i := len(m.Card.Buttons)
	for _, r := range m.Card.Rows {
		if r.Button == nil {
			continue
		}
		if strings.Contains(html.UnescapeString(r.Text), sub) {
			var out struct {
				Result string `json:"result"`
			}
			b.post("/api/click", map[string]any{"channel": b.style, "message_id": m.ID, "index": i}, &out)
			if out.Result != devchat.ResultAdmitted {
				b.t.Fatalf("click the row %q on %s: %s", sub, m.ID, out.Result)
			}
			return
		}
		i++
	}
	b.t.Fatalf("no row with %q and a button on %s", sub, m.ID)
}

// seq is the newest message's sequence number.
func (b *backend) seq() int64 {
	ms := b.messages()
	if len(ms) == 0 {
		return 0
	}
	return ms[len(ms)-1].Seq
}

func (b *backend) roundState(n int64) string {
	return b.one(`SELECT r.state FROM round r JOIN task t ON t.id = r.task_id WHERE t.number = ? ORDER BY r.id DESC LIMIT 1`, n)
}

func (b *backend) waitRound(n int64, state string) {
	b.t.Helper()
	b.eventually("#"+itoa(n)+" round "+state, func() bool { return b.roundState(n) == state })
}

// decide agrees (or not) to the newest approval of #n: the card's button on
// Lark, a reply quoting the card on DingTalk.
func (b *backend) decide(n int64, agree bool) {
	b.t.Helper()
	m := b.cardMsg(n, "approval")
	word := "同意"
	if !agree {
		word = "不同意"
	}
	if b.lark() {
		b.click(m.ID, word)
		return
	}
	b.send(word, sendOpts{quote: m.ID})
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
