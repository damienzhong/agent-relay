package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Proxy action kinds and states (proxy_action).
const (
	ProxyPush = "push"
	ProxyPR   = "pr"

	ProxyRunning   = "running"
	ProxySucceeded = "succeeded"
	ProxyFailed    = "failed"
	ProxyUnknown   = "unknown" // was running at a restart; never retried
)

// ProxyInput is a push or PR that PushProxy is about to run outside the
// sandbox.
type ProxyInput struct {
	ApprovalID int64 // the round grant (the approval that approved this round)
	Kind       string
	Remote     string // remote name, not its URL
	Branch     string
}

// StartProxy records a running proxy_action. The approval must be the
// current grant of its round and the round still active (a replayed round
// lost its grant); otherwise ErrConflict and nothing runs.
func (s *Store) StartProxy(ctx context.Context, in ProxyInput) (int64, error) {
	if in.Kind != ProxyPush && in.Kind != ProxyPR {
		return 0, fmt.Errorf("task: invalid proxy kind %q", in.Kind)
	}
	var id int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var taskID, roundID int64
		err := tx.QueryRowContext(ctx, `SELECT a.task_id, a.round_id FROM approval a JOIN round r ON r.id = a.round_id
			WHERE a.id=? AND a.state='approved' AND r.grant_approval_id = a.id AND r.state IN `+activeRound+` AND r.reason IS NULL`, in.ApprovalID).Scan(&taskID, &roundID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO proxy_action (task_id, round_id, approval_id, kind, remote, branch, state, started_at)
			VALUES (?, ?, ?, ?, ?, ?, 'running', ?)`, taskID, roundID, in.ApprovalID, in.Kind, in.Remote, in.Branch, now)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		return touch(ctx, tx, taskID, now)
	})
	return id, err
}

// FinishProxy records the result of a running proxy action (redacted: the
// PR link or an error code) and audits proxy_executed. ErrConflict when it
// is no longer running (for example marked unknown by a restart).
func (s *Store) FinishProxy(ctx context.Context, proxyID int64, succeeded bool, result string) error {
	state := ProxyFailed
	if succeeded {
		state = ProxySucceeded
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		res, err := tx.ExecContext(ctx, `UPDATE proxy_action SET state=?, result=?, ended_at=? WHERE id=? AND state='running'`,
			state, result, now, proxyID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		return auditProxy(ctx, tx, now, proxyID, state)
	})
}

// auditProxy appends proxy_executed. The branch is written as ar/<n>: its
// summary comes from the owner's first message (design「审计」).
func auditProxy(ctx context.Context, tx *sql.Tx, now, proxyID int64, state string) error {
	var taskID, roundID, number int64
	var kind, remote string
	if err := tx.QueryRowContext(ctx, `SELECT p.task_id, p.round_id, p.kind, p.remote, t.number FROM proxy_action p
		JOIN task t ON t.id = p.task_id WHERE p.id=?`, proxyID).Scan(&taskID, &roundID, &kind, &remote, &number); err != nil {
		return err
	}
	return auditTask(ctx, tx, now, taskID, AuditEvent{Type: AuditProxyExecuted, RoundID: roundID,
		Target: fmt.Sprintf("%s %s ar/%d", kind, remote, number), Decision: state})
}
