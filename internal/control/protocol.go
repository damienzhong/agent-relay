// Package control is control.sock, the local socket the GUI process and the
// agentrelay CLI use to reach the background (design「macOS 分发及启动」):
// ping, status, stop, setup page tickets, ide-notify, and the long poll
// through which the GUI process takes the operations that need a GUI
// session (folder panel, moving the app, notifications, login item).
//
// A connection carries one request line and gets one reply line, both JSON
// objects. Before reading the request the server looks up the peer
// (LOCAL_PEERPID) and refuses it when it belongs to a managed executor
// process tree (proc.Managed: the executor, its process group, recorded
// descendants that left the group, and their descendants) or runs inside a
// sandbox. The executors' sandboxes do not stop the AI from connecting to
// the socket (verification/task-1-v4.md P18), so this check is what keeps
// it from getting a setup ticket, stopping the background or forging an
// IDE notification.
package control

import (
	"encoding/json"
	"fmt"
	"regexp"
	"time"
)

// Ops.
const (
	OpPing      = "ping"
	OpStatus    = "status"
	OpStop      = "stop"
	OpTicket    = "ticket"
	OpIDENotify = "ide-notify"
	OpGUINext   = "gui-next"
	OpGUIResult = "gui-result"
	// OpWT is `agentrelay wt`: the work sites (internal/wt). It is the one
	// op a phone task's process may use; the reply says nothing of the
	// background beyond the command's result.
	OpWT = "wt"
)

// MaxWTWait bounds one wt command: the owner's answer to a write (10
// minutes on the phone at most) and the reading (3 minutes at most).
const MaxWTWait = 15 * time.Minute

// Error codes in Reply.Error.
const (
	CodeRefused        = "refused"         // the peer is in an executor's process tree or a sandbox
	CodeBadRequest     = "bad_request"     // not one JSON line, or missing fields
	CodeUnknownOp      = "unknown_op"      // op not known
	CodeUnavailable    = "unavailable"     // the background has nothing to answer it with
	CodeStopping       = "stopping"        // the background is shutting down
	CodeUnknownRequest = "unknown_request" // gui-result for a request that is not outstanding
	CodeFailed         = "failed"          // the handler failed; Message says why
)

// States of the background in Reply.State and Status.State.
const (
	StateStarting = "starting"
	StateRunning  = "running"
	StateStopping = "stopping"
)

// Limits.
const (
	// MaxRequest bounds a request line (ide-notify carries the IDE's hook
	// input, base64 encoded).
	MaxRequest = 4 << 20
	// MaxEvent bounds the ide-notify event the CLI sends.
	MaxEvent = 1 << 20
	// MaxGUIWait bounds the wait of one gui-next.
	MaxGUIWait = 60 * time.Second
	// maxPath is the longest socket path: sockaddr_un.sun_path is 104 bytes
	// on macOS, including the terminating NUL.
	maxPath = 103
)

// Request is one request line. Op selects which other fields count.
type Request struct {
	Op string `json:"op"`

	// ide-notify: the hook input the IDE wrote to agentrelay ide-notify,
	// cut at MaxEvent (Truncated).
	Event     []byte `json:"event,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`

	// gui-next: how long to wait for a GUI request, at most MaxGUIWait.
	WaitMS int `json:"wait_ms,omitempty"`

	// gui-result: the request answered and either its result or an error
	// code (GUICancelled …) with a message.
	ID      string          `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
	Message string          `json:"message,omitempty"`

	// wt: the command (wt.Request).
	WT json.RawMessage `json:"wt,omitempty"`
}

// Reply is one reply line.
type Reply struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`   // a Code… constant when OK is false
	Message string `json:"message,omitempty"` // for people, redacted

	// ping and stop
	PID     int    `json:"pid,omitempty"`
	Version string `json:"version,omitempty"`
	State   string `json:"state,omitempty"`

	// status
	Status *Status `json:"status,omitempty"`

	// ticket: http://127.0.0.1:<port>/setup#<ticket>
	URL string `json:"url,omitempty"`

	// gui-next: nil when no request came within the wait.
	Request *GUIRequest `json:"request,omitempty"`

	// wt: the command's result (wt.Reply).
	WT json.RawMessage `json:"wt,omitempty"`
}

