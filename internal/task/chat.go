package task

import (
	"context"
	"database/sql"
	"errors"
)

type chatState struct {
	currentTaskID  int64
	newTaskNext    bool
	workspaceID    int64
	workspaceMoved bool // the current workspace was removed; the next message's reply says where the chat is now
}

// lineExecutorOf is the SQL for the executor of the effective line of the
// binding whose ID is the expression binding.
func lineExecutorOf(binding string) string {
	return `(SELECT e.executor FROM setup_profile p JOIN executor_profile e ON e.id = p.executor_profile_id
		WHERE p.binding_id = ` + binding + ` AND p.effective = 1)`
}

// firstWorkspaceOf is the SQL for the first live workspace of the executor
// the expression exec names (R2.6: a chat chooses among its line's
// executor's workspaces).
func firstWorkspaceOf(exec string) string {
	return `(SELECT MIN(id) FROM workspace WHERE removed_at IS NULL AND executor = ` + exec + `)`
}

// loadChat returns the chat's state, creating the row on first use with
// the first live workspace of the line's executor as the current one. A
// chat with no current workspace (none was added yet, or migration 0004
// removed the old ones), or with one of another executor than its line's,
// moves to that first workspace with the "next message opens a new task"
// flag set.
func loadChat(ctx context.Context, tx *sql.Tx, bindingID, now int64) (chatState, error) {
	first := firstWorkspaceOf(lineExecutorOf("?"))
	if _, err := tx.ExecContext(ctx, `INSERT INTO chat_state (binding_id, current_workspace_id, updated_at)
		VALUES (?, `+first+`, ?) ON CONFLICT(binding_id) DO NOTHING`,
		bindingID, bindingID, now); err != nil {
		return chatState{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_state SET current_workspace_id = `+first+`, new_task_next=1, updated_at=?
		WHERE binding_id=? AND `+first+` IS NOT NULL AND (current_workspace_id IS NULL OR
			(SELECT executor FROM workspace WHERE id = current_workspace_id) IS NOT `+lineExecutorOf("?")+`)`,
		bindingID, now, bindingID, bindingID, bindingID); err != nil {
		return chatState{}, err
	}
	var c chatState
	var taskID, wsID sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT current_task_id, new_task_next, current_workspace_id, workspace_moved FROM chat_state
		WHERE binding_id=?`, bindingID).Scan(&taskID, &c.newTaskNext, &wsID, &c.workspaceMoved)
	c.currentTaskID, c.workspaceID = taskID.Int64, wsID.Int64
	return c, err
}

// consumeWorkspaceMoved clears the "current workspace was removed" mark
// with a conditional update: only one message's reply tells the owner.
func consumeWorkspaceMoved(ctx context.Context, tx *sql.Tx, bindingID, now int64) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE chat_state SET workspace_moved=0, updated_at=? WHERE binding_id=? AND workspace_moved=1`,
		now, bindingID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

type workspaceRow struct {
	id       int64
	executor Executor
	kind     string // the primary folder's
	removed  bool
}

func loadWorkspace(ctx context.Context, tx *sql.Tx, id int64) (workspaceRow, error) {
	w := workspaceRow{id: id}
	var exec string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(w.executor, ''), `+primaryKind+`, w.removed_at IS NOT NULL FROM workspace w
		WHERE w.id=?`, id).Scan(&exec, &w.kind, &w.removed)
	w.executor = Executor(exec)
	return w, notFound(err)
}

