package card

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Delivery states (card.delivery_state).
const (
	StatePending  = "pending"  // the wanted revision is not sent yet
	StateSent     = "sent"     // the wanted revision is on the platform
	StateRetrying = "retrying" // the last attempt failed; it is retried
	StateFailed   = "failed"   // given up: rejected, or failing for a day; a new revision tries again
	StateUnknown  = "unknown"  // Lark: whether the card was created is unknown and the send can no longer be retried safely
	StateExpired  = "expired"  // Lark: too old to update; the change went out as a text reply
)

// cardRow is a card's delivery columns.
type cardRow struct {
	channel  string
	kind     string
	taskID   int64
	session  string
	platform string
	chatID   string
	desired  int64
	sent     int64
	state    string
	content  string
}

var errNoCard = errors.New("card: no such card")

func loadCard(ctx context.Context, db *sql.DB, id int64) (cardRow, error) {
	var r cardRow
	err := db.QueryRowContext(ctx, `SELECT channel, kind, COALESCE(task_id, 0), COALESCE(ide_session_id, ''), COALESCE(platform_id, ''),
		chat_id, desired_rev, sent_rev, delivery_state, content FROM card WHERE id=?`, id).
		Scan(&r.channel, &r.kind, &r.taskID, &r.session, &r.platform, &r.chatID, &r.desired, &r.sent, &r.state, &r.content)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errNoCard
	}
	return r, err
}

// saveWanted records a new wanted revision and what it shows.
func saveWanted(ctx context.Context, db *sql.DB, id, desired int64, content string, now int64) error {
	_, err := db.ExecContext(ctx, `UPDATE card SET content=?, desired_rev=?, delivery_state=?, updated_at=? WHERE id=?`,
		content, desired, StatePending, now, id)
	return err
}

// saveDelivery records a delivery outcome: the revision now on the
// platform, the state and the content (it carries the send's metadata).
func saveDelivery(ctx context.Context, db *sql.DB, id, sent int64, state, content string, now int64) error {
	_, err := db.ExecContext(ctx, `UPDATE card SET sent_rev=MAX(sent_rev, ?), delivery_state=?, content=?, updated_at=? WHERE id=?`,
		sent, state, content, now, id)
	return err
}

// undelivered lists the cards with a wanted revision not sent that are
// still being tried.
func undelivered(ctx context.Context, db *sql.DB) ([]int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT id FROM card WHERE desired_rev > sent_rev AND delivery_state IN (?, ?) ORDER BY id`,
		StatePending, StateRetrying)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func cardByPlatform(ctx context.Context, db *sql.DB, platformID string) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `SELECT id FROM card WHERE platform_id=?`, platformID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errNoCard
	}
	return id, err
}

// taskCardOf is the task card of a round (round.card_id).
func taskCardOf(ctx context.Context, db *sql.DB, roundID int64) (int64, error) {
	var id sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT card_id FROM round WHERE id=?`, roundID).Scan(&id); err != nil {
		return 0, fmt.Errorf("card: round %d: %w", roundID, err)
	}
	return id.Int64, nil
}
