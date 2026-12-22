package dingtalk

import (
	"strconv"
	"strings"

	"agentrelay/internal/im"
)

// The advanced interactive card (互动卡片高级版, design「钉钉企业应用机器人」
// 卡片): the card of a line with an AgentRelay template, sent with
// createAndDeliver and updated with PUT /v1.0/card/instances. Its buttons
// call back over the Stream connection; the StandardCard's do not. The
// fields follow the official Go SDK (alibabacloud-go/dingtalk card_1_0) and
// open-dingtalk/dingtalk-card-examples.

// Template variables. Every value is a string.
const (
	VarTitle    = "title"
	VarStatus   = "status"    // im.Card.Status, for diagnostics; the template does not show it
	VarTag      = "tag"       // the state's label next to the title; "" hides it
	VarTagColor = "tag_color" // the label's color
	VarBody     = "body"      // markdown
	VarFooter   = "footer"    // markdown, small print
)

// tags are the state labels and colors of the header (the standard card's
// header has one color; its tag stands in for kiro-bridge's header
// colors): queued grey, running blue, asking orange, done green, not done
// red. Decided cards, pages, notices and verification cards have none.
var tags = map[string][2]string{
	"queued": {"排队", "gray"}, "running": {"进行中", "blue"}, "ask": {"待确认", "orange"},
	"done": {"完成", "green"}, "verified": {"已验通", "green"},
	"not_done": {"未完成", "red"}, "needs_owner": {"需处理", "red"},
}

// Slots is how many buttons the template has. Button n has the variables
// btn<n>_text and btn<n>_state and the fixed callback param slot = n.
const Slots = 2

// Button states of btn<n>_state.
const (
	StatePrimary  = "primary"
	StateNormal   = "normal"
	StateDisabled = "disabled"
)

// SlotParam is the callback param that names the tapped button.
const SlotParam = "slot"

// CallbackType makes the card's button callbacks come over Stream.
const CallbackType = "STREAM"

// SpaceRobot is the robot private chat's space type.
const SpaceRobot = "IM_ROBOT"

// TextVar and StateVar are the variables of button slot n (1-based).
func TextVar(n int) string  { return "btn" + strconv.Itoa(n) + "_text" }
func StateVar(n int) string { return "btn" + strconv.Itoa(n) + "_state" }

// Params is c as the template's cardParamMap: every variable, so an update
// by key replaces the whole card. Buttons past Slots are left out; an
// unused slot has an empty text, which the template hides.
func Params(c im.Card) map[string]string {
	tag := tags[c.Status]
	if tag[1] == "" {
		tag[1] = "gray"
	}
	m := map[string]string{VarTitle: c.Title, VarStatus: c.Status, VarTag: tag[0], VarTagColor: tag[1], VarBody: c.Body, VarFooter: c.Footer}
	for n := 1; n <= Slots; n++ {
		text, state := "", ""
		if n <= len(c.Buttons) {
			b := c.Buttons[n-1]
			text, state = b.Text, StateNormal
			switch {
			case b.Disabled:
				state = StateDisabled
			case b.Primary:
				state = StatePrimary
			}
		}
		m[TextVar(n)], m[StateVar(n)] = text, state
	}
	return m
}

type paramData struct {
	CardParamMap map[string]string `json:"cardParamMap"`
}

type robotSpace struct {
	SupportForward bool `json:"supportForward"`
}

type robotDeliver struct {
	SpaceType string `json:"spaceType"`
	RobotCode string `json:"robotCode"`
}

type deliverBody struct {
	CardTemplateID          string       `json:"cardTemplateId"`
	OutTrackID              string       `json:"outTrackId"`
	CallbackType            string       `json:"callbackType"`
	CardData                paramData    `json:"cardData"`
	OpenSpaceID             string       `json:"openSpaceId"`
	ImRobotOpenSpaceModel   robotSpace   `json:"imRobotOpenSpaceModel"`
	ImRobotOpenDeliverModel robotDeliver `json:"imRobotOpenDeliverModel"`
	UserIDType              int          `json:"userIdType"`
}

