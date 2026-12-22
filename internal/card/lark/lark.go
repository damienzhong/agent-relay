// Package lark lays out AgentRelay's platform-neutral cards (im.Card) as
// Lark card JSON 2.0 and builds the message API bodies that carry them
// (design「平台接入与验通」Lark 卡片 and 按钮回调). The Lark adapter (task
// 17) sends these bodies as they are, so the sizes the card renderer checks
// are the sizes sent.
//
// Platform rules this package encodes, from the Lark open platform
// documentation (卡片 JSON 2.0 结构, 按钮组件, 富文本组件, 更新应用发送的消
// 息卡片, 卡片回传交互):
//   - schema "2.0" with config.update_multi true: JSON 2.0 only supports
//     shared cards, and PATCH only updates shared cards;
//   - a request body that carries a card may not exceed 30 KB;
//   - one message may be updated at most 5 times a second, and only within
//     14 days of sending;
//   - a button's callback behavior carries an object value: here only the
//     object ID and the option of design「按钮回调」(Value, ParseValue);
//   - characters that the markdown component would read as syntax are
//     written as HTML entities (&#60; for <).
package lark

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"agentrelay/internal/im"
)

const (
	// MaxBodyBytes is the platform's limit for a request body carrying a
	// card (send, reply or update): 30 KB.
	MaxBodyBytes = 30 * 1024
	// BodyBudget is the most AgentRelay plans to send. The platform may
	// count a body as larger than it was sent ("样式标签"), so 2 KB stay
	// free.
	BodyBudget = MaxBodyBytes - 2*1024
	// MaxPageRunes is the page length of a long reply: 5000 characters,
	// as the old bridge paged.
	MaxPageRunes = 5000
	// MaxTables is how many tables one markdown component may hold.
	MaxTables = 4
	// UpdatesPerSecond is the platform's rate limit for updates of one
	// message.
	UpdatesPerSecond = 5
	// UpdateWindow is how long after sending a message can be updated.
	UpdateWindow = 14 * 24 * time.Hour
)

// Callback value keys and the task card's actions (design「按钮回调」).
const (
	KeyApproval = "approval_id"
	KeyDecision = "decision" // approve or decline
	KeyTask     = "task_id"
	KeyAction   = "action" // stop
	KeyVerify   = "verify_id"
	// Lark's command reply cards (task 28): a /list item's 接着做 and a
	// /ws item's 切换.
	KeySession   = "session_id"
	KeyWorkspace = "workspace_id"
	// task 29: 在手机上接着做 on an IDE push (its card ID); 接着这件事 is
	// task_id with action continue.
	KeyNotice = "notice_id"
	// KeyProxyModel is the stand-in model of a 代理断了 notice's button.
	KeyProxyModel = "proxy_model"
	// KeyWorkSite is the number of a work site write from this Mac (with
	// KeyDecision).
	KeyWorkSite = "wt_write"
	// KeyTeam is an AI team collaboration task (with KeyAction: one of
	// im.TeamOption's).
	KeyTeam = "team_task"
)

// MaxSessionID bounds a session_id value; Kiro session and Codex thread
// IDs are far shorter.
const MaxSessionID = 128

// templates maps im.Card.Status to the header's color template.
var templates = map[string]string{
	"queued":      "grey",
	"running":     "blue",
	"ask":         "orange",
	"done":        "green",
	"not_done":    "grey",
	"stopped":     "grey",
	"needs_owner": "orange",
	"decided":     "grey",
	"page":        "blue",
	"notice":      "blue",
	"verify":      "blue",
	"verified":    "green",
	// command replies (task 28)
	"info":  "blue",
	"ok":    "green",
	"warn":  "orange",
	"error": "red",
	"quiet": "grey",
}

type cardJSON struct {
	Schema string   `json:"schema"`
	Config config   `json:"config"`
	Header header   `json:"header"`
	Body   bodyJSON `json:"body"`
}

type config struct {
	UpdateMulti bool     `json:"update_multi"`
	Summary     *summary `json:"summary,omitempty"`
}

type summary struct {
	Content string `json:"content"`
}

type header struct {
	Title    plainText  `json:"title"`
	Subtitle *plainText `json:"subtitle,omitempty"`
	Template string     `json:"template"`
}

