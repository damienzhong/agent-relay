package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// RunLimit is the run-time budget of one round, excluding approval waits.
const RunLimit = 30 * time.Minute

// ErrNoActiveRound means there is nothing to stop on the task.
var ErrNoActiveRound = errors.New("task: no active round")

// StopResult tells the caller what is left to do after Stop.
type StopResult struct {
	RoundID int64
	Branch  string
	// RunsToCancel are running runs the executor must cancel; FinishRun on
	// them ends the round as not_done with the stop reason.
	RunsToCancel     []int64
	ExpiredApprovals []int64
	// RoundEnded is true when no process was running and the round ended now.
	RoundEnded bool
}

// Stop requests a stop of the task's active round with reason cancelled (the
// owner) or timed_out (the run limit). It writes cancel_requested_at,
// cancels pending runs, expires pending approvals with source stop, and ends
// the round at once when no run is running.
func (s *Store) Stop(ctx context.Context, taskID int64, reason string) (StopResult, error) {
	if reason != ReasonCancelled && reason != ReasonTimedOut {
		return StopResult{}, fmt.Errorf("task: invalid stop reason %q", reason)
	}
	var out StopResult
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		err := tx.QueryRowContext(ctx, `SELECT r.id, t.branch FROM round r JOIN task t ON t.id = r.task_id
			WHERE r.task_id=? AND r.state IN `+activeRound, taskID).Scan(&out.RoundID, &out.Branch)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoActiveRound
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE task SET cancel_requested_at=COALESCE(cancel_requested_at, ?), last_activity_at=?
			WHERE id=?`, now, now, taskID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE round SET reason=COALESCE(reason, ?) WHERE id=?`, reason, out.RoundID); err != nil {
			return err
		}
		pending, err := queryIDs(ctx, tx, `SELECT id FROM approval WHERE task_id=? AND state='pending' ORDER BY id`, taskID)
		if err != nil {
			return err
		}
		for _, id := range pending {
			applied, _, err := decideTx(ctx, tx, id, Expired, SourceStop, now)
			if err != nil {
				return err
			}
			if applied {
				out.ExpiredApprovals = append(out.ExpiredApprovals, id)
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE run SET state='cancelled', ended_at=? WHERE task_id=? AND state='pending'`, now, taskID); err != nil {
			return err
		}
		if out.RunsToCancel, err = queryIDs(ctx, tx, `SELECT id FROM run WHERE task_id=? AND state='running' ORDER BY id`, taskID); err != nil {
			return err
		}
		if len(out.RunsToCancel) > 0 {
			return settleClock(ctx, tx, out.RoundID, now)
		}
		out.RoundEnded = true
		return endRound(ctx, tx, out.RoundID, RoundNotDone, reason, now)
	})
	return out, err
}

// Elapsed returns the round's accumulated run time at the current clock.
func (s *Store) Elapsed(ctx context.Context, roundID int64) (time.Duration, error) {
	var ms int64
	err := s.db.QueryRowContext(ctx, `SELECT elapsed_ms + CASE WHEN clock_started_at IS NULL THEN 0
		ELSE MAX(0, ? - clock_started_at) END FROM round WHERE id=?`, s.nowMs(), roundID).Scan(&ms)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return time.Duration(ms) * time.Millisecond, err
}

// RoundsOverLimit returns the active rounds whose run time exceeds limit
// (normally RunLimit). The caller stops them with reason timed_out.
func (s *Store) RoundsOverLimit(ctx context.Context, limit time.Duration) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM round WHERE state IN `+activeRound+`
		AND elapsed_ms + CASE WHEN clock_started_at IS NULL THEN 0 ELSE MAX(0, ? - clock_started_at) END > ?
		ORDER BY id`, s.nowMs(), limit.Milliseconds())
	if err != nil {
		return nil, err
	}
	return scanIDs(rows)
}

// Recovered is the result of Recover.
type Recovered struct {
	Interrupted      []int64 // runs that were running and are now interrupted
	ExpiredApprovals []int64
	// PendingRuns may be started once each; Claim still decides who starts.
	PendingRuns []int64
}

// Recover runs once at startup, after leftover processes are reaped: running
// runs become interrupted, pending approvals expire with source restart, and
// active rounds left without a pending or running run end as
// not_done(interrupted). Nothing is restarted here.
func (s *Store) Recover(ctx context.Context) (Recovered, error) {
	var out Recovered
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var err error
		if out.Interrupted, err = queryIDs(ctx, tx, `SELECT id FROM run WHERE state='running' ORDER BY id`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE run SET state='interrupted', ended_at=? WHERE state='running'`, now); err != nil {
			return err
		}
		pending, err := queryIDs(ctx, tx, `SELECT id FROM approval WHERE state='pending' ORDER BY id`)
		if err != nil {
			return err
		}
		for _, id := range pending {
			applied, _, err := decideTx(ctx, tx, id, Expired, SourceRestart, now)
			if err != nil {
				return err
			}
			if applied {
				out.ExpiredApprovals = append(out.ExpiredApprovals, id)
			}
		}
		orphans, err := queryIDs(ctx, tx, `SELECT id FROM round WHERE state IN `+activeRound+`
			AND NOT EXISTS (SELECT 1 FROM run WHERE run.round_id = round.id AND run.state IN ('pending', 'running'))`)
		if err != nil {
			return err
		}
		for _, id := range orphans {
			if err := endRound(ctx, tx, id, RoundNotDone, ReasonInterrupted, now); err != nil {
				return err
			}
		}
		out.PendingRuns, err = queryIDs(ctx, tx, `SELECT id FROM run WHERE state='pending' ORDER BY id`)
		return err
	})
	return out, err
}

func queryIDs(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return scanIDs(rows)
}

func scanIDs(rows *sql.Rows) ([]int64, error) {
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
