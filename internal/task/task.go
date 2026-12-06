// Package task holds the state transitions of tasks, rounds, runs and
// approvals. Every transition is a conditional update (WHERE id=? AND
// state=?) inside one transaction; zero affected rows means another caller
// got there first and the transition does not happen.
package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Executor identifies which CLI runs a task. It is fixed at intake.
type Executor string

const (
	Kiro  Executor = "kiro"
	Codex Executor = "codex"
)

var (
	// ErrConflict means the conditional update matched no row: the record
	// is no longer in the state the transition starts from.
	ErrConflict = errors.New("task: state changed")
	// ErrRoundInProgress is the "#n 还在做" answer to a follow-up.
	ErrRoundInProgress = errors.New("task: round still in progress")
	// ErrIntakePaused means the event was refused because intake is paused.
	ErrIntakePaused = errors.New("task: intake paused")
	ErrNotFound     = errors.New("task: not found")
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

// Results recorded on inbound_event.
const (
	resultProcessing = "processing"
	resultCreated    = "created"
	resultRefused    = "refused_paused"
	resultBusy       = "busy"
	resultDecided    = "decided"
	resultStale      = "stale"
)

type event struct {
	id         int64
	result     string
	taskID     sql.NullInt64
	roundID    sql.NullInt64
	approvalID sql.NullInt64
}

// recordEvent claims dedupKey. It returns dup=true with the stored event
// when the key was seen before.
func recordEvent(ctx context.Context, tx *sql.Tx, dedupKey, kind string, now int64) (ev event, dup bool, err error) {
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
	err = tx.QueryRowContext(ctx, `SELECT id, result, task_id, round_id, approval_id FROM inbound_event WHERE dedup_key=?`, dedupKey).
		Scan(&ev.id, &ev.result, &ev.taskID, &ev.roundID, &ev.approvalID)
	return ev, n == 0, err
}

func finishEvent(ctx context.Context, tx *sql.Tx, id int64, result string, taskID, roundID, approvalID any) error {
	_, err := tx.ExecContext(ctx, `UPDATE inbound_event SET result=?, task_id=?, round_id=?, approval_id=? WHERE id=?`,
		result, taskID, roundID, approvalID, id)
	return err
}

func intakePaused(ctx context.Context, tx *sql.Tx) (bool, error) {
	var state string
	err := tx.QueryRowContext(ctx, `SELECT state FROM intake_state WHERE id=1`).Scan(&state)
	return state == "paused", err
}

// SetIntakePaused pauses or resumes intake of new tasks and follow-ups.
func (s *Store) SetIntakePaused(ctx context.Context, paused bool) error {
	state := "open"
	if paused {
		state = "paused"
	}
	_, err := s.db.ExecContext(ctx, `UPDATE intake_state SET state=?, updated_at=? WHERE id=1`, state, s.nowMs())
	return err
}

// NewTaskInput describes an accepted private message that starts a task.
type NewTaskInput struct {
	DedupKey              string
	Channel               string // "lark" or "dingtalk"
	BindingID             int64
	BindingVersion        int64
	Executor              Executor
	ExecutorConfigVersion int64
	Slug                  string // branch summary, already sanitized by the caller; may be empty
	Prompt                string
}

// Intake is the outcome of a new task or follow-up. When Duplicate is set
// the event was delivered before and the fields describe that first outcome.
type Intake struct {
	Duplicate bool
	TaskID    int64
	Number    int64
	Branch    string
	RoundID   int64
	RunID     int64
}

// BranchName returns ar/<number>-<slug>, or ar/<number> without a slug.
func BranchName(number int64, slug string) string {
	b := "ar/" + strconv.FormatInt(number, 10)
	if slug != "" {
		b += "-" + slug
	}
	return b
}

// NewTask records the inbound event, checks intake, allocates the next task
// number and inserts the task, its first round (accepted) and run (pending)
// in one transaction. A refused event returns ErrIntakePaused, also on
// redelivery after intake resumes.
func (s *Store) NewTask(ctx context.Context, in NewTaskInput) (Intake, error) {
	var out Intake
	var outcome error
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		ev, dup, err := recordEvent(ctx, tx, in.DedupKey, "message", now)
		if err != nil {
			return err
		}
		if dup {
			out, err = loadIntake(ctx, tx, ev)
			outcome = intakeOutcome(ev.result)
			return err
		}
		paused, err := intakePaused(ctx, tx)
		if err != nil {
			return err
		}
		if paused {
			outcome = ErrIntakePaused
			return finishEvent(ctx, tx, ev.id, resultRefused, nil, nil, nil)
		}
		var number int64
		if err := tx.QueryRowContext(ctx, `UPDATE task_counter SET next_number = next_number + 1 WHERE id=1
			RETURNING next_number - 1`).Scan(&number); err != nil {
			return err
		}
		branch := BranchName(number, in.Slug)
		res, err := tx.ExecContext(ctx, `INSERT INTO task (number, channel, binding_id, binding_version, executor,
			executor_config_version, branch, last_activity_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			number, in.Channel, in.BindingID, in.BindingVersion, string(in.Executor), in.ExecutorConfigVersion, branch, now, now)
		if err != nil {
			return err
		}
		taskID, _ := res.LastInsertId()
		roundID, runID, err := insertRound(ctx, tx, taskID, "initial", "start", ev.id, in.Prompt, now)
		if err != nil {
			return err
		}
		out = Intake{TaskID: taskID, Number: number, Branch: branch, RoundID: roundID, RunID: runID}
		return finishEvent(ctx, tx, ev.id, resultCreated, taskID, roundID, nil)
	})
	if err != nil {
		return Intake{}, err
	}
	return out, outcome
}

// FollowUpInput is a reply that continues an existing task.
type FollowUpInput struct {
	DedupKey string
	TaskID   int64
	Prompt   string
}

// FollowUp starts a new round on an idle task. While the task has an active
// round it records the event and returns ErrRoundInProgress without adding
// a round; redelivery returns the same answer.
func (s *Store) FollowUp(ctx context.Context, in FollowUpInput) (Intake, error) {
	var out Intake
	var outcome error
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		ev, dup, err := recordEvent(ctx, tx, in.DedupKey, "follow_up", now)
		if err != nil {
			return err
		}
		if dup {
			out, err = loadIntake(ctx, tx, ev)
			outcome = intakeOutcome(ev.result)
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT number, branch FROM task WHERE id=?`, in.TaskID).Scan(&out.Number, &out.Branch); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		out.TaskID = in.TaskID
		paused, err := intakePaused(ctx, tx)
		if err != nil {
			return err
		}
		if paused {
			outcome = ErrIntakePaused
			return finishEvent(ctx, tx, ev.id, resultRefused, in.TaskID, nil, nil)
		}
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM round WHERE task_id=?
			AND state IN ('accepted', 'running', 'waiting_approval'))`, in.TaskID).Scan(&active); err != nil {
			return err
		}
		if active {
			outcome = ErrRoundInProgress
			return finishEvent(ctx, tx, ev.id, resultBusy, in.TaskID, nil, nil)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE task SET cancel_requested_at=NULL, last_activity_at=? WHERE id=?`, now, in.TaskID); err != nil {
			return err
		}
		out.RoundID, out.RunID, err = insertRound(ctx, tx, in.TaskID, "follow_up", "resume", ev.id, in.Prompt, now)
		if err != nil {
			return err
		}
		return finishEvent(ctx, tx, ev.id, resultCreated, in.TaskID, out.RoundID, nil)
	})
	if err != nil {
		return Intake{}, err
	}
	return out, outcome
}