type plainText struct {
	Tag     string `json:"tag"`
	Content string `json:"content"`
}

type bodyJSON struct {
	Elements []any `json:"elements"`
}

type hr struct {
	Tag string `json:"tag"`
}

type markdown struct {
	Tag      string `json:"tag"`
	Content  string `json:"content"`
	TextSize string `json:"text_size,omitempty"`
}

// listColumn is a column of a card row: the text on the left (weighted),
// the button on the right (auto).
type listColumn struct {
	Tag           string `json:"tag"`
	Width         string `json:"width"`
	Weight        int    `json:"weight,omitempty"`
	VerticalAlign string `json:"vertical_align"`
	Elements      []any  `json:"elements"`
}

type rowButton struct {
	Tag       string     `json:"tag"`
	Text      plainText  `json:"text"`
	Type      string     `json:"type"`
	Size      string     `json:"size"`
	Disabled  bool       `json:"disabled,omitempty"`
	Behaviors []behavior `json:"behaviors"`
}

type rule struct {
	Tag string `json:"tag"`
}

type behavior struct {
	Type  string            `json:"type"`
	Value map[string]string `json:"value"`
}

// layout builds the card: header (title, subtitle, color by Status), the
// body as one markdown component, the rows (text, grey note, a small
// button on the right; a line between rows and after the body), the buttons
// side by side, and the footer as small grey text.
func layout(c im.Card) (cardJSON, error) {
	t, ok := templates[c.Status]
	if !ok {
		t = "default"
	}
	out := cardJSON{Schema: "2.0", Config: config{UpdateMulti: true},
		Header: header{Title: plainText{Tag: "plain_text", Content: c.Title}, Template: t}}
	if c.Title != "" {
		out.Config.Summary = &summary{Content: c.Title}
	}
	if c.Subtitle != "" {
		out.Header.Subtitle = &plainText{Tag: "plain_text", Content: c.Subtitle}
	}
	els := []any{}
	if c.Body != "" {
		els = append(els, markdown{Tag: "markdown", Content: c.Body})
	}
	for i, r := range c.Rows {
		if i > 0 || c.Body != "" {
			els = append(els, rule{Tag: "hr"})
		}
		row, err := listRow(r)
		if err != nil {
			return out, err
		}
		els = append(els, row)
	}
	if len(c.Buttons) > 0 {
		// Small buttons side by side on the left, as the old bridge: auto
		// columns and an empty weighted one after them.
		set := rowSet{Tag: "column_set", FlexMode: "none", HorizontalSpacing: "8px"}
		for _, b := range c.Buttons {
			v, err := Value(b.Callback)
			if err != nil {
				return out, err
			}
			kind := "default"
			switch {
			case b.Disabled:
			case b.Danger:
				kind = "danger"
			case b.Primary:
				kind = "primary_filled"
			}
			set.Columns = append(set.Columns, listColumn{Tag: "column", Width: "auto", VerticalAlign: "center", Elements: []any{rowButton{
				Tag: "button", Text: plainText{Tag: "plain_text", Content: b.Text}, Type: kind, Size: "small",
				Disabled: b.Disabled, Behaviors: []behavior{{Type: "callback", Value: v}},
			}}})
		}
		set.Columns = append(set.Columns, listColumn{Tag: "column", Width: "weighted", Weight: 1, VerticalAlign: "center",
			Elements: []any{markdown{Tag: "markdown", Content: " "}}})
		els = append(els, set)
	}
	if c.Footer != "" {
		els = append(els, hr{Tag: "hr"}, markdown{Tag: "markdown", Content: c.Footer, TextSize: "notation"})
	}
	out.Body.Elements = els
	return out, nil
}

// listRow is one row of a card's list as a column set.
func listRow(r im.CardRow) (rowSet, error) {
	left := []any{markdown{Tag: "markdown", Content: r.Text}}
	if r.Note != "" {
		left = append(left, markdown{Tag: "markdown", Content: Font("grey", r.Note), TextSize: "notation"})
	}
	set := rowSet{Tag: "column_set", FlexMode: "none", HorizontalSpacing: "8px",
		Columns: []listColumn{{Tag: "column", Width: "weighted", Weight: 1, VerticalAlign: "center", Elements: left}}}
	if b := r.Button; b != nil {
		v, err := Value(b.Callback)
		if err != nil {
			return set, err
		}
		kind := "primary_text"
		if b.Disabled {
			kind = "default"
		}
		set.Columns = append(set.Columns, listColumn{Tag: "column", Width: "auto", VerticalAlign: "center", Elements: []any{rowButton{
			Tag: "button", Text: plainText{Tag: "plain_text", Content: b.Text}, Type: kind, Size: "small",
			Disabled: b.Disabled, Behaviors: []behavior{{Type: "callback", Value: v}},
		}}})
	}
	return set, nil
}

