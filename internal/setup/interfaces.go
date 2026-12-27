package setup

import (
	"agentrelay/internal/wt"
	"context"
	"errors"
	"os"

	"agentrelay/internal/executor"
	"agentrelay/internal/kiroauth"
)

// ErrCancelled is returned by GUI pickers when the owner closes the panel.
var ErrCancelled = errors.New("setup: cancelled by the owner")

// GUI is what the app's GUI process does for the background (design「macOS
// 分发及启动」): the background has no GUI session, so the panels, the move,
// notifications and the login item go through it. Task 14 implements it
// over control.sock; tests use a fake.
// Screenshotter is a GUI that can take a screenshot (截屏): the owner
// drags a box, the PNG goes to path; ErrCancelled when he pressed esc.
type Screenshotter interface {
	Screenshot(ctx context.Context, path string) error
}

type GUI interface {
	// AppStatus reports where the app runs.
	AppStatus(ctx context.Context) (AppStatus, error)
	// MoveApp moves the app to /Applications when the account may write
	// there, otherwise to ~/Applications, never asking for an
	// administrator, and relaunches it from there.
	MoveApp(ctx context.Context) (MoveResult, error)
	// LoginItem reports whether the LaunchAgent is written and loaded.
	LoginItem(ctx context.Context) (LoginItemState, error)
	// OpenSettings opens a System Settings pane.
	OpenSettings(ctx context.Context, pane SettingsPane) error
	// PickFolder shows NSOpenPanel for a folder and returns its path;
	// ErrCancelled when the owner closes it.
	PickFolder(ctx context.Context) (string, error)
	// PickExecutable shows NSOpenPanel for an executable file (R2.1).
	PickExecutable(ctx context.Context) (string, error)
	// RequestNotifications asks for notification permission. It is called
	// only when the owner clicks 「提醒我」.
	RequestNotifications(ctx context.Context) (granted bool, err error)
	// Notify posts a notification; clicking it opens the setup page.
	Notify(ctx context.Context, n Notification) error
}

// AppStatus is the app's location.
type AppStatus struct {
	Path           string `json:"path"`
	InApplications bool   `json:"in_applications"` // /Applications or ~/Applications
	Translocated   bool   `json:"translocated"`    // SecTranslocateIsTranslocatedURL
	Admin          bool   `json:"admin"`           // the user can write /Applications
}

// MoveResult is the outcome of MoveApp. Code is "no_permission" when the
// account cannot write there.
type MoveResult struct {
	Moved      bool   `json:"moved"`
	Dest       string `json:"dest,omitempty"`
	Relaunched bool   `json:"relaunched"`
	Code       string `json:"code,omitempty"`
}

// LoginItemState is the GUI process's login_item status of the
// LaunchAgent (control.LoginItemResult).
type LoginItemState string

const (
	LoginItemEnabled          LoginItemState = "enabled"           // written and loaded
	LoginItemRequiresApproval LoginItemState = "requires_approval" // written, not loaded: turned off in 登录项
	LoginItemNotRegistered    LoginItemState = "not_registered"    // no definition file
)

// SettingsPane names a System Settings location.
type SettingsPane string

const (
	PaneLoginItems      SettingsPane = "login_items"       // 通用 → 登录项
	PaneFilesAndFolders SettingsPane = "files_and_folders" // 隐私与安全性 → 文件与文件夹
	PaneNotifications   SettingsPane = "notifications"     // 通知 → AgentRelay
)

// Notification is a macOS notification about a step whose waiting check
// changed.
type Notification struct {
	Title string
	Body  string
	Step  string // the step to open when clicked
}

// SecretStore is the secret file (internal/secret.File). Setup only
// writes; channels read.
// WorkSites is 工作站点 (*wt.Service): the console's page and its changes.
type WorkSites interface {
	View(ctx context.Context) wt.View
	Action(ctx context.Context, args map[string]string) (string, error)
}

