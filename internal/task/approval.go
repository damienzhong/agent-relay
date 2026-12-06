package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ApprovalTTL is how long an approval waits before it expires as declined.
const ApprovalTTL = 30 * time.Minute

// Decision is the final state of an approval.
type Decision string

const (
	Approved Decision = "approved"
	Declined Decision = "declined"
	Expired  Decision = "expired" // timeout counts as declined; stop and restart end the round
)

// Source says who decided an approval.
type Source string

const (
	SourceButton  Source = "button"
	SourceReply   Source = "reply"
	SourceTimeout Source = "timeout"
	SourceStop    Source = "stop"
	SourceRestart Source = "restart"
)

// ApprovalInput is an "ask first" action reported by a running run.
type ApprovalInput struct {
	RunID             int64
	Fingerprint       string
	RuleID            string
	Summary           string // redacted
	ExecutorRequestID string // Codex JSON-RPC id
	ExecutorItemID    string // Codex itemId
}

// RequestApproval inserts a pending approval expiring after ApprovalTTL and
// moves the round to waiting_approval, which pauses the round clock. It
// returns ErrConflict when the run is not running or a stop is in progress.
func (s *Store) RequestApproval(ctx context.Context, in ApprovalInput) (int64, error) {
	var id int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var taskID, roundID int64
		var runState string
		var stopReason sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT x.task_id, x.round_id, x.state, r.reason FROM run x
			JOIN round r ON r.id = x.round_id WHERE x.id=?`, in.RunID).Scan(&taskID, &roundID, &runState, &stopReason); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if runState != "running" || stopReason.Valid {
			return ErrConflict
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO approval (task_id, round_id, run_id, executor_request_id, executor_item_id,
			fingerprint, rule_id, summary, state, expires_at, created_at)
			VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, 'pending', ?, ?)`,
			taskID, roundID, in.RunID, in.ExecutorRequestID, in.ExecutorItemID, in.Fingerprint, in.RuleID, in.Summary,
			now+ApprovalTTL.Milliseconds(), now)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		res, err = tx.ExecContext(ctx, `UPDATE round SET state='waiting_approval' WHERE id=? AND state IN ('running', 'waiting_approval')`, roundID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		if err := touch(ctx, tx, taskID, now); err != nil {
			return err
		}
		return settleClock(ctx, tx, roundID, now)
	})
	return id, err
}

// DecideInput is a button, reply or timeout decision. DedupKey is the
// platform callback or message id when there is one.
type DecideInput struct {
	ApprovalID int64
	Decision   Decision
	Source     Source
	DedupKey   string
}

// Decided reports the approval after a decision attempt. Applied is true
// only for the one caller whose conditional update won; everyone else sees
// the winner's State and Source.
type Decided struct {
	Applied       bool
	Duplicate     bool
	State         Decision
	Source        Source
	ContinueRunID int64 // Kiro continuation run inserted by this call
}

// Decide applies the first decision on a pending approval. The winner, in
// the same transaction, marks the decision for a Codex reply or inserts the
// Kiro continuation run (approval_id is unique). For Kiro, an approved
// approval is itself the one-time grant consumed by ConsumeGrant.
func (s *Store) Decide(ctx context.Context, in DecideInput) (Decided, error) {
	switch {
	case (in.Source == SourceButton || in.Source == SourceReply) && (in.Decision == Approved || in.Decision == Declined):
	case in.Source == SourceTimeout && in.Decision == Expired:
	default:
		return Decided{}, fmt.Errorf("task: invalid decision %q from %q", in.Decision, in.Source)
	}
	var out Decided
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var evID int64
		if in.DedupKey != "" {
			ev, dup, err := recordEvent(ctx, tx, in.DedupKey, "decision", now)
			if err != nil {
				return err
			}
			if dup {
				out.Duplicate = true
				return loadDecision(ctx, tx, in.ApprovalID, &out)
			}
			evID = ev.id
		}
		var err error
		out.Applied, out.ContinueRunID, err = decideTx(ctx, tx, in.ApprovalID, in.Decision, in.Source, now)
		if err != nil {
			return err
		}
		if err := loadDecision(ctx, tx, in.ApprovalID, &out); err != nil {
			return err
		}
		if evID != 0 {
			result := resultStale
			if out.Applied {
				result = resultDecided
			}
			var taskID int64
			if err := tx.QueryRowContext(ctx, `SELECT task_id FROM approval WHERE id=?`, in.ApprovalID).Scan(&taskID); err != nil {
				return err
			}
			return finishEvent(ctx, tx, evID, result, taskID, nil, in.ApprovalID)
		}
		return nil
	})
	return out, err
}