// rowSet is the column set of a card row.
type rowSet struct {
	Tag               string       `json:"tag"`
	FlexMode          string       `json:"flex_mode"`
	HorizontalSpacing string       `json:"horizontal_spacing"`
	Columns           []listColumn `json:"columns"`
}

// Card returns the card JSON 2.0 of c: the content of an interactive
// message.
func Card(c im.Card) ([]byte, error) {
	l, err := layout(c)
	if err != nil {
		return nil, err
	}
	return marshal(l)
}

type createBody struct {
	ReceiveID string `json:"receive_id"`
	MsgType   string `json:"msg_type"`
	Content   string `json:"content"`
	UUID      string `json:"uuid,omitempty"`
}

type replyBody struct {
	Content string `json:"content"`
	MsgType string `json:"msg_type"`
	UUID    string `json:"uuid,omitempty"`
}

type patchBody struct {
	Content string `json:"content"`
}

// CreateBody is the body of POST /open-apis/im/v1/messages?
// receive_id_type=chat_id sending c into chatID. uuid makes the send
// idempotent: the platform sends at most one message per uuid within an
// hour.
func CreateBody(chatID, uuid string, c im.Card) ([]byte, error) {
	content, err := Card(c)
	if err != nil {
		return nil, err
	}
	return marshal(createBody{ReceiveID: chatID, MsgType: "interactive", Content: string(content), UUID: uuid})
}

// ReplyBody is the body of POST /open-apis/im/v1/messages/:message_id/reply
// answering a message with c.
func ReplyBody(uuid string, c im.Card) ([]byte, error) {
	content, err := Card(c)
	if err != nil {
		return nil, err
	}
	return marshal(replyBody{Content: string(content), MsgType: "interactive", UUID: uuid})
}

// PatchBody is the body of PATCH /open-apis/im/v1/messages/:message_id
// updating a card message to c.
func PatchBody(c im.Card) ([]byte, error) {
	content, err := Card(c)
	if err != nil {
		return nil, err
	}
	return marshal(patchBody{Content: string(content)})
}

// BodySize is the largest of the three bodies that may carry c into chatID
// (the send; a reply and an update are smaller).
func BodySize(chatID, uuid string, c im.Card) (int, error) {
	b, err := CreateBody(chatID, uuid, c)
	return len(b), err
}

type toast struct {
	Type    string `json:"type"`
	Content string `json:"content"`
}

type rawCard struct {
	Type string   `json:"type"`
	Data cardJSON `json:"data"`
}

type callbackResponse struct {
	Toast *toast   `json:"toast,omitempty"`
	Card  *rawCard `json:"card,omitempty"`
}

// CallbackResponse is the answer to a card.action.trigger callback (due
// within 3 seconds) that redraws the card as c, with an info toast when
// note is not empty.
func CallbackResponse(c im.Card, note string) ([]byte, error) {
	l, err := layout(c)
	if err != nil {
		return nil, err
	}
	r := callbackResponse{Card: &rawCard{Type: "raw", Data: l}}
	if note != "" {
		r.Toast = &toast{Type: "info", Content: note}
	}
	return marshal(r)
}

// marshal encodes v without escaping <, > and &: the platform reads them
// as they are, and the bodies stay smaller.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// TextCost is how many bytes s adds to a request body when it is part of
// a card's markdown: the card JSON escapes it once, the body escapes the
// card JSON again.
func TextCost(s string) int {
	inner, _ := marshal(s)
	outer, _ := marshal(string(inner))
	return len(outer) - len(`"\"\""`)
}

