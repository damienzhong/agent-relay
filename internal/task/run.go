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

// Run kinds.
const (
	RunKindStart            = "start"             // first run of a message task
	RunKindResume           = "resume"            // a follow-up round (or the first round of an imported session)
	RunKindApprovalContinue = "approval_continue" // Kiro after a decision
	RunKindReplay           = "replay"            // the round's one replay after a restart
)

// Round states and not_done reasons.
const (
	RoundQueued          = "queued"
	RoundAccepted        = "accepted"
	RoundRunning         = "running"
	RoundWaitingApproval = "waiting_approval"
	RoundDone            = "done"
	RoundNotDone         = "not_done"
	RoundNeedsOwner      = "needs_owner"

	ReasonFailed        = "failed"
	ReasonTimedOut      = "timed_out"
	ReasonCancelled     = "cancelled"
	ReasonInterrupted   = "interrupted"
	ReasonInvalidConfig = "invalid_config"
)

const activeRound = `('accepted', 'running', 'waiting_approval')`

func insertRun(ctx context.Context, tx *sql.Tx, roundID, taskID int64, kind string, now int64) (int64, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO run (round_id, task_id, kind, state, created_at) VALUES (?, ?, ?, 'pending', ?)`,
		roundID, taskID, kind, now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Promotion is a queued round moved to accepted with a new pending run.
type Promotion struct {
	RoundID int64
	RunID   int64
}

// promoteNext moves the task's earliest queued round (lowest ID) to
// accepted and inserts its pending run, when the task has no active round
// and its line is active. It is called in the same transaction as every
// change that can free the task: a round ending, a follow-up, a line
// resuming and restart recovery.
func promoteNext(ctx context.Context, tx *sql.Tx, taskID, now int64) (Promotion, error) {
	var busy bool
	var bindingID int64
	var source string
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM round WHERE task_id=t.id AND state IN `+activeRound+`),
		t.binding_id, t.source FROM task t WHERE t.id=?`, taskID).Scan(&busy, &bindingID, &source); err != nil {
		return Promotion{}, notFound(err)
	}
	if busy {
		return Promotion{}, nil
	}
	if ok, err := lineActive(ctx, tx, bindingID); err != nil || !ok {
		return Promotion{}, err
	}
	var p Promotion
	var kind string
	var replays int
	err := tx.QueryRowContext(ctx, `SELECT id, kind, replay_count FROM round WHERE task_id=? AND state='queued' ORDER BY id LIMIT 1`,
		taskID).Scan(&p.RoundID, &kind, &replays)
	if errors.Is(err, sql.ErrNoRows) {
		return Promotion{}, nil
	}
	if err != nil {
		return Promotion{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE round SET state='accepted' WHERE id=? AND state='queued'`, p.RoundID)
	if err := affectedOne(res, err); err != nil {
		return Promotion{}, err
	}
	runKind := RunKindResume
	switch {
	case replays > 0:
		runKind = RunKindReplay
	case kind == "initial" && source == sourceMessage:
		runKind = RunKindStart
	}
	if p.RunID, err = insertRun(ctx, tx, p.RoundID, taskID, runKind, now); err != nil {
		return Promotion{}, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE task SET cancel_requested_at=NULL, last_activity_at=? WHERE id=?`, now, taskID)
	return p, err
}

// Claim moves a pending run to running and its round to running, and
// starts the round clock. Only the caller that gets nil may start the
// process; the rest get ErrConflict.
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
		return startClock(ctx, tx, roundID, now)
	})
}

