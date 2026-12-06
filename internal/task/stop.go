package task

import (
	"context"
	"database/sql"
	"errors"
)

// ErrNothingToStop means the task has no active or queued round
// ("现在没有在跑的任务").
var ErrNothingToStop = errors.New("task: nothing to stop")

// StopInput is the owner's stop (R5.7) of a resolved target task.
type StopInput struct {
	DedupKey  string // platform message or callback id; empty for internal callers
	BindingID int64  // the chat asking; other chats' tasks are not found
	TaskID    int64
}

// StopResult tells the caller what is left to do after a stop.
type StopResult struct {
	Duplicate bool
	Number    int64
	Branch    string // empty for plain workspaces
	// RoundID is the active round, 0 when only queued rounds were cancelled.
	RoundID int64
	// RunsToCancel are running runs the executor must cancel; once the
	// processes are reaped, FinishRun records them as cancelled (or
	// timed_out) whatever state is reported.
	RunsToCancel     []int64
	ExpiredApprovals []int64
	CancelledQueued  int     // queued rounds ended as not_done(cancelled)
	QueuedRounds     []int64 // their IDs, for their cards
	RoundEnded       bool    // the active round ended at once (no process was running)
	// Next is the queued round a timeout promoted when the round ended at
	// once (a stop cancels the queued rounds first, so it promotes none).
	Next Promotion
}

// Stop stops everything on the task in one transaction: cancel_requested_at
// is written, queued rounds become not_done(cancelled), and the active round
// takes the stop path: pending approvals expire with source stop, pending
// runs are cancelled, running runs are returned for the executor to cancel,
// and the round ends at once when nothing runs. Queued rounds are cancelled
// first, so nothing is promoted.
func (s *Store) Stop(ctx context.Context, in StopInput) (StopResult, error) {
	var out StopResult
	var outcome error
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var evID int64
		if in.DedupKey != "" {
			ev, dup, err := claimEvent(ctx, tx, in.DedupKey, "stop", now)
			if err != nil {
				return err
			}
			if dup {
				out.Duplicate = true
				return nil
			}
			evID = ev.id
		}
		t, err := loadTask(ctx, tx, in.TaskID)
		if err == nil && t.bindingID != in.BindingID {
			err = ErrNotFound // other chats' tasks are invisible here
		}
		switch {
		case errors.Is(err, ErrNotFound):
			outcome = ErrNotFound
		case err != nil:
			return err
		default:
			out.Number, out.Branch = t.number, t.branch
			if outcome, err = stopTask(ctx, tx, t.id, now, &out); err != nil {
				return err
			}
		}
		if evID == 0 {
			return nil
		}
		result, taskID := ResultApplied, t.id
		if outcome != nil {
			result = ResultRejected
		}
		if errors.Is(outcome, ErrNotFound) {
			taskID = 0
		}
		return finishEvent(ctx, tx, evID, result, taskID, out.RoundID, 0)
	})
	if err != nil {
		return StopResult{}, err
	}
	return out, outcome
}

func stopTask(ctx context.Context, tx *sql.Tx, taskID, now int64, out *StopResult) (error, error) {
	queued, err := queryIDs(ctx, tx, `SELECT id FROM round WHERE task_id=? AND state='queued' ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	err = tx.QueryRowContext(ctx, `SELECT id FROM round WHERE task_id=? AND state IN `+activeRound, taskID).Scan(&out.RoundID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if len(queued) == 0 && out.RoundID == 0 {
		return ErrNothingToStop, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task SET cancel_requested_at=?, last_activity_at=? WHERE id=?`, now, now, taskID); err != nil {
		return nil, err
	}
	for _, id := range queued {
		res, err := tx.ExecContext(ctx, `UPDATE round SET state='not_done', reason='cancelled', ended_at=?, prompt=NULL
			WHERE id=? AND state='queued'`, now, id)
		if err := affectedOne(res, err); err != nil {
			return nil, err
		}
		out.CancelledQueued++
		out.QueuedRounds = append(out.QueuedRounds, id)
	}
	if out.RoundID != 0 {
		if err := stopRound(ctx, tx, out.RoundID, ReasonCancelled, now, out); err != nil {
			return nil, err
		}
	}
	return nil, auditTask(ctx, tx, now, taskID, AuditEvent{Type: AuditTaskStopped, RoundID: out.RoundID,
		Decision: ReasonCancelled, DecisionSource: "owner"})
}

// stopRound is the stop path of one active round with reason cancelled or
// timed_out.
func stopRound(ctx context.Context, tx *sql.Tx, roundID int64, reason string, now int64, out *StopResult) error {
	if _, err := tx.ExecContext(ctx, `UPDATE round SET reason=COALESCE(reason, ?) WHERE id=?`, reason, roundID); err != nil {
		return err
	}
	pending, err := queryIDs(ctx, tx, `SELECT id FROM approval WHERE round_id=? AND state='pending' ORDER BY id`, roundID)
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
	if _, err := tx.ExecContext(ctx, `UPDATE run SET state='cancelled', ended_at=? WHERE round_id=? AND state='pending'`, now, roundID); err != nil {
		return err
	}
	if out.RunsToCancel, err = queryIDs(ctx, tx, `SELECT id FROM run WHERE round_id=? AND state='running' ORDER BY id`, roundID); err != nil {
		return err
	}
	if len(out.RunsToCancel) > 0 {
		return nil
	}
	var stored string
	if err := tx.QueryRowContext(ctx, `SELECT reason FROM round WHERE id=?`, roundID).Scan(&stored); err != nil {
		return err
	}
	out.RoundEnded = true
	out.Next, err = endRound(ctx, tx, roundID, RoundNotDone, stored, now)
	return err
}

// TimeOut ends an active round over a limit (TimedOutRounds) by the stop
// path with reason timed_out. Unlike the owner's Stop it leaves the task's
// queued rounds alone; the next one is promoted when the round ends.
func (s *Store) TimeOut(ctx context.Context, roundID int64) (StopResult, error) {
	var out StopResult
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var taskID int64
		err := tx.QueryRowContext(ctx, `SELECT task_id FROM round WHERE id=? AND state IN `+activeRound+` AND reason IS NULL`, roundID).Scan(&taskID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		out.RoundID = roundID
		if err := stopRound(ctx, tx, roundID, ReasonTimedOut, now, &out); err != nil {
			return err
		}
		return auditTask(ctx, tx, now, taskID, AuditEvent{Type: AuditTaskStopped, RoundID: roundID,
			Decision: ReasonTimedOut, DecisionSource: "timeout"})
	})
	return out, err
}