func loadDecision(ctx context.Context, tx *sql.Tx, approvalID int64, out *Decided) error {
	var state string
	var source sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT state, source FROM approval WHERE id=?`, approvalID).Scan(&state, &source); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	out.State, out.Source = Decision(state), Source(source.String)
	return nil
}

// decideTx is the single conditional update shared by buttons, replies,
// timeouts, stop and restart. Stop and restart only expire the approval;
// their callers end the round.
func decideTx(ctx context.Context, tx *sql.Tx, approvalID int64, d Decision, src Source, now int64) (applied bool, continueRunID int64, err error) {
	res, err := tx.ExecContext(ctx, `UPDATE approval SET state=?, decided_at=?, source=? WHERE id=? AND state='pending'`,
		string(d), now, string(src), approvalID)
	if err := affectedOne(res, err); err != nil {
		if errors.Is(err, ErrConflict) {
			return false, 0, nil
		}
		return false, 0, err
	}
	if src == SourceStop || src == SourceRestart {
		return true, 0, nil
	}
	var executor, runState string
	var roundID, taskID int64
	if err := tx.QueryRowContext(ctx, `SELECT t.executor, x.state, a.round_id, a.task_id FROM approval a
		JOIN task t ON t.id = a.task_id JOIN run x ON x.id = a.run_id WHERE a.id=?`, approvalID).
		Scan(&executor, &runState, &roundID, &taskID); err != nil {
		return false, 0, err
	}
	switch {
	case Executor(executor) == Codex && runState == "running":
		if _, err := tx.ExecContext(ctx, `UPDATE approval SET reply_pending=1 WHERE id=?`, approvalID); err != nil {
			return false, 0, err
		}
	case Executor(executor) == Kiro && runState == string(RunPausedForApproval):
		if continueRunID, err = insertContinuation(ctx, tx, approvalID, now); err != nil {
			return false, 0, err
		}
		// Kiro still running: only the decision is stored; FinishRun with
		// paused_for_approval inserts the continuation run.
	}
	if _, err := tx.ExecContext(ctx, `UPDATE round SET state='running' WHERE id=? AND state='waiting_approval'
		AND NOT EXISTS (SELECT 1 FROM approval WHERE round_id=? AND state='pending')`, roundID, roundID); err != nil {
		return false, 0, err
	}
	if err := touch(ctx, tx, taskID, now); err != nil {
		return false, 0, err
	}
	return true, continueRunID, settleClock(ctx, tx, roundID, now)
}

// insertContinuation inserts the Kiro run that continues after a decision.
// The unique run.approval_id makes a second insert a no-op (returns 0).
func insertContinuation(ctx context.Context, tx *sql.Tx, approvalID, now int64) (int64, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO run (round_id, task_id, kind, approval_id, state, created_at)
		SELECT round_id, task_id, 'approval_continue', id, 'pending', ? FROM approval WHERE id=?
		ON CONFLICT(approval_id) DO NOTHING`, now, approvalID)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return 0, err
	}
	return res.LastInsertId()
}

// TakeReply hands a Codex decision to the executor exactly once. ok is false
// when there is nothing to send or another caller already took it.
func (s *Store) TakeReply(ctx context.Context, approvalID int64) (d Decision, ok bool, err error) {
	var state string
	err = s.db.QueryRowContext(ctx, `UPDATE approval SET reply_pending=0 WHERE id=? AND reply_pending=1 RETURNING state`, approvalID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return Decision(state), true, nil
}

// ConsumeGrant uses the approved, unused approval for this exact action
// once. A second call with the same fingerprint, or any other fingerprint,
// returns false.
func (s *Store) ConsumeGrant(ctx context.Context, taskID int64, fingerprint string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE approval SET grant_used_at=? WHERE id=(SELECT id FROM approval
		WHERE task_id=? AND fingerprint=? AND state='approved' AND grant_used_at IS NULL LIMIT 1) AND grant_used_at IS NULL`,
		s.nowMs(), taskID, fingerprint)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
