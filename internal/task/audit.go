package task

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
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
// The hash of the newest row deleted is kept (audit_anchor): the first row
// left links to it, so VerifyAudit tells a purge from a deletion.
func (s *Store) PurgeAudit(ctx context.Context) (int64, error) {
	var n int64
	cut := s.now().Add(-AuditRetention).UnixMilli()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var id int64
		var hash string
		err := tx.QueryRowContext(ctx, `SELECT id, entry_hash FROM audit_event WHERE at < ? AND entry_hash <> '' ORDER BY id DESC LIMIT 1`, cut).Scan(&id, &hash)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO audit_anchor (id, last_id, hash, updated_at) VALUES (1, ?, ?, ?)
 ON CONFLICT(id) DO UPDATE SET last_id=excluded.last_id, hash=excluded.hash, updated_at=excluded.updated_at WHERE excluded.last_id > audit_anchor.last_id`, id, hash, s.now().UnixMilli()); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM audit_event WHERE at < ?`, cut)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	return n, err
}

// auditHash is a row's entry_hash: sha256 over prev and the row's columns.
func auditHash(prev string, id, at int64, ev AuditEvent) string {
	h := sha256.New()
	for _, f := range []string{prev, strconv.FormatInt(id, 10), strconv.FormatInt(at, 10), ev.Type, ev.Channel, strconv.FormatInt(ev.BindingID, 10),
		strconv.FormatInt(ev.TaskNumber, 10), strconv.FormatInt(ev.RoundID, 10), strconv.FormatInt(ev.RunID, 10), ev.Level, ev.RuleID, ev.Target, ev.Decision, ev.DecisionSource} {
		h.Write([]byte(f))
		h.Write([]byte{0x1f})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func appendAudit(ctx context.Context, tx *sql.Tx, at int64, ev AuditEvent) error {
	// The row links to the newest one (the write transaction holds the
	// database: BEGIN IMMEDIATE), its id taken here so the hash covers it.
	var last int64
	var prev string
	err := tx.QueryRowContext(ctx, `SELECT id, entry_hash FROM audit_event ORDER BY id DESC LIMIT 1`).Scan(&last, &prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) {
		// Empty (all purged): link to the newest purged row.
		_ = tx.QueryRowContext(ctx, `SELECT last_id, hash FROM audit_anchor WHERE id=1`).Scan(&last, &prev)
	}
	id := last + 1
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_event (id, at, event_type, channel, binding_id, task_number, round_id, run_id,
		level, rule_id, target, decision, decision_source, prev_hash, entry_hash) VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, 0), NULLIF(?, 0), NULLIF(?, 0),
		NULLIF(?, 0), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), ?, ?)`,
		id, at, ev.Type, ev.Channel, ev.BindingID, ev.TaskNumber, ev.RoundID, ev.RunID,
		ev.Level, ev.RuleID, ev.Target, ev.Decision, ev.DecisionSource, prev, auditHash(prev, id, at, ev))
	return err
}

// AuditCheck is what VerifyAudit found.
type AuditCheck struct {
	Rows   int   `json:"rows"`   // audit rows kept
	Hashed int   `json:"hashed"` // of them, with a hash (written since the chain began)
	OK     bool  `json:"ok"`
	Broken int64 `json:"broken,omitempty"` // the first row that does not link
	// Why says how it broke, in the owner's words.
	Why string `json:"why,omitempty"`
	// Since is when the first hashed row was written (ms, 0: none).
	Since int64 `json:"since,omitempty"`
}

// VerifyAudit walks the audit rows in order and checks the hash chain:
// each hashed row's hash is recomputed and must be its own, and it must
// link to the row before it (the first one left to the newest purged
// row). A row without a hash after the chain began, a gap or a changed
// row breaks it. Read only.
func (s *Store) VerifyAudit(ctx context.Context) (AuditCheck, error) {
	var c AuditCheck
	var anchorID int64
	var anchor string
	err := s.db.QueryRowContext(ctx, `SELECT last_id, hash FROM audit_anchor WHERE id=1`).Scan(&anchorID, &anchor)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return c, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, event_type, COALESCE(channel,''), COALESCE(binding_id,0), COALESCE(task_number,0), COALESCE(round_id,0), COALESCE(run_id,0),
 COALESCE(level,''), COALESCE(rule_id,''), COALESCE(target,''), COALESCE(decision,''), COALESCE(decision_source,''), prev_hash, entry_hash FROM audit_event ORDER BY id`)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	c.OK = true
	var lastID int64
	var last string
	started := false
	fail := func(id int64, why string) {
		if c.OK {
			c.OK, c.Broken, c.Why = false, id, why
		}
	}
	for rows.Next() {
		var id, at int64
		var ev AuditEvent
		var prev, hash string
		if err := rows.Scan(&id, &at, &ev.Type, &ev.Channel, &ev.BindingID, &ev.TaskNumber, &ev.RoundID, &ev.RunID, &ev.Level, &ev.RuleID, &ev.Target, &ev.Decision, &ev.DecisionSource, &prev, &hash); err != nil {
			return c, err
		}
		c.Rows++
		switch {
		case hash == "" && started:
			fail(id, "有一条记录没有哈希，不是 AgentRelay 写的")
		case hash == "":
			// written before the chain began
		case hash != auditHash(prev, id, at, ev):
			fail(id, "有一条记录的内容和它的哈希对不上，被改过")
		case !started && prev != "" && !(prev == anchor && id == anchorID+1) && !(lastID > 0 && prev == last):
			fail(id, "最早的几条记录被删了（不是 90 天清理删的）")
		case started && (prev != last || id != lastID+1):
			fail(id, "中间有记录被删了")
		}
		if hash != "" {
			if !started {
				c.Since = at
			}
			started = true
			c.Hashed++
		}
		lastID, last = id, hash
	}
	return c, rows.Err()
}

// auditTask appends ev with the channel, binding and number of taskID.
func auditTask(ctx context.Context, tx *sql.Tx, now, taskID int64, ev AuditEvent) error {
	if err := tx.QueryRowContext(ctx, `SELECT channel, binding_id, number FROM task WHERE id=?`, taskID).
		Scan(&ev.Channel, &ev.BindingID, &ev.TaskNumber); err != nil {
		return err
	}
	return appendAudit(ctx, tx, now, ev)
}
