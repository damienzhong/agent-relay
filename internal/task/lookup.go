package task

import (
	"context"
	"database/sql"
	"errors"
	"strings"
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
	CurrentWorkspaceID int64 // the first live workspace of the line's executor when the chat has none
	NewTaskNext        bool
}

// Chat returns the binding's private chat and its routing state.
func (s *Store) Chat(ctx context.Context, bindingID int64) (ChatInfo, error) {
	c := ChatInfo{BindingID: bindingID}
	var taskID, wsID sql.NullInt64
	var next sql.NullBool
	err := s.db.QueryRowContext(ctx, `SELECT b.channel, b.owner_chat_id, c.current_task_id,
		COALESCE(c.current_workspace_id, `+firstWorkspaceOf(lineExecutorOf("b.id"))+`), c.new_task_next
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
	SessionID             string
	Active                bool  // has an accepted, running or waiting_approval round
	Queued                int   // queued rounds
	LatestRoundID         int64 // 0 when the task has no round yet (an imported session)
	LatestCardID          int64 // the latest round's task card, 0 when none
	CreatedAt             time.Time
	// ModelRef is the internal ID of the custom model the task runs on
	// (Custom only), fixed at intake.
	ModelRef string
}

const taskInfoQuery = `SELECT t.id, t.number, t.binding_id, t.channel, t.executor, t.executor_config_version, t.workspace_id,
	` + primaryKind + `, w.removed_at IS NOT NULL, t.source, COALESCE(t.session_id, ''),
	EXISTS (SELECT 1 FROM round WHERE task_id=t.id AND state IN ` + activeRound + `),
	(SELECT COUNT(*) FROM round WHERE task_id=t.id AND state='queued'),
	COALESCE((SELECT MAX(id) FROM round WHERE task_id=t.id), 0),
	COALESCE((SELECT card_id FROM round WHERE task_id=t.id ORDER BY id DESC LIMIT 1), 0),
	t.created_at, t.model_ref
	FROM task t JOIN workspace w ON w.id = t.workspace_id `

func scanTask(row *sql.Row) (TaskInfo, error) {
	var t TaskInfo
	var exec string
	var created int64
	err := row.Scan(&t.ID, &t.Number, &t.BindingID, &t.Channel, &exec, &t.ExecutorConfigVersion, &t.WorkspaceID,
		&t.Kind, &t.WorkspaceRemoved, &t.Source,
		&t.SessionID, &t.Active, &t.Queued, &t.LatestRoundID, &t.LatestCardID, &created, &t.ModelRef)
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

// FolderInfo is one folder of a workspace (workspace_root).
type FolderInfo struct {
	ID             int64 // 0 for the one folder of a workspace from before migration 0004
	RealPath       string
	Kind           string // git or plain
	DefaultBranch  string // git only
	LoginPath      string // the PATH recorded from the login shell
	IDEHookWritten bool
}

// WorkspaceInfo is an added workspace (design「工作区」): it belongs to one
// executor and has one or more folders.
type WorkspaceInfo struct {
	ID       int64
	Executor Executor // "" for a workspace from before migration 0004
	Name     string
	// Folders are the live folders in the order they were added; the
	// first is the primary folder, the executor's working directory.
	Folders []FolderInfo
	Removed bool
	// RealPath, Kind, DefaultBranch and LoginPath are the primary
	// folder's.
	RealPath      string
	Kind          string
	DefaultBranch string
	LoginPath     string
}

// Folder returns the folder that is path or contains it, and the primary
// folder when none does (design: git 相关按命令或文件所在的那个文件夹判定).
func (w WorkspaceInfo) Folder(path string) FolderInfo {
	for _, f := range w.Folders {
		if path == f.RealPath || strings.HasPrefix(path, f.RealPath+"/") {
			return f
		}
	}
	if len(w.Folders) == 0 {
		return FolderInfo{}
	}
	return w.Folders[0]
}

// The old single-folder columns are read for workspaces without folder
// rows (removed by migration 0004), never written.
const workspaceQuery = `SELECT w.id, COALESCE(w.executor, ''), w.name, w.removed_at IS NOT NULL,
	w.real_path, w.kind, COALESCE(w.default_branch, ''), w.login_path, w.ide_hook_written FROM workspace w `

const folderQuery = `SELECT r.workspace_id, r.id, r.real_path, r.kind, COALESCE(r.default_branch, ''), r.login_path,
	r.ide_hook_written FROM workspace_root r WHERE r.removed_at IS NULL `

// primaryKind is the kind of task t's workspace: its primary folder's, or
// the old column for a workspace from before migration 0004.
const primaryKind = `COALESCE((SELECT r.kind FROM workspace_root r WHERE r.workspace_id = w.id AND r.removed_at IS NULL
	ORDER BY r.ordinal LIMIT 1), w.kind)`

func scanWorkspace(sc interface{ Scan(...any) error }) (WorkspaceInfo, FolderInfo, error) {
	var w WorkspaceInfo
	var old FolderInfo
	var exec string
	err := sc.Scan(&w.ID, &exec, &w.Name, &w.Removed, &old.RealPath, &old.Kind, &old.DefaultBranch, &old.LoginPath,
		&old.IDEHookWritten)
	w.Executor = Executor(exec)
	return w, old, err
}

// withFolders fills in the folders of ws from the store; a workspace with
// no folder rows gets its old single folder.
func (s *Store) withFolders(ctx context.Context, ws []WorkspaceInfo, old []FolderInfo, where string, args ...any) error {
	rows, err := s.db.QueryContext(ctx, folderQuery+where+` ORDER BY r.workspace_id, r.ordinal`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	at := map[int64]int{}
	for i, w := range ws {
		at[w.ID] = i
	}
	for rows.Next() {
		var id int64
		var f FolderInfo
		if err := rows.Scan(&id, &f.ID, &f.RealPath, &f.Kind, &f.DefaultBranch, &f.LoginPath, &f.IDEHookWritten); err != nil {
			return err
		}
		if i, ok := at[id]; ok {
			ws[i].Folders = append(ws[i].Folders, f)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range ws {
		if len(ws[i].Folders) == 0 && ws[i].Executor == "" {
			ws[i].Folders = []FolderInfo{old[i]}
		}
		if len(ws[i].Folders) > 0 {
			p := ws[i].Folders[0]
			ws[i].RealPath, ws[i].Kind, ws[i].DefaultBranch, ws[i].LoginPath = p.RealPath, p.Kind, p.DefaultBranch, p.LoginPath
		}
	}
	return nil
}

// Workspace returns the workspace with ID id, removed or not.
func (s *Store) Workspace(ctx context.Context, id int64) (WorkspaceInfo, error) {
	w, old, err := scanWorkspace(s.db.QueryRowContext(ctx, workspaceQuery+`WHERE w.id=?`, id))
	if err != nil {
		return w, notFound(err)
	}
	ws := []WorkspaceInfo{w}
	err = s.withFolders(ctx, ws, []FolderInfo{old}, `AND r.workspace_id=?`, id)
	return ws[0], err
}

// Workspaces lists the live (not removed) workspaces of exec in ID order;
// exec "" lists those of both executors.
func (s *Store) Workspaces(ctx context.Context, exec Executor) ([]WorkspaceInfo, error) {
	rows, err := s.db.QueryContext(ctx, workspaceQuery+`WHERE w.removed_at IS NULL AND (?1 = '' OR w.executor = ?1) ORDER BY w.id`,
		string(exec))
	if err != nil {
		return nil, err
	}
	var out []WorkspaceInfo
	var old []FolderInfo
	for rows.Next() {
		w, o, err := scanWorkspace(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out, old = append(out, w), append(old, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	err = s.withFolders(ctx, out, old, `AND r.workspace_id IN (SELECT id FROM workspace WHERE removed_at IS NULL)`)
	return out, err
}

// WelcomeWorkspace is the name and kind (its primary folder's) of the
// workspace the welcome text of a new binding names: the first one of the
// executor of the binding's line or newest draft, else the first one
// added; empty when there is none yet (the binding comes before the
// workspace in the wizard).
func WelcomeWorkspace(ctx context.Context, db *sql.DB, bindingID int64) (name, kind string) {
	err := db.QueryRowContext(ctx, `SELECT w.name, r.kind FROM workspace w JOIN workspace_root r ON r.workspace_id = w.id
		WHERE w.removed_at IS NULL AND r.removed_at IS NULL
		ORDER BY w.executor IS NOT (SELECT e.executor FROM setup_profile p JOIN executor_profile e ON e.id = p.executor_profile_id
			WHERE p.binding_id = ? ORDER BY p.effective DESC, p.id DESC LIMIT 1), w.id, r.ordinal LIMIT 1`, bindingID).Scan(&name, &kind)
	if err != nil {
		return "", ""
	}
	return name, kind
}