// DeliverBody is the body of POST /v1.0/card/instances/createAndDeliver
// sending c with templateID to the owner (staffID) in the robot's private
// chat. outTrackID is the card's cardBizId: the card renderer made it
// before the first send and keeps it for every retry and update.
func DeliverBody(templateID, robotCode, staffID, outTrackID string, c im.Card) ([]byte, error) {
	return marshal(deliverBody{CardTemplateID: templateID, OutTrackID: outTrackID, CallbackType: CallbackType,
		CardData: paramData{CardParamMap: Params(c)}, OpenSpaceID: "dtv1.card//" + SpaceRobot + "." + staffID,
		ImRobotOpenSpaceModel: robotSpace{SupportForward: true}, ImRobotOpenDeliverModel: robotDeliver{SpaceType: SpaceRobot, RobotCode: robotCode},
		UserIDType: 1})
}

type updateOptions struct {
	UpdateCardDataByKey bool `json:"updateCardDataByKey"`
}

type instanceUpdateBody struct {
	OutTrackID        string        `json:"outTrackId"`
	CardData          paramData     `json:"cardData"`
	CardUpdateOptions updateOptions `json:"cardUpdateOptions"`
}

// InstanceUpdateBody is the body of PUT /v1.0/card/instances replacing the
// variables of card outTrackID with c.
func InstanceUpdateBody(outTrackID string, c im.Card) ([]byte, error) {
	return marshal(instanceUpdateBody{OutTrackID: outTrackID, CardData: paramData{CardParamMap: Params(c)},
		CardUpdateOptions: updateOptions{UpdateCardDataByKey: true}})
}

// CallbackAnswer is the data of the answer to a card callback: the
// Stream SDK's {"response": CardResponse} with c's variables, so the tapped
// card shows its state at once.
func CallbackAnswer(c im.Card) ([]byte, error) {
	return marshal(map[string]any{"response": map[string]any{
		"cardUpdateOptions": updateOptions{UpdateCardDataByKey: true},
		"cardData":          paramData{CardParamMap: Params(c)},
	}})
}

// Slot reads the tapped button's slot (1…Slots) from a callback's params;
// 0 when there is none or it is out of range.
func Slot(params map[string]any) int {
	var s string
	switch v := params[SlotParam].(type) {
	case string:
		s = v
	case float64:
		s = strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 || n > Slots {
		return 0
	}
	return n
}

// replyWord is what the owner long-presses a card to reply instead of a
// button (internal/router's words).
func replyWord(b im.Button) string {
	switch b.Callback.Option {
	case im.OptionApprove:
		return "同意"
	case im.OptionDecline:
		return "不同意"
	case im.OptionStop:
		return "停止"
	}
	return ""
}

// WithoutButtons is c for a StandardCard when it was made with buttons
// (the fallback after a template error): the buttons that can still be
// used become one line of long-press reply hints after the body. A
// verification button has no reply; its card says to go back to the setup
// page instead. A card with a Plain body (an AI team result card) shows
// it instead of Body: it already says what to do on the computer.
func WithoutButtons(c im.Card) im.Card {
	if c.Plain != "" {
		c.Body, c.Plain, c.Buttons = c.Plain, "", nil
		return c
	}
	var words, team []string
	verify := false
	for _, b := range c.Buttons {
		if b.Disabled {
			continue
		}
		if b.Callback.Object == im.CallbackVerify {
			verify = true
			continue
		}
		if b.Callback.Object == im.CallbackTeam {
			team = append(team, b.Text) // no reply word: it is answered on the computer
			continue
		}
		if w := replyWord(b); w != "" {
			words = append(words, "「"+w+"」")
		}
	}
	hint := ""
	switch {
	case len(words) > 0:
		hint = "长按这张卡片回复" + strings.Join(words, "或")
	case verify:
		hint = "按钮现在不能用，回到引导页看结果。"
	case len(team) > 0:
		// An AI team card's buttons have no reply words: name the ones it
		// had and where to do the same on the computer.
		hint = "这个聊天里的卡片没有按钮：" + strings.Join(team, "、") + "请回到电脑，在「AI 团队 → 协作任务」里处理。"
	}
	if hint != "" {
		if c.Body != "" {
			c.Body += "\n\n"
		}
		c.Body += hint
	}
	c.Buttons = nil
	return c
}
