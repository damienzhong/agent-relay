package dingtalk

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	carddingtalk "agentrelay/internal/card/dingtalk"
	"agentrelay/internal/im"
)

// This file is the card side of task 22 (design「钉钉企业应用机器人」卡片):
// a line with a card template sends advanced cards with buttons; a line
// without one, or an app whose button cards failed, sends StandardCards.
// Which API made a card is kept in dingtalk_card, so its updates use the
// same one.

var _ im.ButtonCards = (*Channel)(nil)

// lookupWait bounds the database read of CardButtons.
const lookupWait = 2 * time.Second

// CardButtons reports whether cards for chatID are drawn with buttons: the
// chat's line has a card template and its app's button cards have not
// failed in this run.
func (c *Channel) CardButtons(chatID string) bool {
	ctx, cancel := context.WithTimeout(c.ctx, lookupWait)
	defer cancel()
	o, err := chatApp(ctx, c.cfg.DB, chatID)
	if err != nil || o.tmpl == "" {
		return false
	}
	return !c.isPlain(o.client)
}

func (c *Channel) isPlain(app string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.plain[app]
	return ok
}

// fallBack makes app send StandardCards until restart, after its button
// card failed with code.
func (c *Channel) fallBack(app, code string) {
	c.mu.Lock()
	_, was := c.plain[app]
	c.plain[app] = code
	c.mu.Unlock()
	if !was {
		c.logf("dingtalk: app %s: button cards refused (%s); StandardCards until restart", app, code)
	}
}

// templateError reports a refusal of a button card that a StandardCard
// can avoid: a permanent client error (the template, its app or the
// card permission), not an unknown card.
func templateError(err error) bool {
	var de *Error
	return errors.As(err, &de) && !de.Local && de.Code != CodeBadBizID && de.Permanent()
}

// cardTemplate returns the template card bizID was created with; "" for
// a StandardCard or a card this channel did not record.
func cardTemplate(ctx context.Context, db *sql.DB, bizID string) (string, error) {
	var t string
	err := db.QueryRowContext(ctx, `SELECT template_id FROM dingtalk_card WHERE biz_id = ?`, bizID).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return t, err
}

// sendButtons creates and delivers m as an advanced card of o's template.
// The card's row is written first, so an unsure send is reconciled and
// updated with the same API; a refusal removes it again.
func (c *Channel) sendButtons(ctx context.Context, o chatOwner, cl *apiClient, m im.CardMessage) error {
	body, err := carddingtalk.DeliverBody(o.tmpl, o.client, o.staff, m.Key, m.Card)
	if err != nil {
		return err
	}
	if _, err := c.cfg.DB.ExecContext(ctx, `INSERT INTO dingtalk_card (biz_id, template_id, created_at) VALUES (?, ?, ?)
		ON CONFLICT (biz_id) DO NOTHING`, m.Key, o.tmpl, c.now().UnixMilli()); err != nil {
		return err
	}
	err = cl.call(ctx, "card_deliver", http.MethodPost, pathCardDeliver, body, nil)
	if err != nil && templateError(err) {
		if _, derr := c.cfg.DB.ExecContext(ctx, `DELETE FROM dingtalk_card WHERE biz_id = ?`, m.Key); derr != nil {
			return derr
		}
	}
	return err
}

// sendStandard sends m as a StandardCard; buttons become reply hints.
func (c *Channel) sendStandard(ctx context.Context, o chatOwner, cl *apiClient, m im.CardMessage) error {
	card := m.Card
	if len(card.Buttons) > 0 {
		card = carddingtalk.WithoutButtons(card)
	}
	body, err := carddingtalk.SendBody(o.client, o.staff, m.Key, card)
	if err != nil {
		return err
	}
	return cl.call(ctx, "card_send", http.MethodPost, pathCardSend, body, nil)
}

// updateCard updates card bizID with the API that created it.
func (c *Channel) updateCard(ctx context.Context, cl *apiClient, bizID string, card im.Card) error {
	tmpl, err := cardTemplate(ctx, c.cfg.DB, bizID)
	if err != nil {
		return err
	}
	if tmpl != "" {
		body, err := carddingtalk.InstanceUpdateBody(bizID, card)
		if err != nil {
			return err
		}
		return cl.call(ctx, "card_instance_update", http.MethodPut, pathCardInstance, body, nil)
	}
	if len(card.Buttons) > 0 {
		card = carddingtalk.WithoutButtons(card)
	}
	body, err := carddingtalk.UpdateBody(bizID, card)
	if err != nil {
		return err
	}
	return cl.call(ctx, "card_update", http.MethodPut, pathCardUpdate, body, nil)
}