// Reclaim records the second process of a running run (the Kiro session
// handoff: the old session wrote its notes, the new session does the
// round): its pid and start time identify it across a restart.
func (s *Store) Reclaim(ctx context.Context, runID int64, pid int, procStartedAt time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE run SET pid=?, proc_started_at=? WHERE id=? AND state='running'`,
		pid, procStartedAt.UnixMilli(), runID)
	return affectedOne(res, err)
}

// FinishInput is what the executor reports when its process is gone.
type FinishInput struct {
	State     RunState
	ErrorCode string // redacted error code, may be empty
	// NeedsOwner ends the round as needs_owner (login lost, CLI version or
	// config check failed) instead of mapping State.
	NeedsOwner bool
	Credits    float64 // Kiro credits of this run, the routing and the handoff included
	// InputTokens and OutputTokens are a custom model run's tokens.
	InputTokens, OutputTokens int64
	// What the run ran with (run.model, effort, route_reason,
	// route_credits, context_pct, handoff; migration 0007).
	Model, Effort, RouteReason, RouteTier string
	RouteCredits                          float64
	ContextPct                            float64
	ContextKnown                          bool
	Handoff                               bool
}

// Finished reports where the round ended up.
type Finished struct {
	RoundID     int64
	RoundState  string
	RoundReason string
	// ContinueRunID is the Kiro continuation run inserted because the
	// approval was decided before this run ended paused_for_approval.
	ContinueRunID int64
	// Next is the task's next queued round, promoted because this round
	// ended (zero when nothing was promoted).
	Next Promotion
}

// FinishRun ends a running run, stops the round clock and settles the
// round. A stop or timeout requested earlier (round.reason set) wins: the
// run is recorded as cancelled or timed_out and the round as not_done with
// that reason. A Kiro run that ends paused_for_approval leaves the round
// waiting_approval while the approval is pending; if it was already decided,
// the continuation run is inserted here. Any other end promotes the task's
// next queued round in the same transaction.
func (s *Store) FinishRun(ctx context.Context, runID int64, in FinishInput) (Finished, error) {
	switch in.State {
	case RunSucceeded, RunFailed, RunTimedOut, RunCancelled, RunInterrupted, RunPausedForApproval:
	default:
		return Finished{}, fmt.Errorf("task: invalid final run state %q", in.State)
	}
	var out Finished
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var taskID int64
		var executor string
		var stopReason sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT r.id, r.task_id, r.reason, t.executor FROM run x
			JOIN round r ON r.id = x.round_id JOIN task t ON t.id = x.task_id
			WHERE x.id=? AND x.state='running' AND r.state IN `+activeRound, runID).Scan(&out.RoundID, &taskID, &stopReason, &executor); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrConflict
			}
			return err
		}
		if in.State == RunPausedForApproval && Executor(executor) != Kiro {
			return fmt.Errorf("task: %s run cannot pause for approval", executor)
		}
		final := in.State
		if stopReason.Valid {
			final = RunState(stopReason.String) // cancelled or timed_out
		}
		var pct any
		if in.ContextKnown {
			pct = in.ContextPct
		}
		res, err := tx.ExecContext(ctx, `UPDATE run SET state=?, ended_at=?, error_code=NULLIF(?, ''), credits=?,
			model=NULLIF(?, ''), effort=NULLIF(?, ''), route_reason=NULLIF(?, ''), route_tier=NULLIF(?, ''), route_credits=?, context_pct=?, handoff=?,
			input_tokens=?, output_tokens=?
			WHERE id=? AND state='running'`, string(final), now, in.ErrorCode, in.Credits,
			in.Model, in.Effort, in.RouteReason, in.RouteTier, in.RouteCredits, pct, in.Handoff, in.InputTokens, in.OutputTokens, runID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE round SET credits = credits + ? WHERE id=?`, in.Credits, out.RoundID); err != nil {
			return err
		}
		if err := stopClock(ctx, tx, out.RoundID, now); err != nil {
			return err
		}
		if err := touch(ctx, tx, taskID, now); err != nil {
			return err
		}
		switch {
		case stopReason.Valid:
			out.RoundState, out.RoundReason = RoundNotDone, stopReason.String
		case in.State == RunPausedForApproval:
			return finishPaused(ctx, tx, runID, now, &out)
		case in.State == RunSucceeded:
			out.RoundState = RoundDone
		case in.NeedsOwner:
			out.RoundState = RoundNeedsOwner
		default:
			out.RoundState, out.RoundReason = RoundNotDone, string(in.State)
		}
		out.Next, err = endRound(ctx, tx, out.RoundID, out.RoundState, out.RoundReason, now)
		return err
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
		out.Next, err = endRound(ctx, tx, out.RoundID, out.RoundState, out.RoundReason, now)
		return err
	case err != nil:
		return err
	case state == "pending":
		out.RoundState = RoundWaitingApproval
		return nil
	case source.String == string(SourceStop) || source.String == string(SourceRestart):
		out.RoundState, out.RoundReason = RoundNotDone, ReasonInterrupted
		if source.String == string(SourceStop) {
			out.RoundReason = ReasonCancelled
		}
		out.Next, err = endRound(ctx, tx, out.RoundID, out.RoundState, out.RoundReason, now)
		return err
	}
	if out.ContinueRunID, err = insertContinuation(ctx, tx, approvalID, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE round SET state='running' WHERE id=? AND state IN ('running', 'waiting_approval')`, out.RoundID); err != nil {
		return err
	}
	out.RoundState = RoundRunning
	return nil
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