// lineExecutor is the executor of the binding's effective line, "" when
// it has none.
func lineExecutor(ctx context.Context, tx *sql.Tx, bindingID int64) (Executor, error) {
	var exec sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT `+lineExecutorOf("?"), bindingID).Scan(&exec)
	return Executor(exec.String), err
}

type taskRow struct {
	id               int64
	number           int64
	bindingID        int64
	workspaceID      int64
	executor         Executor
	kind             string
	workspaceRemoved bool
}

func loadTask(ctx context.Context, tx *sql.Tx, id int64) (taskRow, error) {
	t := taskRow{id: id}
	err := tx.QueryRowContext(ctx, `SELECT t.number, t.binding_id, t.workspace_id, t.executor, `+primaryKind+`,
		w.removed_at IS NOT NULL FROM task t JOIN workspace w ON w.id = t.workspace_id WHERE t.id=?`, id).
		Scan(&t.number, &t.bindingID, &t.workspaceID, &t.executor, &t.kind, &t.workspaceRemoved)
	return t, notFound(err)
}

// CommandInput is a chat command that changes routing state.
type CommandInput struct {
	DedupKey  string
	BindingID int64
}

// CommandResult reports a command; Duplicate means it was applied before.
type CommandResult struct {
	Duplicate bool
	Result    string
}

// MarkNewTask is /new without content: the next routed message opens a new
// task (consumed by exactly one message in Submit).
func (s *Store) MarkNewTask(ctx context.Context, in CommandInput) (CommandResult, error) {
	return s.command(ctx, in.DedupKey, func(tx *sql.Tx, now int64) (string, error, error) {
		if _, err := loadChat(ctx, tx, in.BindingID, now); err != nil {
			return "", nil, err
		}
		_, err := tx.ExecContext(ctx, `UPDATE chat_state SET new_task_next=1, updated_at=? WHERE binding_id=?`, now, in.BindingID)
		return ResultApplied, nil, err
	})
}

// SetCurrentTask is 接着这件事 on a result message (task 29): task taskID
// of this chat becomes its current task, so the next message continues
// it, and a pending "next message opens a new task" is dropped.
// ErrNotFound for a task of another chat.
func (s *Store) SetCurrentTask(ctx context.Context, in CommandInput, taskID int64) (CommandResult, error) {
	return s.command(ctx, in.DedupKey, func(tx *sql.Tx, now int64) (string, error, error) {
		if _, err := loadChat(ctx, tx, in.BindingID, now); err != nil {
			return "", nil, err
		}
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM task WHERE id=? AND binding_id=?`, taskID, in.BindingID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ResultRejected, ErrNotFound, nil
		}
		if err != nil {
			return "", nil, err
		}
		_, err = tx.ExecContext(ctx, `UPDATE chat_state SET current_task_id=?, new_task_next=0, updated_at=? WHERE binding_id=?`,
			taskID, now, in.BindingID)
		return ResultApplied, nil, err
	})
}

// SwitchWorkspace is /ws <id>: the chat's current workspace becomes
// workspaceID and the next routed message opens a new task there. Running
// and queued rounds keep their own task's workspace. Other chats are not
// touched. A workspace of another executor than the chat's line's is
// ErrNotFound (R5.11: /ws only knows the line's executor's workspaces).
func (s *Store) SwitchWorkspace(ctx context.Context, in CommandInput, workspaceID int64) (CommandResult, error) {
	return s.command(ctx, in.DedupKey, func(tx *sql.Tx, now int64) (string, error, error) {
		ws, err := loadWorkspace(ctx, tx, workspaceID)
		if errors.Is(err, ErrNotFound) {
			return ResultRejected, ErrNotFound, nil
		}
		if err != nil {
			return "", nil, err
		}
		if exec, err := lineExecutor(ctx, tx, in.BindingID); err != nil {
			return "", nil, err
		} else if ws.executor != exec {
			return ResultRejected, ErrNotFound, nil
		}
		if ws.removed {
			return ResultRejected, ErrWorkspaceRemoved, nil
		}
		if _, err := loadChat(ctx, tx, in.BindingID, now); err != nil {
			return "", nil, err
		}
		// The owner chose a workspace: the note about a removed one is moot.
		_, err = tx.ExecContext(ctx, `UPDATE chat_state SET current_workspace_id=?, new_task_next=1, workspace_moved=0, updated_at=?
			WHERE binding_id=?`, workspaceID, now, in.BindingID)
		return ResultApplied, nil, err
	})
}

// command runs fn with the dedup key claimed; fn returns the event result,
// an outcome error for the caller and a failure.
func (s *Store) command(ctx context.Context, dedupKey string, fn func(tx *sql.Tx, now int64) (string, error, error)) (CommandResult, error) {
	var out CommandResult
	var outcome error
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		ev, dup, err := claimEvent(ctx, tx, dedupKey, "command", now)
		if err != nil {
			return err
		}
		if dup {
			out = CommandResult{Duplicate: true, Result: ev.result}
			return nil
		}
		result, why, err := fn(tx, now)
		if err != nil {
			return err
		}
		out.Result, outcome = result, why
		return finishEvent(ctx, tx, ev.id, result, 0, 0, 0)
	})
	if err != nil {
		return CommandResult{}, err
	}
	return out, outcome
}

