// Package dingtalk lays out AgentRelay's platform-neutral cards (im.Card)
// as the card data of DingTalk's 互动卡片普通版 (cardTemplateId
// StandardCard) and builds the robot API bodies that send and update them
// (design「钉钉企业应用机器人」卡片). The DingTalk adapter (task 16) sends
// these bodies as they are.
//
// The format follows DingTalk's own Go sample (developerpedia「打字机模
// 式」) and the robot interactive card API (SDK im_1_0):
//   - POST /v1.0/im/v1.0/robot/interactiveCards/send with cardTemplateId
//     "StandardCard", cardBizId, robotCode, cardData and, for a private
//     chat, singleChatReceiver {"userId": <staffId>};
//   - PUT /v1.0/im/robots/interactiveCards with cardBizId and cardData
//     replaces the card's content;
//   - cardData is {"config", "header": {"title"}, "contents": [text,
//     markdown, divider …]}.
//
// The ordinary card's buttons do not call back over Stream mode, so the
// cards here have no buttons: the card renderer writes the long-press
// reply hints into the body instead. A line with a card template sends the
// advanced card of advanced.go, which has buttons; this is its fallback. Limits not measured yet (P30, P33)
// are conservative constants.
package dingtalk

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"agentrelay/internal/im"
)

const (
	// TemplateID is the ordinary card's template.
	TemplateID = "StandardCard"
	// MaxCardRunes is the most characters of markdown one card carries
	// (body and footer). The real limit of StandardCard is not measured
	// (P33); 2000 is the conservative value tasks.md gives for that case.
	MaxCardRunes = 2000
)

type cardData struct {
	Config   config    `json:"config"`
	Header   header    `json:"header"`
	Contents []content `json:"contents"`
}

type config struct {
	AutoLayout    bool `json:"autoLayout"`
	EnableForward bool `json:"enableForward"`
}

type header struct {
	Title text `json:"title"`
}

type text struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type content struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	ID   string `json:"id"`
}

// CardData is the cardData of c: the title after its state's mark, the
// body as markdown and the footer as markdown under a divider. Buttons are
// left out.
func CardData(c im.Card) ([]byte, error) {
	d := cardData{Config: config{AutoLayout: true, EnableForward: true}, Header: header{Title: text{Type: "text", Text: mark(c.Status) + c.Title}}}
	if c.Body != "" {
		d.Contents = append(d.Contents, content{Type: "markdown", Text: c.Body, ID: "markdown_1"})
	}
	if c.Footer != "" {
		if len(d.Contents) > 0 {
			d.Contents = append(d.Contents, content{Type: "divider", ID: "divider_1"})
		}
		d.Contents = append(d.Contents, content{Type: "markdown", Text: c.Footer, ID: "markdown_2"})
	}
	if d.Contents == nil {
		d.Contents = []content{}
	}
	return marshal(d)
}

// marks stand in for the advanced card's header colors: the StandardCard's
// header has one color, so its title starts with the card's state.
var marks = map[string]string{"running": "⏳ ", "ask": "🟠 ", "conflict": "🟠 ", "done": "✅ ", "put": "✅ ",
	"verified": "✅ ", "not_done": "⚠️ ", "needs_owner": "⚠️ "}

func mark(status string) string { return marks[status] }

type sendBody struct {
	CardTemplateID     string `json:"cardTemplateId"`
	CardBizID          string `json:"cardBizId"`
	RobotCode          string `json:"robotCode"`
	CardData           string `json:"cardData"`
	SingleChatReceiver string `json:"singleChatReceiver"`
	PullStrategy       bool   `json:"pullStrategy"`
}

type updateBody struct {
	CardBizID string `json:"cardBizId"`
	CardData  string `json:"cardData"`
}

// SendBody is the body of POST /v1.0/im/v1.0/robot/interactiveCards/send
// sending c to the owner (staffID) in the robot's private chat. cardBizID
// identifies the card for every later update and for a retried send.
func SendBody(robotCode, staffID, cardBizID string, c im.Card) ([]byte, error) {
	data, err := CardData(c)
	if err != nil {
		return nil, err
	}
	receiver, err := marshal(map[string]string{"userId": staffID})
	if err != nil {
		return nil, err
	}
	return marshal(sendBody{CardTemplateID: TemplateID, CardBizID: cardBizID, RobotCode: robotCode, CardData: string(data),
		SingleChatReceiver: string(receiver)})
}

// UpdateBody is the body of PUT /v1.0/im/robots/interactiveCards replacing
// the content of card cardBizID with c.
func UpdateBody(cardBizID string, c im.Card) ([]byte, error) {
	data, err := CardData(c)
	if err != nil {
		return nil, err
	}
	return marshal(updateBody{CardBizID: cardBizID, CardData: string(data)})
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// Runes is what MaxCardRunes counts: the characters of the body and the
// footer.
func Runes(c im.Card) int {
	return utf8.RuneCountInString(c.Body) + utf8.RuneCountInString(c.Footer)
}

// Escape makes plain text one line. DingTalk's markdown escaping is not
// measured, so nothing else is changed: a backslash or an entity might be
// shown as it is.
func Escape(s string) string {
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
}

// Break ends a line inside markdown: two spaces and a newline, the
// CommonMark hard break, so separate lines are not joined.
const Break = "  \n"

// Markdown turns the AI's reply into card markdown: lines outside code
// blocks end with a hard break, since the reply's line breaks are meant as
// they are; everything else is kept.
func Markdown(s string) string {
	lines := strings.Split(s, "\n")
	fence := ""
	for i, line := range lines {
		if fence != "" {
			if closesFence(line, fence) {
				fence = ""
			}
			continue
		}
		if f := opensFence(line); f != "" {
			fence = f
			continue
		}
		if i < len(lines)-1 && strings.TrimSpace(line) != "" && strings.TrimSpace(lines[i+1]) != "" {
			lines[i] = strings.TrimRight(line, " ") + "  "
		}
	}
	return strings.Join(lines, "\n")
}

func run(s string, c byte) int {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	return n
}

func opensFence(line string) string {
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

func closesFence(line, fence string) bool {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 || t == "" || t[0] != fence[0] {
		return false
	}
	n := run(t, t[0])
	return n >= len(fence) && strings.TrimSpace(t[n:]) == ""
}
