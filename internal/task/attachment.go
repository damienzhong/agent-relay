package task

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// Attachment directions and states (attachment.direction, .state).
const (
	AttachmentIn  = "in"  // the owner's file, saved in the task's inbox
	AttachmentOut = "out" // a file the AI's reply named, sent or refused

	AttachmentSaved   = "saved"
	AttachmentSent    = "sent"
	AttachmentRefused = "refused"
)

// AttachmentRecord is one file received or sent (R5.14).
type AttachmentRecord struct {
	TaskID    int64
	RoundID   int64
	Direction string // AttachmentIn or AttachmentOut
	Kind      string // image or file
	// ResourceID is the platform's resource key of a received file, or
	// the message a sent file went out in.
	ResourceID string
	// RelPath: in, the name in inbox/<n>/ (<round>-<seq>-<name>); out, the
	// path under the workspace or the inbox, "workspace/<path>" or "inbox/<path>"
	// ("copy/<path>" in rows written before task 23).
	// Empty for a refused file that has none.
	RelPath string
	Size    int64
	SHA256  string
	State   string // AttachmentSaved, AttachmentSent or AttachmentRefused
	Reason  string // why it was refused, a code
}

// RecordAttachments writes the attachment rows and their audit events in
// one transaction: file_received or file_sent with the kind and size only,
// never the name (design「审计」); a refusal's reason is the rule ID.
func (s *Store) RecordAttachments(ctx context.Context, recs []AttachmentRecord) error {
	for _, a := range recs {
		if a.Direction != AttachmentIn && a.Direction != AttachmentOut {
			return fmt.Errorf("task: attachment direction %q", a.Direction)
		}
	}
	if len(recs) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		for _, a := range recs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO attachment (task_id, round_id, direction, kind, resource_id, rel_path, size,
				sha256, state, reason, created_at) VALUES (?, NULLIF(?, 0), ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				a.TaskID, a.RoundID, a.Direction, a.Kind, a.ResourceID, a.RelPath, a.Size, a.SHA256, a.State, a.Reason, now); err != nil {
				return err
			}
			typ := AuditFileReceived
			if a.Direction == AttachmentOut {
				typ = AuditFileSent
			}
			if err := auditTask(ctx, tx, now, a.TaskID, AuditEvent{Type: typ, RoundID: a.RoundID, RuleID: a.Reason,
				Target: fmt.Sprintf("%s size=%d", a.Kind, a.Size), Decision: a.State}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Attachments lists the round's attachment rows of one direction, in the
// order they were recorded.
func (s *Store) Attachments(ctx context.Context, roundID int64, direction string) ([]AttachmentRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id, COALESCE(round_id, 0), direction, kind, resource_id, rel_path, size, sha256,
		state, reason FROM attachment WHERE round_id=? AND direction=? ORDER BY id`, roundID, direction)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AttachmentRecord
	for rows.Next() {
		var a AttachmentRecord
		if err := rows.Scan(&a.TaskID, &a.RoundID, &a.Direction, &a.Kind, &a.ResourceID, &a.RelPath, &a.Size, &a.SHA256,
			&a.State, &a.Reason); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CardPlatformID returns the platform ID of a delivered card, "" while the
// card renderer has not recorded one.
func (s *Store) CardPlatformID(ctx context.Context, cardID int64) (string, error) {
	var id sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT platform_id FROM card WHERE id=?`, cardID).Scan(&id)
	return id.String, notFound(err)
}

// IdleTask is a task for the daily cleanup of what AgentRelay keeps per
// task (design「附件」收件目录: 7 days without a new round).
type IdleTask struct {
	TaskID       int64
	Number       int64
	LastActivity time.Time
	// Busy: a round is accepted, running, waiting for approval or queued.
	Busy bool
}

const idleTaskQuery = `SELECT t.id, t.number, t.last_activity_at,
	EXISTS (SELECT 1 FROM round r WHERE r.task_id = t.id AND r.state IN ('queued', 'accepted', 'running', 'waiting_approval'))
	FROM task t`

// IdleTasks lists the tasks whose last activity is before cutoff and that
// have no round in progress or queued, oldest first.
func (s *Store) IdleTasks(ctx context.Context, cutoff time.Time) ([]IdleTask, error) {
	rows, err := s.db.QueryContext(ctx, idleTaskQuery+` WHERE t.last_activity_at < ?
		AND NOT EXISTS (SELECT 1 FROM round r WHERE r.task_id = t.id AND r.state IN ('queued', 'accepted', 'running', 'waiting_approval'))
		ORDER BY t.last_activity_at, t.id`, cutoff.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IdleTask
	for rows.Next() {
		it, err := scanIdleTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// IdleTaskOf reads one task's fields again (under the scheduler's inbox
// lock, right before the cleanup decides).
func (s *Store) IdleTaskOf(ctx context.Context, taskID int64) (IdleTask, error) {
	it, err := scanIdleTask(s.db.QueryRowContext(ctx, idleTaskQuery+` WHERE t.id = ?`, taskID))
	return it, notFound(err)
}

func scanIdleTask(r interface{ Scan(...any) error }) (IdleTask, error) {
	var it IdleTask
	var last int64
	err := r.Scan(&it.TaskID, &it.Number, &last, &it.Busy)
	it.LastActivity = time.UnixMilli(last)
	return it, err
}
