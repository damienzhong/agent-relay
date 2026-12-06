package task

import (
	"context"
	"database/sql"
	"time"
)

// AuditRetention is how long audit rows are kept (R6.4).
const AuditRetention = 90 * 24 * time.Hour

// Audit event types written by this package; the others in design「审计」
// (action_judged, file_sent, ...) are appended by their owners with
// AppendAudit.
const (
	AuditTaskCreated       = "task_created"
	AuditFollowUp          = "follow_up"
	AuditRoundRequeued     = "round_requeued"
	AuditApprovalRequested = "approval_requested"
	AuditApprovalDecided   = "approval_decided"
	AuditProxyExecuted     = "proxy_executed"
	AuditTaskStopped       = "task_stopped"
	AuditPutBackRequested  = "put_back_requested"
	AuditPutBackChoice     = "put_back_choice"
	AuditPutBackDone       = "put_back_done"
	AuditPutBackRolledBack = "put_back_rolled_back" // also failed, and undo records
	AuditUndoDone          = "undo_done"
	AuditSessionImported   = "session_imported"
	AuditLinePaused        = "line_paused"
	AuditLineResumed       = "line_resumed"
	AuditIntakePaused      = "intake_paused"
	AuditIntakeResumed     = "intake_resumed"
	AuditFileReceived      = "file_received" // RecordAttachment, direction in
	AuditFileSent          = "file_sent"     // RecordAttachment, direction out
)

// AuditEvent is one append-only audit row. Target must already be a
// redacted description (branch, remote name, path category, program and
// subcommand); never message text, full commands or file names.
type AuditEvent struct {
	At             time.Time // zero: the store clock
	Type           string
	Channel        string
	BindingID      int64
	TaskNumber     int64
	RoundID        int64
	RunID          int64
	Level          string
	RuleID         string
	Target         string
	Decision       string
	DecisionSource string
}

// AppendAudit appends one audit row.
func (s *Store) AppendAudit(ctx context.Context, ev AuditEvent) error {
	if ev.At.IsZero() {
		ev.At = s.now()
	}
	return s.inTx(ctx, func(tx *sql.Tx) error { return appendAudit(ctx, tx, ev.At.UnixMilli(), ev) })
}

// PurgeAudit deletes whole audit rows older than AuditRetention and returns
// how many were deleted. Rows are never updated (a trigger refuses UPDATE).
func (s *Store) PurgeAudit(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM audit_event WHERE at < ?`, s.now().Add(-AuditRetention).UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func appendAudit(ctx context.Context, tx *sql.Tx, at int64, ev AuditEvent) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_event (at, event_type, channel, binding_id, task_number, round_id, run_id,
		level, rule_id, target, decision, decision_source) VALUES (?, ?, NULLIF(?, ''), NULLIF(?, 0), NULLIF(?, 0), NULLIF(?, 0),
		NULLIF(?, 0), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''))`,
		at, ev.Type, ev.Channel, ev.BindingID, ev.TaskNumber, ev.RoundID, ev.RunID,
		ev.Level, ev.RuleID, ev.Target, ev.Decision, ev.DecisionSource)
	return err
}

// auditTask appends ev with the channel, binding and number of taskID.
func auditTask(ctx context.Context, tx *sql.Tx, now, taskID int64, ev AuditEvent) error {
	if err := tx.QueryRowContext(ctx, `SELECT channel, binding_id, number FROM task WHERE id=?`, taskID).
		Scan(&ev.Channel, &ev.BindingID, &ev.TaskNumber); err != nil {
		return err
	}
	return appendAudit(ctx, tx, now, ev)
}