// endRound moves an active round to a final state, clears the stored
// prompt, stops the clock, expires an approval still pending on it (the
// executor ended the round without waiting) and promotes the task's next
// queued round.
func endRound(ctx context.Context, tx *sql.Tx, roundID int64, state, reason string, now int64) (Promotion, error) {
	if err := stopClock(ctx, tx, roundID, now); err != nil {
		return Promotion{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE round SET state=?, reason=NULLIF(?, ''), ended_at=?, prompt=NULL
		WHERE id=? AND state IN `+activeRound, state, reason, now, roundID)
	if err := affectedOne(res, err); err != nil {
		return Promotion{}, err
	}
	pending, err := queryIDs(ctx, tx, `SELECT id FROM approval WHERE round_id=? AND state='pending'`, roundID)
	if err != nil {
		return Promotion{}, err
	}
	for _, id := range pending {
		if _, _, err := decideTx(ctx, tx, id, Expired, SourceStop, "", now); err != nil {
			return Promotion{}, err
		}
	}
	var taskID int64
	if err := tx.QueryRowContext(ctx, `SELECT task_id FROM round WHERE id=?`, roundID).Scan(&taskID); err != nil {
		return Promotion{}, err
	}
	return promoteNext(ctx, tx, taskID, now)
}

// PendingRun is a run waiting to be claimed.
type PendingRun struct {
	RunID   int64
	RoundID int64
	TaskID  int64
	Kind    string
}

// PendingRuns lists pending runs in ID order. The scheduler claims each one
// once; Claim decides who starts it.
func (s *Store) PendingRuns(ctx context.Context) ([]PendingRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, round_id, task_id, kind FROM run WHERE state='pending' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingRun
	for rows.Next() {
		var p PendingRun
		if err := rows.Scan(&p.RunID, &p.RoundID, &p.TaskID, &p.Kind); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SessionContext is the context usage the task's last run reported for
// its session (run.context_pct); ok is false when none did. A run that
// started a new session reports the new one, so the last value is the
// current session's.
func (s *Store) SessionContext(ctx context.Context, taskID int64) (pct float64, ok bool, err error) {
	var v sql.NullFloat64
	err = s.db.QueryRowContext(ctx, `SELECT context_pct FROM run WHERE task_id=? AND ended_at IS NOT NULL
		ORDER BY id DESC LIMIT 1`, taskID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return v.Float64, v.Valid, nil
}

// Route is what a run of a task ran with (migration 0007).
type Route struct {
	Model, Effort, Reason, Tier string
}

// TaskTier is the highest tier the task's runs were given ("" when none).
func (s *Store) TaskTier(ctx context.Context, taskID int64) (string, error) {
	var t sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT route_tier FROM run WHERE task_id=? AND route_tier IS NOT NULL
		ORDER BY CASE route_tier WHEN 'opus' THEN 3 WHEN 'sonnet' THEN 2 ELSE 1 END DESC LIMIT 1`, taskID).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return t.String, err
}

// RoundRoute is what the round's last ended run ran with: a continuation
// or a replay runs the same.
func (s *Store) RoundRoute(ctx context.Context, roundID int64) (Route, bool, error) {
	var m, e, r, t sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT model, effort, route_reason, route_tier FROM run WHERE round_id=? AND ended_at IS NOT NULL
		ORDER BY id DESC LIMIT 1`, roundID).Scan(&m, &e, &r, &t)
	if errors.Is(err, sql.ErrNoRows) {
		return Route{}, false, nil
	}
	if err != nil {
		return Route{}, false, err
	}
	return Route{Model: m.String, Effort: e.String, Reason: r.String, Tier: t.String}, m.Valid || e.Valid || r.Valid, nil
}
