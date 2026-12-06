package task

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Read-only lookups for the scheduler and the router (task 11). They return
// plain values; every change still goes through a conditional update.

// ChatInfo is a bound private chat and its routing state.
type ChatInfo struct {
	BindingID          int64
	Channel            string
	ChatID             string // binding.owner_chat_id
	CurrentTaskID      int64
	CurrentWorkspaceID int64 // the first live workspace when the chat has no state yet
	NewTaskNext        bool
}

// Chat returns the binding's private chat and its routing state.
func (s *Store) Chat(ctx context.Context, bindingID int64) (ChatInfo, error) {
	c := ChatInfo{BindingID: bindingID}
	var taskID, wsID sql.NullInt64
	var next sql.NullBool
	err := s.db.QueryRowContext(ctx, `SELECT b.channel, b.owner_chat_id, c.current_task_id,
		COALESCE(c.current_workspace_id, (SELECT MIN(id) FROM workspace WHERE removed_at IS NULL)), c.new_task_next
		FROM binding b LEFT JOIN chat_state c ON c.binding_id = b.id WHERE b.id=?`, bindingID).
		Scan(&c.Channel, &c.ChatID, &taskID, &wsID, &next)
	c.CurrentTaskID, c.CurrentWorkspaceID, c.NewTaskNext = taskID.Int64, wsID.Int64, next.Bool
	return c, notFound(err)
}

// TaskInfo is what the scheduler needs to know about a task.
type TaskInfo struct {
	ID                    int64
	Number                int64
	BindingID             int64
	Channel               string
	Executor              Executor
	ExecutorConfigVersion int64
	WorkspaceID           int64
	Kind                  string // the workspace kind, git or plain
	WorkspaceRemoved      bool
	Source                string // message or session_import
	Branch                string // git only
	BaseCommit            string // git only, once the copy exists
	CopyPath              string // the executor's working directory, once the copy exists
	CopyState             string // none, ready or cleaned
	SessionID             string
	PutBackState          string
	Active                bool  // has an accepted, running or waiting_approval round
	Queued                int   // queued rounds
	LatestRoundID         int64 // 0 when the task has no round yet (an imported session)
	LatestCardID          int64 // the latest round's task card, 0 when none
	CreatedAt             time.Time
}

const taskInfoQuery = `SELECT t.id, t.number, t.binding_id, t.channel, t.executor, t.executor_config_version, t.workspace_id,
	w.kind, w.removed_at IS NOT NULL, t.source, COALESCE(t.branch, ''), COALESCE(t.base_commit, ''), COALESCE(t.copy_path, ''),
	t.copy_state, COALESCE(t.session_id, ''), t.put_back_state,
	EXISTS (SELECT 1 FROM round WHERE task_id=t.id AND state IN ` + activeRound + `),
	(SELECT COUNT(*) FROM round WHERE task_id=t.id AND state='queued'),
	COALESCE((SELECT MAX(id) FROM round WHERE task_id=t.id), 0),
	COALESCE((SELECT card_id FROM round WHERE task_id=t.id ORDER BY id DESC LIMIT 1), 0),
	t.created_at
	FROM task t JOIN workspace w ON w.id = t.workspace_id `

func scanTask(row *sql.Row) (TaskInfo, error) {
	var t TaskInfo
	var exec string
	var created int64
	err := row.Scan(&t.ID, &t.Number, &t.BindingID, &t.Channel, &exec, &t.ExecutorConfigVersion, &t.WorkspaceID,
		&t.Kind, &t.WorkspaceRemoved, &t.Source, &t.Branch, &t.BaseCommit, &t.CopyPath,
		&t.CopyState, &t.SessionID, &t.PutBackState, &t.Active, &t.Queued, &t.LatestRoundID, &t.LatestCardID, &created)
	t.Executor, t.CreatedAt = Executor(exec), time.UnixMilli(created)
	return t, notFound(err)
}

