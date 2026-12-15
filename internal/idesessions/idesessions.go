// Package idesessions lists and takes over the owner's IDE sessions
// (/list, /use: R9.1, R9.2) and pushes a message when a Kiro IDE session
// finishes a turn (R9.3), as design「接手 IDE 会话和 IDE 完成推送」says.
//
// The owner's session records are read here, by the background process
// and outside any sandbox; nothing of them reaches IM except a session's
// title and, in a push, its last reply. /use never changes the original: a
// Kiro session directory is copied into AgentRelay's own KIRO_HOME with its
// ID unchanged (P35, P36), a Codex thread is forked (P37). The copy then
// belongs to a new task (source session_import) that the next message
// continues; when it cannot be continued, the first round starts a new
// session with the original's last turns in its prompt.
//
// Service implements scheduler.Sessions and scheduler.SessionPrompts, and
// its IDENotify is app.Components.IDENotify. Hooks writes and removes the
// workspace hook files of the IDE push for the setup page.
package idesessions

import (
	"agentrelay/internal/appmode"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// Settings are the setup page settings the push needs.
type Settings struct {
	// Shared: Kiro runs share the owner's ~/.kiro sessions (「和 IDE 一样」
	// and 完全权限): a taken-over IDE session is continued in place, not
	// copied.
	Shared        bool
	NotifyBinding int64 // the notification chat's binding; 0: none yet
	IDEPush       bool  // R9.3, off by default
	// PushTo is where IDE pushes go: PushDM (also ""), PushGroup or
	// PushBoth; PushGroupChat is the group's chat (Lark, the notification
	// chat's bot is in it).
	PushTo        string
	PushGroupChat string
}

// Where IDE pushes go (kiro-bridge's lark-notify.target: dm, group, both).
const (
	PushDM    = "dm"
	PushGroup = "group"
	PushBoth  = "both"
)

// Config wires a Service. DB, Store, Notifier, AppData and KiroSessions
// are required.
type Config struct {
	DB       *sql.DB
	Store    *task.Store
	Notifier scheduler.Notifier
	// Settings returns the current setup settings; nil means no push.
	Settings func() Settings
	// Quota is the Kiro account's credits for the push's footer
	// (kirousage.Usage.Text); nil leaves it out.
	Quota func() string
	// AppData is the application data directory, its real path.
	AppData string
	// KiroHome is AgentRelay's own KIRO_HOME; empty is <AppData>/kiro-home.
	KiroHome string
	// KiroSessions is the owner's ~/.kiro/sessions, read only.
	KiroSessions string
	// KiroIDE is Kiro IDE's workspaceStorage (~/Library/Application
	// Support/Kiro/User/workspaceStorage), read only: /list shows the
	// sessions open in its windows, its 「Active Sessions」. "": not read.
	KiroIDE string
	// Codex reaches the owner's Codex threads; nil: Codex sessions can be
	// neither listed nor taken over.
	Codex Codex
	// Now is the clock; nil is time.Now. Location is for the times shown
	// in /list; nil is time.Local.
	Now      func() time.Time
	Location *time.Location
	// Logf gets diagnostics: codes and IDs, never titles or contents.
	Logf func(format string, args ...any)
}

// Service is safe for concurrent use.
type Service struct {
	cfg   Config
	db    *sql.DB
	store *task.Store
	owner KiroStore // the owner's sessions
	own   KiroStore // AgentRelay's KIRO_HOME/sessions
	now   func() time.Time
	loc   *time.Location

	importMu sync.Mutex    // Kiro imports: the duplicate check and the move into KIRO_HOME
	pushes   chan struct{} // bounds pushes being worked on
	wg       sync.WaitGroup
	mu       sync.Mutex
	closed   bool
}

var (
	_ scheduler.Sessions        = (*Service)(nil)
	_ scheduler.SessionPrompts  = (*Service)(nil)
	_ scheduler.TaskCleaner     = (*Service)(nil)
	_ scheduler.SessionTitles   = (*Service)(nil)
	_ scheduler.SessionSettings = (*Service)(nil)
)

// New checks cfg and returns a Service.
func New(cfg Config) (*Service, error) {
	switch {
	case cfg.DB == nil || cfg.Store == nil || cfg.Notifier == nil:
		return nil, errors.New("idesessions: DB, Store and Notifier are required")
	case !filepath.IsAbs(cfg.AppData) || !filepath.IsAbs(cfg.KiroSessions):
		return nil, errors.New("idesessions: AppData and KiroSessions must be absolute paths")
	}
	if cfg.KiroHome == "" {
		cfg.KiroHome = filepath.Join(cfg.AppData, "kiro-home")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	if cfg.Settings == nil {
		cfg.Settings = func() Settings { return Settings{} }
	}
	s := &Service{cfg: cfg, db: cfg.DB, store: cfg.Store, owner: KiroStore{Root: cfg.KiroSessions},
		own: KiroStore{Root: filepath.Join(cfg.KiroHome, "sessions")}, now: cfg.Now, loc: cfg.Location,
		pushes: make(chan struct{}, 4)}
	// Imports cut short by a crash leave their staging directory behind.
	if err := os.RemoveAll(s.stagingRoot()); err != nil {
		s.logf("idesessions: staging cleanup: %v", err)
	}
	return s, nil
}

// Close waits for the pushes being worked on; later ones are dropped.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Service) logf(format string, args ...any) {
	if s.cfg.Logf != nil {
		s.cfg.Logf(format, args...)
	}
}

// importDir is the working directory of a Codex fork until its first run
// resumes it in the task's workspace: an existing directory that is no workspace, so the fork never
// shows up among the owner's sessions of a workspace.
func (s *Service) importDir() string { return filepath.Join(s.cfg.AppData, "ide-import") }

// stagingRoot holds Kiro session copies until their task has a number.
func (s *Service) stagingRoot() string { return filepath.Join(s.importDir(), "staging") }

// liveWorkspace returns the workspace of exec with a folder whose real
// path is one of paths, trying them in order (design: the first one that
// matches).
func (s *Service) liveWorkspace(ctx context.Context, exec task.Executor, paths []string) (task.WorkspaceInfo, bool, error) {
	live, err := s.store.Workspaces(ctx, exec)
	if err != nil || exec == "" {
		return task.WorkspaceInfo{}, false, err
	}
	w, ok := matchWorkspace(live, paths)
	return w, ok, nil
}

// matchWorkspace compares the paths of a session record, in order, with
// the real paths of the workspaces' folders: equal as recorded, or once
// the record's symbolic links are resolved.
func matchWorkspace(live []task.WorkspaceInfo, paths []string) (task.WorkspaceInfo, bool) {
	for _, p := range paths {
		cands := []string{p}
		if r, err := filepath.EvalSymlinks(p); err == nil && r != p {
			cands = append(cands, r)
		}
		for _, w := range live {
			for _, f := range w.Folders {
				for _, c := range cands {
					if c == f.RealPath {
						return w, true
					}
				}
			}
		}
	}
	return task.WorkspaceInfo{}, false
}

// lineExecutor is the executor of the binding's effective line, "" when it
// has none.
func (s *Service) lineExecutor(ctx context.Context, bindingID int64) (task.Executor, error) {
	var exec string
	err := s.db.QueryRowContext(ctx, `SELECT e.executor FROM setup_profile p JOIN executor_profile e ON e.id = p.executor_profile_id
		WHERE p.binding_id=? AND p.effective=1`, bindingID).Scan(&exec)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return task.Executor(exec), err
}

func (s *Service) intakePaused(ctx context.Context) (bool, error) {
	var state string
	err := s.db.QueryRowContext(ctx, `SELECT state FROM intake_state WHERE id=1`).Scan(&state)
	return state == "paused", err
}

// listCache is chat_state.list_cache: what the numbers of the chat's last
// /list stand for.
type listCache struct {
	Executor task.Executor `json:"executor"`
	Items    []cacheItem   `json:"items"`
}

type cacheItem struct {
	N     int    `json:"n"`
	ID    string `json:"id"`
	Title string `json:"title"`         // as shown in the list
	Cwd   string `json:"cwd,omitempty"` // Codex: the thread's working directory
}

// saveCache replaces the chat's /list cache, creating its chat_state row
// without a current workspace (internal/task fills in the first one of the
// line's executor when the chat is next used).
func (s *Service) saveCache(ctx context.Context, bindingID int64, c listCache) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	now := s.now().UnixMilli()
	_, err = s.db.ExecContext(ctx, `INSERT INTO chat_state (binding_id, list_cache, list_cached_at, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(binding_id) DO UPDATE SET list_cache=excluded.list_cache, list_cached_at=excluded.list_cached_at,
		updated_at=excluded.updated_at`, bindingID, string(b), now, now)
	return err
}