// Status is what `agentrelay status` shows.
type Status struct {
	PID        int       `json:"pid"`
	Version    string    `json:"version"`
	State      string    `json:"state"`
	StartedAt  time.Time `json:"started_at"`
	DataDir    string    `json:"data_dir"`
	Executable string    `json:"executable"`
	Lines      []Line    `json:"lines"`
	Tasks      []Task    `json:"tasks"`
	// TeamTasks are the AI team's dispatches under way (协作任务).
	TeamTasks []TeamTask `json:"team_tasks,omitempty"`
	// DevChat is the local simulated channel's address when the
	// background runs with --dev, empty otherwise.
	DevChat string `json:"dev_chat,omitempty"`
	// Intake is the intake switch (R10.1): open or paused.
	Intake string `json:"intake,omitempty"`
	// Notes are redacted problems met while taking the snapshot.
	Notes []string `json:"notes,omitempty"`
}

// Line is one configured line: a bound private chat and its executor.
type Line struct {
	Channel  string `json:"channel"`  // "lark", "dingtalk"
	Executor string `json:"executor"` // "kiro", "codex"
	// State is the setup_profile line state: draft, waiting_for_owner,
	// verifying, active, paused.
	State       string `json:"state"`
	PauseReason string `json:"pause_reason,omitempty"` // setup_profile pause reason code
	Connection  string `json:"connection,omitempty"`   // IM connection: online, connecting, offline
	// ConnectionCode is why the connection is not online, when the channel
	// says: secret_missing, bad_credentials, refused, …
	ConnectionCode string `json:"connection_code,omitempty"`
	Login          string `json:"login,omitempty"` // executor login: ok, expired, unknown
}

// Task is a task with a round running, waiting for approval or queued.
type Task struct {
	Number    int64     `json:"number"`
	Channel   string    `json:"channel"`
	Workspace string    `json:"workspace"` // workspace name
	State     string    `json:"state"`     // running, waiting_approval, queued
	Since     time.Time `json:"since"`
	Queued    int       `json:"queued,omitempty"` // rounds queued behind it
}

// TeamTask is one AI team dispatch under way.
type TeamTask struct {
	Code    string    `json:"code"` // T-12
	Title   string    `json:"title"`
	Member  string    `json:"member"`
	Tool    string    `json:"tool"`              // kiro, codex, claude
	Session string    `json:"session,omitempty"` // "" until the tool made one
	Since   time.Time `json:"since"`
}

// Snapshot is the part of Status that the scheduler and the channels know.
type Snapshot struct {
	Lines []Line
	Tasks []Task
	Notes []string
}

// Ticket is a one-time setup page ticket, issued by the setup service.
type Ticket struct {
	Port  int    // the setup page's port on 127.0.0.1
	Value string // URL-safe, goes into the URL fragment
}

var ticketRE = regexp.MustCompile(`^[A-Za-z0-9_-]{16,512}$`)

// URL is the address to open: http://127.0.0.1:<port>/setup#<ticket>.
func (t Ticket) URL() (string, error) {
	if t.Port <= 0 || t.Port > 65535 || !ticketRE.MatchString(t.Value) {
		return "", fmt.Errorf("control: malformed ticket for port %d", t.Port)
	}
	return fmt.Sprintf("http://127.0.0.1:%d/setup#%s", t.Port, t.Value), nil
}

// GUIRequest is an operation the background asks the GUI process to do.
type GUIRequest struct {
	ID     string          `json:"id"`
	Kind   string          `json:"kind"` // a GUI… kind
	Params json.RawMessage `json:"params,omitempty"`
}

