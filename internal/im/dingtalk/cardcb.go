package dingtalk

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"

	carddingtalk "agentrelay/internal/card/dingtalk"
	"agentrelay/internal/im"
)

// callbackWait is how long a button callback waits for the scheduler to
// take it before answering (the platform waits a few seconds, like Lark's
// 3); latestWait bounds the Latest that follows.
var (
	callbackWait = 2 * time.Second
	latestWait   = 600 * time.Millisecond
)

// emptyAnswer leaves the tapped card as it is.
const emptyAnswer = `{"response":{}}`

// cardRequest is the data of a card callback (卡片回传请求, topic
// /v1.0/card/instances/callback; the Stream SDK's card.CardRequest).
type cardRequest struct {
	OutTrackID string `json:"outTrackId"`
	CorpID     string `json:"corpId"`
	UserID     string `json:"userId"`
	SpaceType  string `json:"spaceType"`
	Content    string `json:"content"`
}

// cardAction is cardRequest.Content.
type cardAction struct {
	CardPrivateData struct {
		ActionIDs []string       `json:"actionIds"`
		Params    map[string]any `json:"params"`
	} `json:"cardPrivateData"`
}

// CardTap is a parsed card callback: the tapped card, the slot of its
// button (0 when the params name none) and the identity fields, before the
// card's chat and button are looked up.
type CardTap struct {
	ClientID string // the app whose Stream connection delivered it
	BizID    string // outTrackId: the card's cardBizId
	Slot     int
	CorpID   string
	UserID   string // the operator's userId (staffId)
	Direct   bool   // spaceType IM_ROBOT: the robot's private chat
	FrameID  string // the Stream frame's message ID, the dedup key
}

// ParseCardTap reads a card callback's data.
func ParseCardTap(clientID, frameID string, data []byte) (CardTap, error) {
	var r cardRequest
	if err := json.Unmarshal(data, &r); err != nil {
		return CardTap{}, err
	}
	var a cardAction
	if r.Content != "" {
		if err := json.Unmarshal([]byte(r.Content), &a); err != nil {
			return CardTap{}, err
		}
	}
	return CardTap{ClientID: clientID, BizID: r.OutTrackID, Slot: carddingtalk.Slot(a.CardPrivateData.Params),
		CorpID: r.CorpID, UserID: r.UserID, Direct: strings.EqualFold(r.SpaceType, carddingtalk.SpaceRobot), FrameID: frameID}, nil
}

// tapEvent turns t into an Inbound: the app and the chat are the card's
// (its card row and the binding of that chat; an app other than the one
// that delivered the tap is no app), the button is the one in slot t.Slot
// of what the card shows now. A disabled or missing button leaves
// Callback nil, so the gate drops the event as malformed.
func (c *Channel) tapEvent(ctx context.Context, t CardTap) Inbound {
	ev := im.Event{Kind: im.EventCallback, Channel: ID, Tenant: t.CorpID, SenderID: t.UserID, ChatType: im.ChatGroup}
	if t.Direct {
		ev.ChatType = im.ChatDirect
	}
	if t.FrameID != "" {
		ev.DedupKey = im.DedupKey(ID, t.ClientID, t.FrameID)
	}
	in := Inbound{ClientID: t.ClientID, At: c.now()}
	if t.BizID == "" {
		in.Event = ev
		return in
	}
	if chat, err := cardChat(ctx, c.cfg.DB, t.BizID); err == nil {
		ev.ChatID = chat
		if o, err := chatApp(ctx, c.cfg.DB, chat); err == nil && o.client == t.ClientID {
			ev.AppID = o.app
		}
	}
	if c.cfg.Latest != nil {
		lctx, cancel := context.WithTimeout(ctx, latestWait)
		card, err := c.cfg.Latest(lctx, t.BizID)
		cancel()
		if err == nil {
			if t.Slot >= 1 && t.Slot <= len(card.Buttons) {
				if b := card.Buttons[t.Slot-1]; !b.Disabled {
					cb := b.Callback
					ev.Callback = &cb
				}
			}
		}
	}
	in.Event = ev
	return in
}

// onCard takes a card callback: a hook's or the bound owner's tap of an
// enabled button reaches the scheduler, which gets callbackWait to take
// it; the answer is the card as it is then, so the tapped card shows the
// result at once. Someone else's tap, a stale or disabled button and an
// unknown card are answered with the card unchanged.
func (cn *conn) onCard(ctx context.Context, df *payload.DataFrame) (*payload.DataFrameResponse, error) {
	cn.take(df.GetMessageId())
	cn.frame(false)
	c := cn.ch
	t, err := ParseCardTap(cn.app, df.GetMessageId(), []byte(df.Data))
	if err != nil {
		c.logf("dingtalk: app %s: unreadable card callback", cn.app)
		return answerFrame(emptyAnswer), nil
	}
	in := c.tapEvent(ctx, t)
	if c.runHooks(ctx, in) {
		return c.answer(t.BizID), nil
	}
	ev, ok, err := c.admit(ctx, in)
	if err != nil {
		return nil, err
	}
	if !ok {
		return c.answer(t.BizID), nil
	}
	h := c.handler()
	if h == nil {
		return nil, errNotReceiving
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h(ev)
	}()
	tm := time.NewTimer(callbackWait)
	select {
	case <-done:
	case <-tm.C:
	}
	tm.Stop()
	return c.answer(t.BizID), nil
}

// answer is the callback's answer: what card bizID shows now, or nothing
// when it is not known.
func (c *Channel) answer(bizID string) *payload.DataFrameResponse {
	if c.cfg.Latest == nil || bizID == "" {
		return answerFrame(emptyAnswer)
	}
	ctx, cancel := context.WithTimeout(c.ctx, latestWait)
	defer cancel()
	card, err := c.cfg.Latest(ctx, bizID)
	if err != nil {
		return answerFrame(emptyAnswer)
	}
	body, err := carddingtalk.CallbackAnswer(card)
	if err != nil {
		return answerFrame(emptyAnswer)
	}
	return answerFrame(string(body))
}

func answerFrame(data string) *payload.DataFrameResponse {
	resp := payload.NewSuccessDataFrameResponse()
	resp.SetData(data)
	return resp
}