// Task returns the task with ID id.
func (s *Store) Task(ctx context.Context, id int64) (TaskInfo, error) {
	return scanTask(s.db.QueryRowContext(ctx, taskInfoQuery+`WHERE t.id=?`, id))
}

// TaskIDByNumber returns the ID of task #number whatever its chat, for
// the executors' hooks (the repository of a task); chat-facing lookups use
// TaskByNumber.
func (s *Store) TaskIDByNumber(ctx context.Context, number int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM task WHERE number=?`, number).Scan(&id)
	return id, notFound(err)
}

// CardBefore returns the task card of the task's latest round before
// roundID, 0 when there is none.
func (s *Store) CardBefore(ctx context.Context, taskID, roundID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT card_id FROM round WHERE task_id=? AND id<? AND card_id IS NOT NULL
		ORDER BY id DESC LIMIT 1`, taskID, roundID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// TaskByNumber returns task #number of the binding's chat; tasks of other
// chats are ErrNotFound, as everywhere else.
func (s *Store) TaskByNumber(ctx context.Context, bindingID, number int64) (TaskInfo, error) {
	return scanTask(s.db.QueryRowContext(ctx, taskInfoQuery+`WHERE t.number=? AND t.binding_id=?`, number, bindingID))
}

// StopTarget is the task a lone "停止" stops (R5.7): the chat's current task
// when it has an active or queued round, otherwise the chat's most recently
// created task that has one. 0 when there is none.
func (s *Store) StopTarget(ctx context.Context, bindingID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT t.id FROM task t LEFT JOIN chat_state c ON c.binding_id = t.binding_id
		WHERE t.binding_id=? AND EXISTS (SELECT 1 FROM round r WHERE r.task_id=t.id AND r.state IN ('queued', 'accepted', 'running', 'waiting_approval'))
		ORDER BY (t.id = c.current_task_id) DESC, t.id DESC LIMIT 1`, bindingID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// BusyTasks lists the numbers of the chat's tasks that have an active or
// queued round, in number order.
func (s *Store) BusyTasks(ctx context.Context, bindingID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.number FROM task t WHERE t.binding_id=?
		AND EXISTS (SELECT 1 FROM round r WHERE r.task_id=t.id AND r.state IN ('queued', 'accepted', 'running', 'waiting_approval'))
		ORDER BY t.number`, bindingID)
	if err != nil {
		return nil, err
	}
	return scanInts(rows)
}

func scanInts(rows *sql.Rows) ([]int64, error) {
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// WorkspaceInfo is an added workspace.
type WorkspaceInfo struct {
	ID             int64
	Name           string
	RealPath       string
	Kind           string // git or plain
	DefaultBranch  string // git only
	LoginPath      string // the PATH recorded from the login shell
	IDEHookWritten bool
	Removed        bool
}

const workspaceQuery = `SELECT id, name, real_path, kind, COALESCE(default_branch, ''), login_path, ide_hook_written,
	removed_at IS NOT NULL FROM workspace `

func scanWorkspace(sc interface{ Scan(...any) error }) (WorkspaceInfo, error) {
	var w WorkspaceInfo
	err := sc.Scan(&w.ID, &w.Name, &w.RealPath, &w.Kind, &w.DefaultBranch, &w.LoginPath, &w.IDEHookWritten, &w.Removed)
	return w, err
}

// Workspace returns the workspace with ID id, removed or not.
func (s *Store) Workspace(ctx context.Context, id int64) (WorkspaceInfo, error) {
	w, err := scanWorkspace(s.db.QueryRowContext(ctx, workspaceQuery+`WHERE id=?`, id))
	return w, notFound(err)
}

// Workspaces lists the live (not removed) workspaces in ID order.
func (s *Store) Workspaces(ctx context.Context) ([]WorkspaceInfo, error) {
	rows, err := s.db.QueryContext(ctx, workspaceQuery+`WHERE removed_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkspaceInfo
	for rows.Next() {
		w, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
