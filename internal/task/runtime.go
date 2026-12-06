package task

import (
	"context"
	"database/sql"
	"errors"
)

// Transitions the scheduler (task 11) needs besides the ones of task 2.

// ClaimEvent records the dedup key of an event whose handling changes no
// state (help, /status, /ws, a usage reply) with the given result. dup is
// true when the key was seen before; the caller then does nothing, so a
// redelivered event is not answered twice.
func (s *Store) ClaimEvent(ctx context.Context, dedupKey, kind, result string) (dup bool, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		ev, d, err := claimEvent(ctx, tx, dedupKey, kind, s.nowMs())
		if err != nil || d {
			dup = d
			return err
		}
		return finishEvent(ctx, tx, ev.id, result, 0, 0, 0)
	})
	return dup, err
}

// SetCopy records the task's copy once it exists: the executor's working
// directory (worktrees/<n> or copies/<n>/files) and, for git, the default
// branch commit it was made from. copy_state becomes ready.
func (s *Store) SetCopy(ctx context.Context, taskID int64, copyPath, baseCommit string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE task SET copy_path=?, base_commit=COALESCE(NULLIF(?, ''), base_commit), copy_state='ready'
		WHERE id=?`, copyPath, baseCommit, taskID)
	return notFoundIfNone(res, err)
}

// SetSession records the executor session the task's next run resumes.
func (s *Store) SetSession(ctx context.Context, taskID int64, sessionID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE task SET session_id=NULLIF(?, '') WHERE id=?`, sessionID, taskID)
	return notFoundIfNone(res, err)
}

// FailPending ends a pending run that never started a process (its copy
// could not be prepared, or the executor could not be started): the run is
// failed with errorCode and its round ends not_done(failed), or with the
// stop reason when a stop was requested. The task's next queued round is
// promoted in the same transaction. ErrConflict when the run is not pending.
func (s *Store) FailPending(ctx context.Context, runID int64, errorCode string) (Finished, error) {
	var out Finished
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var taskID int64
		var stopReason sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT r.id, r.task_id, r.reason FROM run x JOIN round r ON r.id = x.round_id
			WHERE x.id=? AND x.state='pending' AND r.state IN `+activeRound, runID).Scan(&out.RoundID, &taskID, &stopReason)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE run SET state='failed', ended_at=?, error_code=NULLIF(?, '') WHERE id=? AND state='pending'`,
			now, errorCode, runID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		if err := touch(ctx, tx, taskID, now); err != nil {
			return err
		}
		out.RoundState, out.RoundReason = RoundNotDone, ReasonFailed
		if stopReason.Valid {
			out.RoundReason = stopReason.String
		}
		out.Next, err = endRound(ctx, tx, out.RoundID, out.RoundState, out.RoundReason, now)
		return err
	})
	return out, err
}

// RetryFresh is the fallback when a run could not resume its session (the
// executor reported that the session is gone): the run ends failed with
// errorCode, the task forgets the session and the round gets a new pending
// run of the same kind, which starts a new session on the same copy
// (design「重启恢复」). The round stays in progress. ErrConflict when the run
// is not running or a stop or timeout was requested.
func (s *Store) RetryFresh(ctx context.Context, runID int64, errorCode string) (int64, error) {
	var next int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var roundID, taskID int64
		var kind string
		var stopReason sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT x.round_id, x.task_id, x.kind, r.reason FROM run x JOIN round r ON r.id = x.round_id
			WHERE x.id=? AND x.state='running' AND r.state IN ('accepted', 'running')`, runID).Scan(&roundID, &taskID, &kind, &stopReason)
		if errors.Is(err, sql.ErrNoRows) || err == nil && stopReason.Valid {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE run SET state='failed', ended_at=?, error_code=NULLIF(?, '') WHERE id=? AND state='running'`,
			now, errorCode, runID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		if err := stopClock(ctx, tx, roundID, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE task SET session_id=NULL, last_activity_at=? WHERE id=?`, now, taskID); err != nil {
			return err
		}
		if kind == RunKindApprovalContinue {
			kind = RunKindResume // the continuation is tied to its approval; a fresh session starts over
		}
		next, err = insertRun(ctx, tx, roundID, taskID, kind, now)
		return err
	})
	return next, err
}