// loadCache returns the chat's /list cache; ok is false without one.
func (s *Service) loadCache(ctx context.Context, bindingID int64) (listCache, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT list_cache FROM chat_state WHERE binding_id=?`, bindingID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || err == nil && raw == "" {
		return listCache{}, false, nil
	}
	if err != nil {
		return listCache{}, false, err
	}
	var c listCache
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return listCache{}, false, nil // unreadable: as if there were none
	}
	return c, true, nil
}

// displayTitle shortens a title to one line for IM.
func displayTitle(title, id string) string {
	t := strings.Join(strings.Fields(title), " ")
	if t == "" {
		short := strings.TrimPrefix(id, "sess_")
		if len(short) > 8 {
			short = short[:8]
		}
		return "会话 " + short
	}
	const max = 30
	if utf8.RuneCountInString(t) > max {
		r := []rune(t)
		t = string(r[:max]) + "…"
	}
	return t
}

var executorNames = map[task.Executor]string{task.Kiro: "Kiro", task.Codex: "Codex", task.Claude: "Claude Code"}

var pauseReasons = map[string]string{
	task.PauseLoginExpired:         "执行器登录过期",
	task.PauseVersionUnverified:    "执行器版本未经验证",
	task.PauseGuardSelfcheckFailed: "钩子自检没通过",
	task.PauseConfigCheckFailed:    "配置检查没通过",
	task.PauseDependencyMissing:    "依赖缺失",
}

// Texts of the replies (the card renderer sends them as they are).
const (
	textIntakePaused = "已暂停接单，发 /resume 恢复"
	textNoLine       = "这个私聊还没有配置好，先在引导页完成配置。"
	textNoList       = "先发 /list 看看有哪些会话，再用 /use 编号 接手。"
	textRelist       = "这个私聊换了执行器，先重新发 /list。"
	textGone         = "找不到这个会话了，先重新发 /list。"
	textStaleList    = "这个会话不在最新的列表里了，先重新发 /list。"
	textNoNoticeGone = "找不到这个会话了。"
)

func textAddFirst(path string) string {
	return "先在引导页添加 " + filepath.Base(path) + "，再接手这个会话。"
}

func textNotInList(n int) string {
	return fmt.Sprintf("上次的列表里没有第 %d 个会话，先发 /list 看一下。", n)
}

// refusal is the reply for an import that internal/task refused.
func (s *Service) refusal(ctx context.Context, err error, out task.Intake, exec task.Executor) string {
	switch {
	case errors.Is(err, task.ErrIntakePaused):
		return textIntakePaused
	case errors.Is(err, task.ErrLinePaused):
		reason := pauseReasons[out.PauseReason]
		if reason == "" {
			reason = "需要处理"
		}
		if name := executorNames[exec]; name != "" {
			reason = strings.Replace(reason, "执行器", name+" ", 1)
		}
		return "这条线路暂停了（" + reason + "），恢复之前不接新任务。回到电脑" + appmode.Open() + "，按引导页的提示处理。"
	case errors.Is(err, task.ErrKindUnverified):
		kind := "这类工作区"
		if w, err := s.store.Workspace(ctx, out.WorkspaceID); err == nil {
			kind = map[string]string{task.KindGit: "git 仓库", task.KindPlain: "普通文件夹"}[w.Kind]
		}
		return executorNames[exec] + " 还没有在" + kind + "上验证过，先在引导页验证一下。"
	case errors.Is(err, task.ErrWorkspaceRemoved):
		if w, err := s.store.Workspace(ctx, out.WorkspaceID); err == nil {
			return textAddFirst(w.RealPath)
		}
		return "这个会话的工作区已经移除了，先在引导页添加。"
	}
	return "没能接手这个会话。"
}
