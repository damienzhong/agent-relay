package task

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Round limits (R5.3).
const (
	NoOutputLimit  = 30 * time.Minute // no executor output for this long: stuck
	RoundTimeLimit = 6 * time.Hour    // total run time above this: too long
)

// The round clock. active_ms is the run time folded so far. last_output_at
// is non-NULL exactly while the clock runs (a running run that is not held
// on an approval) and is the anchor of the running segment: every output
// line folds now-last_output_at into active_ms and moves the anchor to now,
// so the time since the last output is also the stuck time.

// startClock starts the clock at now when the round has a running run.
func startClock(ctx context.Context, tx *sql.Tx, roundID, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE round SET last_output_at=? WHERE id=? AND last_output_at IS NULL
		AND EXISTS (SELECT 1 FROM run WHERE run.round_id = round.id AND run.state='running')`, now, roundID)
	return err
}

// stopClock folds the running segment into active_ms and stops the clock.
func stopClock(ctx context.Context, tx *sql.Tx, roundID, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE round SET active_ms = active_ms + MAX(0, ? - last_output_at), last_output_at=NULL
		WHERE id=? AND last_output_at IS NOT NULL`, now, roundID)
	return err
}

// RecordOutput notes one executor output line (a Kiro stream-json line or a
// Codex app-server notification) of a running run. It does nothing while
// the clock is stopped. Callers may coalesce lines (for example once a
// second); that only shifts the stuck check by the same amount.
func (s *Store) RecordOutput(ctx context.Context, runID int64) error {
	now := s.nowMs()
	_, err := s.db.ExecContext(ctx, `UPDATE round SET active_ms = active_ms + MAX(0, ? - last_output_at), last_output_at=?
		WHERE id=(SELECT round_id FROM run WHERE id=? AND state='running') AND last_output_at IS NOT NULL`, now, now, runID)
	return err
}

// EnterApprovalWait stops the clock while a Codex turn is held on an
// approval request (the first one, or ones in the wait queue). Kiro never
// calls it: after a Kiro approval request the model keeps running and that
// time counts.
func (s *Store) EnterApprovalWait(ctx context.Context, runID int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		roundID, err := runningRound(ctx, tx, runID)
		if err != nil {
			return err
		}
		return stopClock(ctx, tx, roundID, s.nowMs())
	})
}

// LeaveApprovalWait restarts the clock once the Codex turn holds no
// approval request any more; last_output_at restarts at now.
func (s *Store) LeaveApprovalWait(ctx context.Context, runID int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		roundID, err := runningRound(ctx, tx, runID)
		if err != nil {
			return err
		}
		return startClock(ctx, tx, roundID, s.nowMs())
	})
}

func runningRound(ctx context.Context, tx *sql.Tx, runID int64) (int64, error) {
	var roundID int64
	err := tx.QueryRowContext(ctx, `SELECT round_id FROM run WHERE id=? AND state='running'`, runID).Scan(&roundID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrConflict
	}
	return roundID, err
}

// ActiveTime returns the round's run time at the current clock.
func (s *Store) ActiveTime(ctx context.Context, roundID int64) (time.Duration, error) {
	var ms int64
	err := s.db.QueryRowContext(ctx, `SELECT active_ms + CASE WHEN last_output_at IS NULL THEN 0 ELSE MAX(0, ? - last_output_at) END
		FROM round WHERE id=?`, s.nowMs(), roundID).Scan(&ms)
	return time.Duration(ms) * time.Millisecond, notFound(err)
}

// Timeout kinds.
const (
	TimeoutNoOutput = "no_output" // NoOutputLimit without output
	TimeoutTotal    = "total"     // over RoundTimeLimit
)

// TimedOutRound is an active round over one of the limits.
type TimedOutRound struct {
	RoundID int64
	TaskID  int64
	Kind    string // TimeoutNoOutput or TimeoutTotal
}

// TimedOutRounds lists the active rounds over a limit. The caller ends each
// with TimeOut, which takes the stop path with reason timed_out.
func (s *Store) TimedOutRounds(ctx context.Context) ([]TimedOutRound, error) {
	now := s.nowMs()
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id,
		CASE WHEN active_ms + CASE WHEN last_output_at IS NULL THEN 0 ELSE MAX(0, ? - last_output_at) END > ? THEN ?
		     ELSE ? END
		FROM round WHERE state IN `+activeRound+` AND reason IS NULL
		AND (active_ms + CASE WHEN last_output_at IS NULL THEN 0 ELSE MAX(0, ? - last_output_at) END > ?
		     OR (last_output_at IS NOT NULL AND ? - last_output_at >= ?))
		ORDER BY id`,
		now, RoundTimeLimit.Milliseconds(), TimeoutTotal, TimeoutNoOutput,
		now, RoundTimeLimit.Milliseconds(), now, NoOutputLimit.Milliseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TimedOutRound
	for rows.Next() {
		var r TimedOutRound
		if err := rows.Scan(&r.RoundID, &r.TaskID, &r.Kind); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