// Value is the callback value of a button: only the object ID and the
// option design「按钮回调」lists. An approval card's buttons carry
// approval_id and decision (approve or decline); the stop button of a
// running card task_id and action stop; a verification card's button
// verify_id. The put-back and conflict buttons of cards sent before task 23
// parse as no AgentRelay value.
func Value(cb im.Callback) (map[string]string, error) {
	bad := fmt.Errorf("lark: no button value for %+v", cb)
	if cb.ID == "" {
		return nil, bad
	}
	switch cb.Object {
	case im.CallbackApproval:
		if cb.Option != im.OptionApprove && cb.Option != im.OptionDecline {
			return nil, bad
		}
		return map[string]string{KeyApproval: cb.ID, KeyDecision: cb.Option}, nil
	case im.CallbackTask:
		if cb.Option == im.OptionStop || cb.Option == im.OptionContinue {
			return map[string]string{KeyTask: cb.ID, KeyAction: cb.Option}, nil
		}
	case im.CallbackNotice:
		if positiveID(cb.ID) && cb.Option == "" {
			return map[string]string{KeyNotice: cb.ID}, nil
		}
	case im.CallbackVerify:
		return map[string]string{KeyVerify: cb.ID}, nil
	case im.CallbackSession:
		if cb.Option == "" && len(cb.ID) <= MaxSessionID {
			return map[string]string{KeySession: cb.ID}, nil
		}
	case im.CallbackWorkspace:
		if positiveID(cb.ID) && cb.Option == "" {
			return map[string]string{KeyWorkspace: cb.ID}, nil
		}
	case im.CallbackProxyModel:
		if cb.Option == "" && len(cb.ID) <= 128 {
			return map[string]string{KeyProxyModel: cb.ID}, nil
		}
	case im.CallbackWorkSite:
		if positiveID(cb.ID) && (cb.Option == im.OptionApprove || cb.Option == im.OptionDecline) {
			return map[string]string{KeyWorkSite: cb.ID, KeyDecision: cb.Option}, nil
		}
	case im.CallbackTeam:
		if positiveID(cb.ID) && im.TeamOption(cb.Option) {
			return map[string]string{KeyTeam: cb.ID, KeyAction: cb.Option}, nil
		}
	}
	return nil, bad
}

// positiveID reports whether s is a positive integer written plainly.
func positiveID(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}

// ErrValue is returned by ParseValue for a value that is not one of the
// shapes Value makes.
var ErrValue = errors.New("lark: not an AgentRelay button value")

// ParseValue reads the action.value of a card.action.trigger callback back
// into an im.Callback (for the Lark adapter, task 17). Only the exact
// shapes Value makes are accepted: no other keys, known options only.
// Values are strings; numbers are accepted too.
func ParseValue(v map[string]any) (im.Callback, error) {
	s := make(map[string]string, len(v))
	for k, x := range v {
		switch x := x.(type) {
		case string:
			s[k] = x
		case float64:
			s[k] = strconv.FormatFloat(x, 'f', -1, 64)
		case json.Number:
			s[k] = x.String()
		default:
			return im.Callback{}, ErrValue
		}
		if s[k] == "" {
			return im.Callback{}, ErrValue
		}
	}
	has := func(keys ...string) bool {
		if len(s) != len(keys) {
			return false
		}
		for _, k := range keys {
			if _, ok := s[k]; !ok {
				return false
			}
		}
		return true
	}
	var cb im.Callback
	switch {
	case has(KeyTeam, KeyAction):
		cb = im.Callback{Object: im.CallbackTeam, ID: s[KeyTeam], Option: s[KeyAction]}
	case has(KeyWorkSite, KeyDecision):
		cb = im.Callback{Object: im.CallbackWorkSite, ID: s[KeyWorkSite], Option: s[KeyDecision]}
	case has(KeyApproval, KeyDecision):
		cb = im.Callback{Object: im.CallbackApproval, ID: s[KeyApproval], Option: s[KeyDecision]}
	case has(KeyTask, KeyAction) && (s[KeyAction] == im.OptionStop || s[KeyAction] == im.OptionContinue):
		cb = im.Callback{Object: im.CallbackTask, ID: s[KeyTask], Option: s[KeyAction]}
	case has(KeyNotice):
		cb = im.Callback{Object: im.CallbackNotice, ID: s[KeyNotice]}
	case has(KeyVerify):
		cb = im.Callback{Object: im.CallbackVerify, ID: s[KeyVerify]}
	case has(KeySession):
		cb = im.Callback{Object: im.CallbackSession, ID: s[KeySession]}
	case has(KeyWorkspace):
		cb = im.Callback{Object: im.CallbackWorkspace, ID: s[KeyWorkspace]}
	case has(KeyProxyModel):
		cb = im.Callback{Object: im.CallbackProxyModel, ID: s[KeyProxyModel]}
	default:
		return im.Callback{}, ErrValue
	}
	if _, err := Value(cb); err != nil {
		return im.Callback{}, ErrValue
	}
	return cb, nil
}