type SecretStore interface {
	Set(service, account, value string) error
}

// IDELogin is 「复用 Kiro IDE 登录」 (R2.2), over internal/kiroauth.
type IDELogin interface {
	// Present reports whether Kiro IDE's login file exists. It reads
	// nothing from it.
	Present() bool
	// Sync copies the IDE's login to kiro-cli under kiroauth's rules.
	Sync(ctx context.Context) (kiroauth.Result, error)
}

// RunVerifier does an executor's real run in a synthetic directory (design
// 「验通」, the executor part). internal/setup/runcheck implements it with
// the real executors; tests use fixtures.
type RunVerifier interface {
	Verify(ctx context.Context, req VerifyRequest) (VerifyResult, error)
}

// VerifyRequest is one real-run verification.
type VerifyRequest struct {
	Executor string // Kiro or Codex
	CLIPath  string // real path of the CLI
	HomeDir  string // KIRO_HOME or CODEX_HOME of the profile
	Model    string
	Effort   string
	Kind     string // KindGit or KindPlain: the synthetic directory's type
	// Dir is an empty directory under the application data directory for
	// the synthetic repository or folder; setup removes it afterwards.
	Dir string
	// Env is the environment of a real run; DataDir is the real
	// application data directory.
	Env executor.Env
	// Git is the git to build the synthetic repository with (KindGit).
	Git string
}

// VerifyResult lists the design's checks for the executor in order (Kiro:
// version, hook self-check, login, runStarted.engine, sandboxStatus, the
// guard request; Codex: version, config/read, login, thread/start sandbox,
// requestApproval). It passed when every item passed.
type VerifyResult struct {
	Items []Item
	// EffortOffers are the efforts the model accepts when it did not take
	// the profile's effort (Kiro stderr "failed to set effort").
	EffortOffers []string
}

// Passed reports whether every check passed.
func (r VerifyResult) Passed() bool { return Result{Items: r.Items}.Passed() }

// KiroIDELogin adapts kiroauth's syncer (kiroauth.DefaultPaths) to
// 「复用 Kiro IDE 登录」. Present only checks that the IDE's token file
// exists; nothing is read until the owner turns the option on.
func KiroIDELogin(s *kiroauth.Syncer) IDELogin { return ideLogin{s} }

type ideLogin struct{ s *kiroauth.Syncer }

func (l ideLogin) Present() bool {
	_, err := os.Stat(l.s.Paths.IDEToken)
	return err == nil
}

func (l ideLogin) Sync(ctx context.Context) (kiroauth.Result, error) { return l.s.Sync(ctx) }

// HookFiles writes and removes the hook files of the IDE completion push
// (R9.3; idesessions.Hooks, task 18): Plan lists them before 开启, Write
// after the owner confirmed the list (also for a folder added while the
// push is on), Remove on 关闭 and when a workspace or folder is removed.
// The IDs are folder IDs (workspace_root).
type HookFiles interface {
	Plan(ctx context.Context, ids ...int64) ([]HookFile, error)
	Write(ctx context.Context, ids ...int64) ([]HookFile, error)
	Remove(ctx context.Context, ids ...int64) error
}

// HookFile is the hook file of one folder of a Kiro workspace.
type HookFile struct {
	FolderID  int64  `json:"folder_id"`         // workspace_root ID
	Workspace string `json:"workspace"`         // the workspace's name
	File      string `json:"file"`              // <folder>/.kiro/hooks/agentrelay-ide-done.json
	Exclude   string `json:"exclude,omitempty"` // git: <folder>/.git/info/exclude gets one line
	// State: new (would be written), ours (AgentRelay's file is there),
	// conflict (another file has the name; it is left alone and the folder
	// gets no push).
	State string `json:"state"`
}

// Hook file states.
const (
	HookNew      = "new"
	HookOurs     = "ours"
	HookConflict = "conflict"
)
