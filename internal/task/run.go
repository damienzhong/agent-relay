package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// RunState is the state a run ends in.
type RunState string

const (
	RunSucceeded         RunState = "succeeded"
	RunFailed            RunState = "failed"
	RunTimedOut          RunState = "timed_out"
	RunCancelled         RunState = "cancelled"
	RunInterrupted       RunState = "interrupted"
	RunPausedForApproval RunState = "paused_for_approval" // Kiro only
)

// Round states and not_done reasons.
const (
	RoundAccepted        = "accepted"
	RoundRunning         = "running"
	RoundWaitingApproval = "waiting_approval"
	RoundDone            = "done"
	RoundNotDone         = "not_done"
	RoundNeedsOwner      = "needs_owner"

	ReasonFailed      = "failed"
	ReasonTimedOut    = "timed_out"
	ReasonCancelled   = "cancelled"
	ReasonInterrupted = "interrupted"
)

const activeRound = `('accepted', 'running', 'waiting_approval')`

// Claim moves a pending run to running and its round to running. Only the
// caller that gets nil may start the process; the rest get ErrConflict.
func (s *Store) Claim(ctx context.Context, runID int64, pid int, procStartedAt time.Time) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		res, err := tx.ExecContext(ctx, `UPDATE run SET state='running', pid=?, proc_started_at=?, started_at=?
			WHERE id=? AND state='pending'`, pid, procStartedAt.UnixMilli(), now, runID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		var roundID, taskID int64
		if err := tx.QueryRowContext(ctx, `SELECT round_id, task_id FROM run WHERE id=?`, runID).Scan(&roundID, &taskID); err != nil {
			return err
		}
		res, err = tx.ExecContext(ctx, `UPDATE round SET state='running', started_at=COALESCE(started_at, ?)
			WHERE id=? AND state IN ('accepted', 'running')`, now, roundID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		if err := touch(ctx, tx, taskID, now); err != nil {
			return err
		}
		return settleClock(ctx, tx, roundID, now)
	})
}

// FinishInput is what the executor reports when its process is gone.
type FinishInput struct {
	State     RunState
	ErrorCode string // redacted error code, may be empty
	// NeedsOwner ends the round as needs_owner (login lost, CLI version or
	// config check failed) instead of mapping State.
	NeedsOwner bool
}

// Finished reports where the round ended up.
type Finished struct {
	RoundID     int64
	RoundState  string
	RoundReason string
	// ContinueRunID is the Kiro continuation run inserted because the
	// approval was decided while this run was still running.
	ContinueRunID int64
}

// FinishRun ends a running run and settles its round. A Kiro run that ends
// paused_for_approval leaves the round waiting_approval while the approval
// is pending; if it was already decided, the continuation run is inserted
// here (Decide does it when the decision comes after the pause).
func (s *Store) FinishRun(ctx context.Context, runID int64, in FinishInput) (Finished, error) {
	switch in.State {
	case RunSucceeded, RunFailed, RunTimedOut, RunCancelled, RunInterrupted, RunPausedForApproval:
	default:
		return Finished{}, fmt.Errorf("task: invalid final run state %q", in.State)
	}
	var out Finished
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		res, err := tx.ExecContext(ctx, `UPDATE run SET state=?, ended_at=?, error_code=NULLIF(?, '')
			WHERE id=? AND state='running'`, string(in.State), now, in.ErrorCode, runID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		var taskID int64
		var executor string
		var stopReason sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT r.id, r.task_id, r.reason, t.executor FROM run x
			JOIN round r ON r.id = x.round_id JOIN task t ON t.id = x.task_id
			WHERE x.id=?`, runID).Scan(&out.RoundID, &taskID, &stopReason, &executor); err != nil {
			return err
		}
		if err := touch(ctx, tx, taskID, now); err != nil {
			return err
		}
		if in.State == RunPausedForApproval && !stopReason.Valid {
			if Executor(executor) != Kiro {
				return fmt.Errorf("task: %s run cannot pause for approval", executor)
			}
			return finishPaused(ctx, tx, runID, now, &out)
		}
		out.RoundState, out.RoundReason = roundOutcome(in, stopReason)
		return endRound(ctx, tx, out.RoundID, out.RoundState, out.RoundReason, now)
	})
	return out, err
}

func finishPaused(ctx context.Context, tx *sql.Tx, runID, now int64, out *Finished) error {
	var approvalID int64
	var state string
	var source sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT id, state, source FROM approval WHERE run_id=? ORDER BY id DESC LIMIT 1`, runID).
		Scan(&approvalID, &state, &source)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		out.RoundState, out.RoundReason = RoundNotDone, ReasonFailed // paused without asking
		return endRound(ctx, tx, out.RoundID, out.RoundState, out.RoundReason, now)
	case err != nil:
		return err
	case state == "pending":
		out.RoundState = RoundWaitingApproval
		return settleClock(ctx, tx, out.RoundID, now)
	case source.String == string(SourceStop) || source.String == string(SourceRestart):
		out.RoundState, out.RoundReason = RoundNotDone, ReasonInterrupted
		if source.String == string(SourceStop) {
			out.RoundReason = ReasonCancelled
		}
		return endRound(ctx, tx, out.RoundID, out.RoundState, out.RoundReason, now)
	}
	if out.ContinueRunID, err = insertContinuation(ctx, tx, approvalID, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE round SET state='running' WHERE id=? AND state IN ('running', 'waiting_approval')`, out.RoundID); err != nil {
		return err
	}
	out.RoundState = RoundRunning
	return settleClock(ctx, tx, out.RoundID, now)
}

// roundOutcome maps a finished run to the round's final state. A stop or
// timeout requested earlier (round.reason already set) wins over the
// state the executor reports, unless the run succeeded anyway.
func roundOutcome(in FinishInput, stopReason sql.NullString) (state, reason string) {
	switch {
	case in.State == RunSucceeded:
		return RoundDone, ""
	case stopReason.Valid:
		return RoundNotDone, stopReason.String
	case in.NeedsOwner:
		return RoundNeedsOwner, ""
	default:
		return RoundNotDone, string(in.State)
	}
}

// endRound moves an active round to a final state, clears the stored prompt
// and stops its clock.
func endRound(ctx context.Context, tx *sql.Tx, roundID int64, state, reason string, now int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE round SET state=?, reason=NULLIF(?, ''), ended_at=?, prompt=NULL
		WHERE id=? AND state IN `+activeRound, state, reason, now, roundID)
	if err := affectedOne(res, err); err != nil {
		return err
	}
	return settleClock(ctx, tx, roundID, now)
}

// settleClock folds the running segment into elapsed_ms, then restarts the
// clock only if the round is active, has a running run and no pending
// approval. Call it after every transition that touches the round.
func settleClock(ctx context.Context, tx *sql.Tx, roundID, now int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE round SET elapsed_ms = elapsed_ms + MAX(0, ? - clock_started_at), clock_started_at = NULL
		WHERE id=? AND clock_started_at IS NOT NULL`, now, roundID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE round SET clock_started_at=? WHERE id=? AND state IN `+activeRound+`
		AND EXISTS (SELECT 1 FROM run WHERE run.round_id = round.id AND run.state='running')
		AND NOT EXISTS (SELECT 1 FROM approval WHERE approval.round_id = round.id AND approval.state='pending')`, now, roundID)
	return err
}

func touch(ctx context.Context, tx *sql.Tx, taskID, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE task SET last_activity_at=? WHERE id=?`, now, taskID)
	return err
}

func affectedOne(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}
