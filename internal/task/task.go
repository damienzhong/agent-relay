// Package task holds the state transitions of tasks, rounds, runs,
// approvals and the per-chat routing state. Every transition is a
// conditional update (WHERE id=? AND state=?) inside one transaction; zero
// affected rows means another caller got there first and the transition does
// not happen.
package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Executor identifies which CLI runs a task. It is fixed at intake.
type Executor string

const (
	Kiro   Executor = "kiro"
	Codex  Executor = "codex"
	Claude Executor = "claude"
	// Custom is every custom model (design 第 3–6 版): AgentRelay talks to
	// the model itself. Which model a task runs on is TaskInfo.ModelRef.
	Custom Executor = "custom"
)

// WaitsInProcess reports whether the executor's judge call blocks until the
// owner decides (Codex, Claude Code, custom models): the approval is
// answered in the same run. Kiro instead ends the run paused and goes on in
// a continuation run.
func (e Executor) WaitsInProcess() bool { return e == Codex || e == Claude || e == Custom }

var (
	// ErrConflict means the conditional update matched no row: the record
	// is no longer in the state the transition starts from.
	ErrConflict = errors.New("task: state changed")
	ErrNotFound = errors.New("task: not found")
	// ErrIntakePaused: the owner paused intake (R10.1). The event is
	// recorded as refused.
	ErrIntakePaused = errors.New("task: intake paused")
	// ErrLinePaused: the chat's line is not active (R4.3). The event is
	// recorded as refused; Intake.PauseReason has the reason code.
	ErrLinePaused = errors.New("task: line paused")
	// ErrKindUnverified: the line's executor has no passed real-run
	// verification (one for both workspace kinds since task 23). The event
	// is recorded as refused.
	ErrKindUnverified = errors.New("task: workspace kind not verified for this executor")
	// ErrWorkspaceRemoved: the task's workspace has removed_at, so it
	// cannot continue.
	ErrWorkspaceRemoved = errors.New("task: workspace removed")
	// ErrNoWorkspace: the chat has no current workspace to start a task in.
	ErrNoWorkspace = errors.New("task: no workspace")
	// ErrNoWorkspaceFor: a task asked for another executor than the
	// line's (/codex 内容) and that executor has no live workspace on the
	// chat's current folder. Intake.Executor and Intake.Folder say which.
	ErrNoWorkspaceFor = errors.New("task: the executor has no workspace for this folder")
	// ErrExecutorLogin: the executor asked for is logged out (its profile's
	// last login check failed). Intake.Executor says which.
	ErrExecutorLogin = errors.New("task: the executor is logged out")
)

// Results recorded on inbound_event.result.
const (
	ResultCreated  = "created"  // a new task (and its first round) was created
	ResultAccepted = "accepted" // a follow-up round was accepted at once
	ResultQueued   = "queued"   // a follow-up round was queued behind the active one
	ResultRefused  = "refused"  // intake paused, line paused or kind unverified
	ResultRejected = "rejected" // nothing done, for a reason the owner gets told (removed workspace, busy task, ...)
	ResultDecided  = "decided"  // the decision applied
	ResultStale    = "stale"    // another decision won earlier
	ResultApplied  = "applied"  // a command (/new, /ws, stop) applied

	resultProcessing = "processing" // never committed: every path sets a final result
)

// Store runs transitions against the database opened by store.Open.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// New returns a Store that reads time only from now.
func New(db *sql.DB, now func() time.Time) *Store {
	return &Store{db: db, now: now}
}

func (s *Store) nowMs() int64 { return s.now().UnixMilli() }

// inTx runs fn in a write transaction and commits when fn returns nil.
// store.Open sets _txlock=immediate, so write transactions are serialized.
func (s *Store) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("task: begin: %w", err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("task: commit: %w", err)
	}
	return nil
}

type event struct {
	id         int64
	result     string
	taskID     int64
	roundID    int64
	approvalID int64
}

// claimEvent claims dedupKey. It returns dup=true with the stored event when
// the key was seen before; the caller then returns the first outcome.
func claimEvent(ctx context.Context, tx *sql.Tx, dedupKey, kind string, now int64) (ev event, dup bool, err error) {
	if dedupKey == "" {
		return ev, false, errors.New("task: empty dedup key")
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO inbound_event (dedup_key, kind, result, received_at)
		VALUES (?, ?, ?, ?) ON CONFLICT(dedup_key) DO NOTHING`, dedupKey, kind, resultProcessing, now)
	if err != nil {
		return ev, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ev, false, err
	}
	var taskID, roundID, approvalID sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT id, result, task_id, round_id, approval_id FROM inbound_event WHERE dedup_key=?`, dedupKey).
		Scan(&ev.id, &ev.result, &taskID, &roundID, &approvalID)
	ev.taskID, ev.roundID, ev.approvalID = taskID.Int64, roundID.Int64, approvalID.Int64
	return ev, n == 0, err
}

// finishEvent sets the final result. Zero IDs are stored as NULL.
func finishEvent(ctx context.Context, tx *sql.Tx, id int64, result string, taskID, roundID, approvalID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE inbound_event SET result=?, task_id=NULLIF(?, 0), round_id=NULLIF(?, 0),
		approval_id=NULLIF(?, 0) WHERE id=?`, result, taskID, roundID, approvalID, id)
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

func queryIDs(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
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

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
