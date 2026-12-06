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
	// path under the copy or the inbox, "copy/<path>" or "inbox/<path>".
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

// CopyCandidate is a task whose copy exists and whose last activity is
// older than the daily cleanup's cutoff (design「两种副本共用的规则」清理).
type CopyCandidate struct {
	TaskID        int64
	Number        int64
	Kind          string // git or plain
	WorkspacePath string // the workspace's real path (git: the repository)
	Branch        string // git
	BaseCommit    string // git
	LastActivity  time.Time
	// Busy: a round is accepted, running, waiting for approval or queued.
	Busy bool
	// UndoOpen: a put-back of the task can still be undone (done, within
	// its undo deadline, not undone).
	UndoOpen bool
}

const copyCandidateQuery = `SELECT t.id, t.number, w.kind, w.real_path, COALESCE(t.branch, ''), COALESCE(t.base_commit, ''),
	t.last_activity_at,
	EXISTS (SELECT 1 FROM round r WHERE r.task_id = t.id AND r.state IN ('queued', 'accepted', 'running', 'waiting_approval')),
	EXISTS (SELECT 1 FROM put_back p WHERE p.task_id = t.id AND p.kind = 'put_back' AND p.state = 'done' AND p.undo_deadline >= ?
		AND NOT EXISTS (SELECT 1 FROM put_back u WHERE u.undo_of = p.id AND u.state = 'done'))
	FROM task t JOIN workspace w ON w.id = t.workspace_id WHERE t.copy_state = 'ready'`

// CopyCandidates lists the tasks whose copy exists and whose last activity
// is before cutoff, oldest first.
func (s *Store) CopyCandidates(ctx context.Context, cutoff time.Time) ([]CopyCandidate, error) {
	rows, err := s.db.QueryContext(ctx, copyCandidateQuery+` AND t.last_activity_at < ? ORDER BY t.last_activity_at, t.id`,
		s.nowMs(), cutoff.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CopyCandidate
	for rows.Next() {
		c, err := scanCopyCandidate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CopyCandidateOf reads one task's candidate fields again (under the
// scheduler's copy lock, right before the cleanup decides). ErrNotFound
// when its copy is no longer ready.
func (s *Store) CopyCandidateOf(ctx context.Context, taskID int64) (CopyCandidate, error) {
	c, err := scanCopyCandidate(s.db.QueryRowContext(ctx, copyCandidateQuery+` AND t.id = ?`, s.nowMs(), taskID))
	return c, notFound(err)
}

func scanCopyCandidate(r interface{ Scan(...any) error }) (CopyCandidate, error) {
	var c CopyCandidate
	var last int64
	err := r.Scan(&c.TaskID, &c.Number, &c.Kind, &c.WorkspacePath, &c.Branch, &c.BaseCommit, &last, &c.Busy, &c.UndoOpen)
	c.LastActivity = time.UnixMilli(last)
	return c, err
}

// MarkCopyCleaned records that the daily cleanup removed the task's copy;
// the next round rebuilds it (git from the branch, plain from the
// workspace as it is then).
func (s *Store) MarkCopyCleaned(ctx context.Context, taskID int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE task SET copy_state='cleaned' WHERE id=? AND copy_state='ready'`, taskID)
	return affectedOne(res, err)
}
