package task

import (
	"context"
	"database/sql"
	"errors"
)

// LineOf returns the binding's line: its effective setup_profile, 0 when it
// has none.
func (s *Store) LineOf(ctx context.Context, bindingID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM setup_profile WHERE binding_id=? AND effective=1`, bindingID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// LineExecutor returns the executor of the binding's line, "" when it has
// none.
func (s *Store) LineExecutor(ctx context.Context, bindingID int64) (Executor, error) {
	var exec sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT `+lineExecutorOf("?"), bindingID).Scan(&exec)
	return Executor(exec.String), err
}

// Configs are the binding identity versions and executor config versions
// in effect, read before Recover so its validity callback needs no query.
type Configs struct {
	bindings map[int64]int64             // binding id -> identity_version
	profiles map[Executor]map[int64]bool // executor -> config versions with a profile
}

// Configs reads the binding and executor configurations in effect.
func (s *Store) Configs(ctx context.Context) (Configs, error) {
	c := Configs{bindings: map[int64]int64{}, profiles: map[Executor]map[int64]bool{}}
	rows, err := s.db.QueryContext(ctx, `SELECT id, identity_version FROM binding`)
	if err != nil {
		return c, err
	}
	for rows.Next() {
		var id, v int64
		if err := rows.Scan(&id, &v); err != nil {
			rows.Close()
			return c, err
		}
		c.bindings[id] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return c, err
	}
	rows, err = s.db.QueryContext(ctx, `SELECT executor, config_version FROM executor_profile`)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var exec string
		var v int64
		if err := rows.Scan(&exec, &v); err != nil {
			return c, err
		}
		if c.profiles[Executor(exec)] == nil {
			c.profiles[Executor(exec)] = map[int64]bool{}
		}
		c.profiles[Executor(exec)][v] = true
	}
	return c, rows.Err()
}

// Valid reports whether a pending run's task still has the binding version
// and the executor configuration it was taken with (design「重启恢复」):
// the binding is unchanged and a profile of that executor still has that
// config version. A task is never moved to another executor.
func (c Configs) Valid(p PendingCheck) bool {
	v, ok := c.bindings[p.BindingID]
	return ok && v == p.BindingVersion && c.profiles[p.Executor][p.ExecutorConfigVersion]
}

// TaskStatus is one task in /status.
type TaskStatus struct {
	Number   int64
	Executor Executor
	State    string // the active round's state (accepted, running, waiting_approval), or queued
	Queued   int    // queued rounds behind it
	ModelRef string // the custom model's internal ID (Custom only)
	// Name is the custom model's name, set by the scheduler when it shows
	// the status ("" for the CLIs).
	Name string
}

// LineStatus is one line in /status.
type LineStatus struct {
	Channel  string
	Executor Executor
	State    string // line_state
	Reason   string // pause reason code when paused
	ModelRef string // the custom model's internal ID (Custom only)
	// Name is the custom model's name, set by the scheduler when it shows
	// the status ("" for the CLIs).
	Name string
}

// Status is the /status reply of one chat (R5.12).
type Status struct {
	Workspace    WorkspaceInfo // the chat's current workspace; zero when there is none
	CurrentTask  int64         // number of the chat's current task, 0 when none
	Tasks        []TaskStatus  // the chat's tasks with an active or queued round
	IntakePaused bool
	Lines        []LineStatus // every effective line, by channel
}

// Status builds /status for the binding's chat.
func (s *Store) Status(ctx context.Context, bindingID int64) (Status, error) {
	var out Status
	chat, err := s.Chat(ctx, bindingID)
	if err != nil {
		return out, err
	}
	if chat.CurrentWorkspaceID != 0 {
		if out.Workspace, err = s.Workspace(ctx, chat.CurrentWorkspaceID); err != nil {
			return out, err
		}
	}
	if chat.CurrentTaskID != 0 {
		if t, err := s.Task(ctx, chat.CurrentTaskID); err == nil {
			out.CurrentTask = t.Number
		} else if !errors.Is(err, ErrNotFound) {
			return out, err
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.number, t.executor, t.model_ref,
		COALESCE((SELECT state FROM round WHERE task_id=t.id AND state IN `+activeRound+`), 'queued'),
		(SELECT COUNT(*) FROM round WHERE task_id=t.id AND state='queued')
		FROM task t WHERE t.binding_id=? AND EXISTS (SELECT 1 FROM round r WHERE r.task_id=t.id
		AND r.state IN ('queued', 'accepted', 'running', 'waiting_approval')) ORDER BY t.number`, bindingID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var ts TaskStatus
		if err := rows.Scan(&ts.Number, &ts.Executor, &ts.ModelRef, &ts.State, &ts.Queued); err != nil {
			rows.Close()
			return out, err
		}
		out.Tasks = append(out.Tasks, ts)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	var intake string
	if err := s.db.QueryRowContext(ctx, `SELECT state FROM intake_state WHERE id=1`).Scan(&intake); err != nil {
		return out, err
	}
	out.IntakePaused = intake == "paused"
	rows, err = s.db.QueryContext(ctx, `SELECT b.channel, e.executor, e.model, p.line_state, COALESCE(p.pause_reason, '')
		FROM setup_profile p JOIN binding b ON b.id = p.binding_id JOIN executor_profile e ON e.id = p.executor_profile_id
		WHERE p.effective=1 ORDER BY b.channel, p.id`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var l LineStatus
		var exec string
		if err := rows.Scan(&l.Channel, &exec, &l.ModelRef, &l.State, &l.Reason); err != nil {
			return out, err
		}
		l.Executor = Executor(exec)
		if l.Executor != Custom {
			l.ModelRef = ""
		}
		out.Lines = append(out.Lines, l)
	}
	return out, rows.Err()
}
