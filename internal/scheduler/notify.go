package scheduler

import (
	"context"
	"time"

	"agentrelay/internal/attachments"
	"agentrelay/internal/executor"
	"agentrelay/internal/im"
	"agentrelay/internal/putback"
	"agentrelay/internal/task"
)

// Notifier receives what the owner should see, as platform-neutral
// intents. Nothing is rendered here: the card renderer (task 12) turns the
// intents into cards and text (interaction-v4.html), pages and screens
// them, delivers them with retries and rate limits and, once a card is on
// the platform, records its platform ID with task.Store.SetCardPlatformID
// so that quoted replies find it.
//
// Notify must return quickly and must not call back into the Scheduler:
// it is called from the Kiro hook's judge, which has 4.5 seconds, and from
// the event handlers. Card IDs are card rows the scheduler registered;
// every intent about one card carries the same CardID.
type Notifier interface {
	Notify(ctx context.Context, n Intent)
}

// Intent is one of TaskCard, TaskPutBack, Superseded, ApprovalCard,
// ConflictCard, Reminder, Reply and IDENotice.
type Intent interface{ intent() }

// Chat is where a card or reply goes: a binding's private chat.
type Chat struct {
	BindingID int64
	Channel   im.ID
	ChatID    string
}

// CardState is one of the five states the owner sees on a task card
// (R5.8). Waiting for an approval is shown on a running card.
type CardState string

const (
	CardQueued     CardState = "queued"      // 排队中: behind the round of the same task that is running
	CardRunning    CardState = "running"     // 正在做
	CardDone       CardState = "done"        // 做完了
	CardNotDone    CardState = "not_done"    // 没做完
	CardNeedsOwner CardState = "needs_owner" // 需要你回到电脑前
)

// Notes on a task card (TaskCard.Notes).
const (
	NoteResumeLost    = "resume_lost"     // 原会话无法恢复，已在同一份副本上重新开始
	NoteCopyRebuilt   = "copy_rebuilt"    // the copy was cleaned; made again from the workspace as it is now
	NoteCopyNotCloned = "copy_not_cloned" // the copy is a regular copy (another volume, or no clonefile)
	NoteCommitFailed  = "commit_failed"   // git: the round's changes could not be committed to the task branch
	NotePushUnknown   = "push_unknown"    // 推送结果不明，回到电脑看一下
	NotePushBehind    = "push_behind"     // the branch has commits the push AgentRelay made did not carry
	NoteRequeued      = "requeued"        // the background process restarted; the round runs again once
	NoteReplyAgain    = "reply_again"     // 可以长按回复接着做 / 再发一次
	// NoteSessionSummary is set by Sessions (task 18) on the first round of
	// an imported session that could not be continued: 原会话没法直接续上，
	// 已把最近几轮的内容带过去.
	NoteSessionSummary = "session_summary"
)

// Error codes of the scheduler itself (TaskCard.ErrorCode); the executors
// define theirs (internal/executor/kiro, internal/executor/codexapp).
const (
	ErrCopyFailed      = "copy_failed"       // the copy could not be made or restored
	ErrNoSpace         = "no_space"          // plain: not enough room for a regular copy
	ErrBranchGone      = "branch_gone"       // git: the task branch was deleted
	ErrObjectsCorrupt  = "objects_corrupt"   // git: a task object failed verification; nothing merged or committed
	ErrExecutorMissing = "executor_missing"  // the task's executor is not registered
	ErrStartFailed     = "start_failed"      // the executor could not start the run
	ErrKindUnsupported = "workspace_unknown" // the workspace kind is neither git nor plain
	// ErrWorkspaceMissing: the task's workspace is not a directory any more.
	ErrWorkspaceMissing = "workspace_missing"
)

// FileChange is one changed file of a copy.
type FileChange struct {
	Path   string // relative to the copy root, slash separated
	Change string // added, modified or deleted
}

// GitStats are the git fields of a done card.
type GitStats struct {
	Branch       string
	Commits      int // local commits on the task branch since the base commit
	Insertions   int
	Deletions    int
	MergeCommand string // run in the workspace on the default branch
}