// GUI request kinds. Each lists its params and result types; a request
// that fails is answered with an error code instead of a result.
const (
	// GUIPickFolder: NSOpenPanel for one folder. PickFolderParams →
	// PickFolderResult (the real path, symlinks resolved); GUICancelled.
	GUIPickFolder = "pick_folder"
	// GUIAppLocation: where the app runs. No params → AppLocationResult.
	GUIAppLocation = "app_location"
	// GUIMoveApp: move the app to /Applications (admin users directly,
	// other users after an administrator authorization), or to
	// ~/Applications when that is refused, then relaunch it from there.
	// No params → MoveAppResult. The GUI unloads the LaunchAgent before
	// moving, which stops the background, rewrites its definition for the
	// new location, and the moved copy loads it and opens a new setup
	// page; so on success the answer usually finds no background and the
	// page just loses its connection. GUITargetExists (an AgentRelay.app
	// is already in /Applications) comes while the background still
	// runs; after a failed move (GUIFailed) the GUI loads the LaunchAgent
	// again, shows an alert and reopens the setup page.
	GUIMoveApp = "move_app"
	// GUINotificationPermission: ask for notification permission. No
	// params → NotificationPermissionResult.
	GUINotificationPermission = "notification_permission"
	// GUINotify: post a notification; clicking it opens the setup page.
	// NotifyParams → NotifyResult.
	GUINotify = "notify"
	// GUIScreenshot: the owner drags a box on the screen (screencapture
	// -i), the console window out of the way meanwhile; the picture is
	// written to the path given. ScreenshotParams → ScreenshotResult;
	// GUICancelled when the owner pressed esc.
	GUIScreenshot = "screenshot"
	// GUILoginItem: the login item, the LaunchAgent
	// ~/Library/LaunchAgents/com.agentrelay.agent.plist. LoginItemParams →
	// LoginItemResult.
	GUILoginItem = "login_item"
	// GUIConfirm: a modal alert asking the owner to allow one action (a
	// work site write, internal/wt): 不允许 is the default button, and no
	// click within TimeoutSec closes it as not allowed. ConfirmParams →
	// ConfirmResult.
	GUIConfirm = "confirm"
	// GUIDismiss: close the confirm alert with the same Key (answered on
	// the phone or in the console). DismissParams → no result.
	GUIDismiss = "dismiss"
)

// Error codes the GUI answers with (Request.Error of gui-result).
const (
	GUICancelled    = "cancelled"     // the user cancelled
	GUIDenied       = "denied"        // the system or the user refused
	GUITargetExists = "target_exists" // move_app: an AgentRelay.app is already there
	GUIFailed       = "failed"        // anything else; Message says what
	GUIUnsupported  = "unsupported"   // kind not known to this GUI
	// GUIStale: the GUI process was started from an AgentRelayApp file that
	// has since been replaced (an update, a rebuild). The system can no
	// longer show panels for it, so it answers with this and quits; Submit
	// asks a new GUI process.
	GUIStale = "gui_stale"
	// GUIUnavailable is never sent by the GUI: Submit returns it when the
	// GUI process cannot be started.
	GUIUnavailable = "gui_unavailable"
)

type PickFolderParams struct {
	Prompt    string `json:"prompt,omitempty"`    // shown in the panel
	Directory string `json:"directory,omitempty"` // where the panel starts
}

type PickFolderResult struct {
	Path string `json:"path"`
}

type ScreenshotParams struct {
	Path string `json:"path"` // where the PNG goes (absolute)
}

type ScreenshotResult struct {
	Path string `json:"path"`
}

type AppLocationResult struct {
	Path string `json:"path"` // the bundle the GUI runs from
	// Translocated: SecTranslocateIsTranslocatedURL; OriginalPath is then
	// where the user put the app.
	Translocated bool   `json:"translocated"`
	OriginalPath string `json:"original_path,omitempty"`
	// Recommended: /Applications/AgentRelay.app or
	// ~/Applications/AgentRelay.app.
	Recommended bool `json:"recommended"`
}

type MoveAppResult struct {
	Path string `json:"path"` // the new location
}

type NotificationPermissionResult struct {
	Granted bool `json:"granted"`
}

type NotifyParams struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type NotifyResult struct {
	Delivered bool `json:"delivered"`
}

type ConfirmParams struct {
	Title    string `json:"title"`
	Message  string `json:"message"`
	Critical bool   `json:"critical,omitempty"` // a red stop sign (production)
	// TimeoutSec is how long the alert waits for a click.
	TimeoutSec int `json:"timeout_sec"`
	// Key names the alert for GUIDismiss.
	Key string `json:"key,omitempty"`
}

type DismissParams struct {
	Key string `json:"key"`
}

type ConfirmResult struct {
	Approved bool `json:"approved"`
	TimedOut bool `json:"timed_out,omitempty"`
}

type LoginItemParams struct {
	// status; register (write the definition and load it); unregister
	// (unload it and delete the definition).
	Action string `json:"action"`
}

type LoginItemResult struct {
	// Status: enabled (the definition is written and loaded),
	// requires_approval (written but launchd did not load it: the user
	// turned it off in System Settings → General → Login Items),
	// not_registered (no definition).
	Status string `json:"status"`
}
