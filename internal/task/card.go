package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Card kinds (card.kind).
const (
	CardTask      = "task"       // one per round
	CardPage      = "page"       // a continuation page of a long reply
	CardApproval  = "approval"   // one per approval request
	CardConflict  = "conflict"   // one per put-back or undo that waits for a choice
	CardVerify    = "verify"     // setup verification
	CardReminder  = "reminder"   // the one-line completion reminder
	CardIDENotice = "ide_notice" // an IDE completion push
)

// CardInput registers a card the scheduler is about to send.
type CardInput struct {
	Kind       string
	TaskID     int64  // the task the card belongs to; 0 for verify and IDE cards
	RoundID    int64  // task cards: sets round.card_id
	ApprovalID int64  // approval cards: sets approval.card_id
	PutBackID  int64  // conflict cards: sets put_back.conflict_card_id
	IDESession string // IDE completion pushes
	Channel    string
	ChatID     string
}

// RegisterCard inserts a card row and links it to its round, approval or
// put-back in the same transaction, so a quoted reply can find the object
// from the platform message ID once the card is delivered
// (SetCardPlatformID). An object that already has a card keeps it and its
// ID is returned.
func (s *Store) RegisterCard(ctx context.Context, in CardInput) (int64, error) {
	var link, check string
	var object int64
	switch in.Kind {
	case CardTask:
		link, check, object = `UPDATE round SET card_id=? WHERE id=? AND card_id IS NULL`, `SELECT card_id FROM round WHERE id=?`, in.RoundID
	case CardApproval:
		link, check, object = `UPDATE approval SET card_id=? WHERE id=? AND card_id IS NULL`, `SELECT card_id FROM approval WHERE id=?`, in.ApprovalID
	case CardConflict:
		link, check, object = `UPDATE put_back SET conflict_card_id=? WHERE id=? AND conflict_card_id IS NULL`,
			`SELECT conflict_card_id FROM put_back WHERE id=?`, in.PutBackID
	case CardPage, CardVerify, CardReminder, CardIDENotice:
	default:
		return 0, fmt.Errorf("task: invalid card kind %q", in.Kind)
	}
	if check != "" && object == 0 {
		return 0, fmt.Errorf("task: %s card without its object", in.Kind)
	}
	var id int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		if check != "" {
			var existing sql.NullInt64
			if err := tx.QueryRowContext(ctx, check, object).Scan(&existing); err != nil {
				return notFound(err)
			}
			if existing.Valid {
				id = existing.Int64
				return nil
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO card (channel, kind, task_id, ide_session_id, chat_id, updated_at)
			VALUES (?, ?, NULLIF(?, 0), NULLIF(?, ''), ?, ?)`, in.Channel, in.Kind, in.TaskID, in.IDESession, in.ChatID, now)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		if link != "" {
			res, err := tx.ExecContext(ctx, link, id, object)
			return affectedOne(res, err)
		}
		return nil
	})
	return id, err
}

// SetCardPlatformID records the platform's identifier of a delivered card
// (Lark message_id, DingTalk cardBizId). The card renderer (task 12) calls
// it once the platform has the message.
func (s *Store) SetCardPlatformID(ctx context.Context, cardID int64, platformID string) error {
	if platformID == "" {
		return errors.New("task: empty platform id")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE card SET platform_id=?, updated_at=? WHERE id=?`, platformID, s.nowMs(), cardID)
	return notFoundIfNone(res, err)
}

// CardInfo is a card found by its platform message ID, with the object it
// shows.
type CardInfo struct {
	ID         int64
	Kind       string
	Channel    string
	ChatID     string
	TaskID     int64
	BindingID  int64 // the task's binding, 0 for cards without a task
	RoundID    int64 // task cards
	ApprovalID int64 // approval cards
	PutBackID  int64 // conflict cards
	IDESession string
}

// CardByPlatformID finds the card a quoted reply quotes. ErrNotFound when
// no card has that platform ID.
func (s *Store) CardByPlatformID(ctx context.Context, platformID string) (CardInfo, error) {
	var c CardInfo
	err := s.db.QueryRowContext(ctx, `SELECT c.id, c.kind, c.channel, c.chat_id, COALESCE(c.task_id, 0), COALESCE(t.binding_id, 0),
		COALESCE(c.ide_session_id, ''),
		COALESCE((SELECT id FROM round WHERE card_id = c.id), 0),
		COALESCE((SELECT id FROM approval WHERE card_id = c.id), 0),
		COALESCE((SELECT id FROM put_back WHERE conflict_card_id = c.id), 0)
		FROM card c LEFT JOIN task t ON t.id = c.task_id WHERE c.platform_id=?`, platformID).
		Scan(&c.ID, &c.Kind, &c.Channel, &c.ChatID, &c.TaskID, &c.BindingID, &c.IDESession, &c.RoundID, &c.ApprovalID, &c.PutBackID)
	return c, notFound(err)
}