// TaskCard is a state update of a round's task card. Every update carries
// the whole state, so the renderer can draw the card from the latest one.
type TaskCard struct {
	Chat     Chat
	CardID   int64
	ReplyTo  string // the owner's message the card answers; set on the round's first update
	TaskID   int64
	Number   int64
	RoundID  int64
	Executor task.Executor
	Kind     string // git or plain
	State    CardState
	FollowUp bool // a follow-up round: "接着 #n 做 · 同一份副本"
	// Running.
	Steps   []string // the last 4 steps, oldest first; the card's first line is "在副本里做"
	Waiting string   // the approval waiting for the owner ("等你确认"), "" when none
	Stop    bool     // Lark: show the 停止 button (task_id, stop)
	// Done.
	Reply   string       // the full final reply; the renderer pages and screens it
	Files   []FileChange // plain: changes not put back yet; git: changes since the base commit
	Git     *GitStats
	Test    *executor.TestResult
	Proxies []task.ProxyRecord // pushes and PRs AgentRelay made in the round
	Skipped []string           // ask-first actions the owner declined or let expire
	PutBack string             // plain: task.put_back_state after the round; offered shows 放回我的文件夹 / 先不放
	// NotSent are the files the reply named that were not sent, listed as
	// 「没有发送：<文件名>：<原因>」 (attachments.ReasonText); the sent ones went
	// out as replies under this card. Reply no longer has their lines.
	NotSent []attachments.Refusal
	// Not done and needs owner.
	Reason    string // task.Reason* for not done, a task.Pause* code for needs owner
	ErrorCode string // the executor's or the scheduler's error code, "" when none
	Kept      bool   // the changes stay in the copy (always true: stop, failure and timeout keep the copy)
	Notes     []string
	Elapsed   time.Duration // wall time of the round so far
	Credits   float64       // Kiro credits of the round
}

// TaskPutBack updates the put-back part of the task's newest card: a
// put-back or undo ended, or the owner chose 先不放.
type TaskPutBack struct {
	Chat      Chat
	CardID    int64
	TaskID    int64
	Number    int64
	Undo      bool
	State     string // done, failed or rolled_back (putback.Outcome.State); not_now for 先不放
	TaskState string // task.put_back_state afterwards
	At        time.Time
	Written   []string
	Kept      []string
	Held      []putback.Held
}

// Superseded marks an older task card: a newer round started, so its
// put-back buttons now say "到最新的卡片上放回".
type Superseded struct {
	Chat   Chat
	CardID int64
	TaskID int64
	Number int64
}

// PushPlan is what PushProxy will actually do for an approved push or PR:
// git push <Remote> refs/heads/<Branch>:refs/heads/<Branch>, then a PR to
// Base when PR is set.
type PushPlan struct {
	Remote string
	Branch string
	PR     bool
	Base   string
}

// ApprovalCard is an approval request (a new message) and, later, its
// decision or expiry on the same card.
type ApprovalCard struct {
	Chat       Chat
	CardID     int64
	ApprovalID int64
	TaskID     int64
	Number     int64
	State      task.Decision // "pending", approved, declined or expired
	Source     task.Source   // button, reply, timeout, stop or restart once decided
	DecidedAt  time.Time
	Summary    string // the action, redacted: rule title and target
	RuleID     string
	Push       *PushPlan // set for a push or PR AgentRelay performs
	ExpiresAt  time.Time
}

// ConflictCard asks for one choice on the files changed on the computer
// meanwhile, and later shows the choice.
type ConflictCard struct {
	Chat      Chat
	CardID    int64
	PutBackID int64
	TaskID    int64
	Number    int64
	Undo      bool // buttons 都恢复 / 都保留现在的 instead of 都用 AI 改的 / 都保留我的
	Conflicts []putback.Conflict
	Choice    string // "" while waiting, then task.ChoiceAI or task.ChoiceMine
}

// Reminder is the one-line message after a round that ran over a minute
// (a new message, so the phone rings).
type Reminder struct {
	Chat       Chat
	CardID     int64
	TaskID     int64
	Number     int64
	RoundID    int64
	Done       bool
	Conclusion string // done: the first line of the reply
	Reason     string // not done
	ErrorCode  string
}

// ReplyKind says which text reply to send.
type ReplyKind string