// Font colors s (already markdown) with a color of the platform's enum,
// for example red or grey.
func Font(color, s string) string {
	return "<font color='" + color + "'>" + s + "</font>"
}

// escapes are the characters plain text writes as entities, so the
// markdown component shows them as they are: markdown syntax, tags (<at>,
// <font>), emoji keys (:OK:) and table cells.
var escapes = map[rune]bool{'&': true, '<': true, '>': true, '*': true, '_': true, '~': true, '`': true, '[': true, ']': true,
	'(': true, ')': true, '#': true, '!': true, '\\': true, '|': true, ':': true, '$': true}

// Escape makes plain text safe inside a markdown component: syntax
// characters become entities (&#60;) and line breaks spaces.
func Escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r':
			b.WriteByte(' ')
		case escapes[r]:
			b.WriteString("&#" + strconv.Itoa(int(r)) + ";")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Markdown turns the AI's reply (CommonMark) into markdown component
// content. The component supports CommonMark except HTML blocks, plus a
// few tags of its own; outside code a "<" that could open a tag (<at
// id=all>, <font>, <a>, <link>, <person> …) is written &#60;, so the
// reply shows the text instead of acting on it. Code blocks and code
// spans are kept as they are.
func Markdown(s string) string {
	var b strings.Builder
	fence := ""
	for i, line := range strings.Split(s, "\n") {
		if i > 0 {
			b.WriteByte('\n')
		}
		if fence != "" {
			b.WriteString(line)
			if ClosesFence(line, fence) {
				fence = ""
			}
			continue
		}
		if f := OpensFence(line); f != "" {
			fence = f
			b.WriteString(line)
			continue
		}
		b.WriteString(escapeTags(line))
	}
	return b.String()
}

// escapeTags writes "<" before a letter, "/", "!" or "?" as &#60;
// outside code spans.
func escapeTags(line string) string {
	if !strings.Contains(line, "<") {
		return line
	}
	var b strings.Builder
	for i := 0; i < len(line); {
		c := line[i]
		if c == '`' {
			n := run(line[i:], '`')
			if end := closingTicks(line[i+n:], n); end >= 0 {
				b.WriteString(line[i : i+n+end+n])
				i += n + end + n
				continue
			}
			b.WriteString(line[i : i+n])
			i += n
			continue
		}
		if c == '<' && i+1 < len(line) && opensTag(line[i+1]) {
			b.WriteString("&#60;")
			i++
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

func opensTag(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '/' || c == '!' || c == '?'
}

// run is the length of the run of c at the start of s.
func run(s string, c byte) int {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	return n
}

// closingTicks finds a run of exactly n backticks in s and returns its
// offset, or -1.
func closingTicks(s string, n int) int {
	for i := 0; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		m := run(s[i:], '`')
		if m == n {
			return i
		}
		i += m
	}
	return -1
}

// OpensFence reports the fence marker (three or more ` or ~) a line opens
// a fenced code block with, or "".
func OpensFence(line string) string {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 || t == "" || t[0] != '`' && t[0] != '~' {
		return ""
	}
	n := run(t, t[0])
	if n < 3 || t[0] == '`' && strings.Contains(t[n:], "`") {
		return ""
	}
	return t[:n]
}

// ClosesFence reports whether line closes a block opened with fence.
func ClosesFence(line, fence string) bool {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 || t == "" || t[0] != fence[0] {
		return false
	}
	n := run(t, t[0])
	return n >= len(fence) && strings.TrimSpace(t[n:]) == ""
}

// Runes counts the characters of s.
func Runes(s string) int { return utf8.RuneCountInString(s) }