func insertRound(ctx context.Context, tx *sql.Tx, taskID int64, kind, runKind string, eventID int64, prompt string, now int64) (roundID, runID int64, err error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO round (task_id, kind, inbound_event_id, prompt, state, created_at)
		VALUES (?, ?, ?, ?, 'accepted', ?)`, taskID, kind, eventID, prompt, now)
	if err != nil {
		return 0, 0, err
	}
	roundID, _ = res.LastInsertId()
	res, err = tx.ExecContext(ctx, `INSERT INTO run (round_id, task_id, kind, state, created_at)
		VALUES (?, ?, ?, 'pending', ?)`, roundID, taskID, runKind, now)
	if err != nil {
		return 0, 0, err
	}
	runID, _ = res.LastInsertId()
	return roundID, runID, nil
}

// loadIntake rebuilds the first outcome of a redelivered message.
func loadIntake(ctx context.Context, tx *sql.Tx, ev event) (Intake, error) {
	if ev.result != resultCreated && ev.result != resultRefused && ev.result != resultBusy {
		return Intake{}, fmt.Errorf("task: event %d is %q, not an intake event", ev.id, ev.result)
	}
	out := Intake{Duplicate: true, TaskID: ev.taskID.Int64, RoundID: ev.roundID.Int64}
	if ev.taskID.Valid {
		if err := tx.QueryRowContext(ctx, `SELECT number, branch FROM task WHERE id=?`, ev.taskID.Int64).Scan(&out.Number, &out.Branch); err != nil {
			return Intake{}, err
		}
	}
	if ev.roundID.Valid {
		if err := tx.QueryRowContext(ctx, `SELECT MIN(id) FROM run WHERE round_id=?`, ev.roundID.Int64).Scan(&out.RunID); err != nil {
			return Intake{}, err
		}
	}
	return out, nil
}

func intakeOutcome(result string) error {
	switch result {
	case resultRefused:
		return ErrIntakePaused
	case resultBusy:
		return ErrRoundInProgress
	}
	return nil
}