// Text replies (design「卡片」文本回复). The fields each one uses are listed.
const (
	ReplyHelp              ReplyKind = "help"               // Workspace: the current workspace
	ReplyUsage             ReplyKind = "usage"              // Word: the command word sent alone ("#" for a lone #n, "/use")
	ReplyNewNext           ReplyKind = "new_next"           // /new: the next message opens a new task
	ReplyWorkspaces        ReplyKind = "workspaces"         // Workspaces, Current
	ReplyWorkspaceSwitched ReplyKind = "workspace_switched" // Workspace
	ReplyWorkspaceUnknown  ReplyKind = "workspace_unknown"  // Text: what was asked; Workspaces, Current; "请用编号"
	ReplyStatus            ReplyKind = "status"             // Status
	ReplyIntakePaused      ReplyKind = "intake_paused"      // a new task or follow-up while intake is paused
	ReplyPaused            ReplyKind = "paused"             // /pause; Changed false when it already was
	ReplyResumed           ReplyKind = "resumed"            // /resume; Changed
	ReplyLinePaused        ReplyKind = "line_paused"        // Reason: the pause reason code
	ReplyKindUnverified    ReplyKind = "kind_unverified"    // Workspace, Executor: verify this kind in the setup page first
	ReplyWorkspaceRemoved  ReplyKind = "workspace_removed"  // Number: the task's workspace was removed; use /new
	ReplyNoWorkspace       ReplyKind = "no_workspace"       // no workspace to start a task in
	ReplyNotFound          ReplyKind = "not_found"          // Number: no such task in this chat
	ReplyStopped           ReplyKind = "stopped"            // Number, WorkspaceKind, Branch, CancelledQueued, Running
	ReplyNothingToStop     ReplyKind = "nothing_to_stop"    // Number (0: nothing runs in this chat), Running
	ReplyNoApproval        ReplyKind = "no_approval"        // Number: nothing waits for the owner
	ReplyAlreadyDecided    ReplyKind = "already_decided"    // Number, Decision, Source
	ReplyMerge             ReplyKind = "merge"              // Number, Branch, MergeCommand: 放回 or 撤回 on a git task
	ReplyPutBackRefused    ReplyKind = "put_back_refused"   // Number, Reason: a Refuse* code
	ReplyPutBackDone       ReplyKind = "put_back_done"      // Number, Workspace, PutBack
	ReplyPutBackFailed     ReplyKind = "put_back_failed"    // Number, PutBack (restored, can put back again); Reason "error" when it could not settle
	ReplyNotNow            ReplyKind = "not_now"            // Number
	ReplyUndoRefused       ReplyKind = "undo_refused"       // Number, Reason: a Refuse* code
	ReplyUndoDone          ReplyKind = "undo_done"          // Number, Workspace, PutBack
	ReplyChoiceStale       ReplyKind = "choice_stale"       // already chosen
	ReplyNoChoice          ReplyKind = "no_choice"          // Number: no conflict card waits for a choice
	ReplySessions          ReplyKind = "sessions"           // Text: /list, /use and IDE replies, rendered by Sessions (task 18)
	ReplyUnavailable       ReplyKind = "unavailable"        // Word: /list, /use or an IDE reply before task 18
	ReplyFilesNotReceived  ReplyKind = "files_not_received" // Number, Files: the owner's files not received and why (attachments.ReasonText)
	ReplyWorkspaceMoved    ReplyKind = "workspace_moved"    // Workspace: 原来的工作区已移除，当前工作区改为 <名字> (nil when none is left)
	// ReplyNotice is a message of internal/ops in the notification chat
	// (R10.2–R10.4: 恢复在线, missing dependencies and their recovery, the
	// daily status). Text is rendered by ops; ReplyTo is empty, so it goes
	// out as a new message.
	ReplyNotice ReplyKind = "notice"
)

// Refusal reasons (Reply.Reason) of put-back and undo replies.
const (
	RefuseRoundInProgress  = "round_in_progress" // #n 还在做，做完再放回
	RefuseChoicePending    = "choice_pending"    // 先在冲突卡片上选一下
	RefuseNotLatest        = "not_latest_card"   // 到最新的卡片上放回
	RefuseBusy             = "busy"              // a put-back or undo is being written
	RefuseNothing          = "nothing"           // nothing to put back or undo
	RefuseWorkspaceRemoved = "workspace_removed" // the task's workspace was removed
	RefuseUndoExpired      = "undo_expired"      // more than 7 days ago
	RefuseUndoSuperseded   = "undo_superseded"   // a later put-back came after it
	RefuseAlreadyUndone    = "already_undone"    // undone before
)

// Reply is a text reply in the chat.
type Reply struct {
	Chat            Chat
	ReplyTo         string // the owner's message it answers
	Kind            ReplyKind
	Number          int64
	Word            string
	Reason          string
	WorkspaceKind   string // git or plain: where the changes stay (ReplyStopped)
	Branch          string
	MergeCommand    string
	CancelledQueued int
	Running         []int64 // numbers of the chat's tasks still running or queued
	Changed         bool
	Workspace       *task.WorkspaceInfo
	Workspaces      []task.WorkspaceInfo
	Current         int64 // the chat's current workspace ID
	Executor        task.Executor
	Status          *task.Status
	Decision        task.Decision
	Source          task.Source
	PutBack         *putback.Outcome
	Text            string
	Files           []attachments.Refusal
}

// IDENotice is an IDE completion push (R9.3), a new message in the
// notification chat: 「IDE 里的「<Title>」做完了：<Conclusion>」. The renderer
// pages and screens Conclusion like a full reply and records the platform
// ID of the message on CardID (a card of kind ide_notice that carries the
// session), so a long-press reply on it reaches Sessions.FromNotice.
type IDENotice struct {
	Chat       Chat
	CardID     int64
	SessionID  string // the IDE session, for diagnostics only
	Workspace  string // the workspace's name
	Title      string
	Conclusion string // the session's last assistant reply
}

func (TaskCard) intent()     {}
func (TaskPutBack) intent()  {}
func (Superseded) intent()   {}
func (ApprovalCard) intent() {}
func (ConflictCard) intent() {}
func (Reminder) intent()     {}
func (Reply) intent()        {}
func (IDENotice) intent()    {}