// RemoveWorkspace marks the workspace removed; its folders are not
// touched. Its tasks can no longer continue. Chats whose current
// workspace it was move to the first remaining workspace of the same
// executor with the "next
// message opens a new task" flag set, and marked so that the next
// message's reply says the workspace changed (Intake.WorkspaceMoved).
func (s *Store) RemoveWorkspace(ctx context.Context, workspaceID int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		res, err := tx.ExecContext(ctx, `UPDATE workspace SET removed_at=? WHERE id=? AND removed_at IS NULL`, now, workspaceID)
		if err := notFoundIfNone(res, err); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE chat_state SET current_workspace_id=`+firstWorkspaceOf("(SELECT executor FROM workspace WHERE id=?)")+`,
			new_task_next=1, workspace_moved=1, updated_at=? WHERE current_workspace_id=?`, workspaceID, now, workspaceID)
		return err
	})
}

// ImportInput is a /use of an IDE or Codex session (R9.2).
type ImportInput struct {
	DedupKey        string
	BindingID       int64
	WorkspaceID     int64 // the added workspace the session belongs to
	SourceSessionID string
	CopiedSessionID string // empty when the copy failed and the first round starts a new session
}

// ImportSession creates a task with source session_import and no round yet
// in the session's workspace, makes it the chat's current task and records
// session_import. The next message continues it. Intake and line checks are
// the same as for a new task.
func (s *Store) ImportSession(ctx context.Context, in ImportInput) (Intake, error) {
	var out Intake
	var outcome error
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		ev, dup, err := claimEvent(ctx, tx, in.DedupKey, "session_import", now)
		if err != nil {
			return err
		}
		if dup {
			out, err = duplicateIntake(ctx, tx, ev)
			return err
		}
		out, outcome, err = importTx(ctx, tx, in, now)
		if err != nil {
			return err
		}
		return finishEvent(ctx, tx, ev.id, out.Result, out.TaskID, 0, 0)
	})
	if err != nil {
		return Intake{}, err
	}
	return out, outcome
}

func importTx(ctx context.Context, tx *sql.Tx, in ImportInput, now int64) (Intake, error, error) {
	chat, err := loadChat(ctx, tx, in.BindingID, now)
	if err != nil {
		return Intake{}, nil, err
	}
	ln, refusal, err := intakeGate(ctx, tx, in.BindingID)
	if err != nil || refusal != nil {
		return Intake{Result: ResultRefused, PauseReason: ln.pauseReason}, refusal, err
	}
	ws, err := loadWorkspace(ctx, tx, in.WorkspaceID)
	if errors.Is(err, ErrNotFound) {
		return Intake{Result: ResultRejected}, ErrNotFound, nil
	}
	if err != nil {
		return Intake{}, nil, err
	}
	if ws.removed {
		return Intake{Result: ResultRejected, WorkspaceID: ws.id}, ErrWorkspaceRemoved, nil
	}
	exec, cfgVersion, err := verifiedExecutor(ctx, tx, ln.executorProfileID, ws.kind)
	if errors.Is(err, ErrKindUnverified) {
		return Intake{Result: ResultRefused, WorkspaceID: ws.id}, err, nil
	}
	if err != nil {
		return Intake{}, nil, err
	}
	if chat.newTaskNext { // the imported task is the new task; the next message continues it
		if err := consumeNewTaskFlag(ctx, tx, in.BindingID, now); err != nil {
			return Intake{}, nil, err
		}
	}
	out, err := createTask(ctx, tx, taskSpec{bindingID: in.BindingID, ws: ws, exec: exec, configVersion: cfgVersion,
		source: sourceSessionImport, sessionID: in.CopiedSessionID}, now)
	if err != nil {
		return Intake{}, nil, err
	}
	out.Result = ResultCreated
	method := "resume"
	if in.CopiedSessionID == "" {
		method = "summary"
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_import (task_id, executor, source_session_id, source_workspace_id,
		copied_session_id, method, imported_at) VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?)`,
		out.TaskID, string(exec), in.SourceSessionID, ws.id, in.CopiedSessionID, method, now); err != nil {
		return Intake{}, nil, err
	}
	return out, nil, auditTask(ctx, tx, now, out.TaskID, AuditEvent{Type: AuditSessionImported, Target: method})
}
