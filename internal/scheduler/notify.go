package scheduler

import (
	"context"
	"time"

	"agentrelay/internal/attachments"
	"agentrelay/internal/executor"
	"agentrelay/internal/im"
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

// Intent is one of TaskCard, ApprovalCard, Reply and IDENotice.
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
	NoteResumeLost  = "resume_lost"  // 原会话无法恢复，已重新开始
	NotePushUnknown = "push_unknown" // 推送结果不明，回到电脑看一下
	NoteRequeued    = "requeued"     // the background process restarted; the round runs again once
	NoteWaitingSlot = "waiting_slot" // as many tasks as allowed are running; it starts when one ends
	NoteReplyAgain  = "reply_again"  // 可以长按回复接着做 / 再发一次
	// NoteOfflinePrefix + "<from ms>-<to ms>": the background was offline
	// then (the Mac slept or it stopped) before this round's message; the
	// first round after a gap says it (task.TakeOfflineGap).
	NoteOfflinePrefix = "offline:"
	// NoteSessionSummary is set by Sessions (task 18) on the first round of
	// an imported session that could not be continued: 原会话没法直接续上，
	// 已把最近几轮的内容带过去.
	NoteSessionSummary = "session_summary"
)

// Error codes of the scheduler itself (TaskCard.ErrorCode); the executors
// define theirs (internal/executor/kiro, internal/executor/codexapp).
const (
	ErrExecutorMissing = "executor_missing"  // the task's executor is not registered
	ErrStartFailed     = "start_failed"      // the executor could not start the run
	ErrKindUnsupported = "workspace_unknown" // the workspace kind is neither git nor plain
	// ErrWorkspaceMissing: the task's workspace is not a directory any more.
	ErrWorkspaceMissing = "workspace_missing"
)

// FileChange is one entry of the round's file list (design「工作区」).
type FileChange struct {
	Path   string // relative to the workspace, slash separated
	Change string // added, modified or deleted
}

// GitStats are the git fields of a done card.
type GitStats struct {
	Branch string // checked out at the end of the round; "" when detached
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
	FollowUp bool // a follow-up round: "接着 #n 做"
	// Prompt is the owner's message, on the round's first update: the
	// card's title shows its start, the queued and running card quote it.
	Prompt string
	// Result is the round's result message (design「卡片」结果消息, a card
	// of kind reminder), set when the round ended other than by the
	// owner's stop: the end shows there, the task card points to it.
	Result int64
	// Moved: the owner approved an action in this round, and its progress
	// and result continue on a new task card under the approval card
	// (lark-bridge-alignment R1.4). This card collapses to 「等你确认｜…」
	// pointing down, and gets no later updates.
	Moved bool
	// From, on a moved round's new card: the card it continues (the old
	// task card: its title and quote carry over); Under: the approval card
	// it answers.
	From  int64
	Under int64
	// Running.
	Steps     []string // the last shownSteps steps, oldest first
	StepCount int      // all the steps the round took (R3.6: 共 N 步)
	Waiting   string   // the approval waiting for the owner ("等你确认"), "" when none
	Stop      bool     // Lark: show the 停止 button (task_id, stop)
	// Done.
	Reply   string       // the full final reply; the renderer pages and screens it
	Files   []FileChange // the round's file list
	Git     *GitStats
	Test    *executor.TestResult
	Proxies []task.ProxyRecord // pushes and PRs AgentRelay made in the round
	Skipped []string           // ask-first actions the owner declined or let expire
	// NotSent are the files the reply named that were not sent, listed as
	// 「没有发送：<文件名>：<原因>」 (attachments.ReasonText); the sent ones went
	// out as replies under this card. Reply no longer has their lines.
	NotSent []attachments.Refusal
	// Not done and needs owner.
	Reason    string // task.Reason* for not done, a task.Pause* code for needs owner
	ErrorCode string // the executor's or the scheduler's error code, "" when none
	Kept      bool   // the changes stay in the workspace (always true: stop, failure and timeout roll nothing back)
	Notes     []string
	Elapsed   time.Duration // wall time of the round so far
	Credits   float64       // Kiro credits of the round
	// InputTokens and OutputTokens are a custom model round's tokens.
	InputTokens, OutputTokens int64
	Model                     string // the run's model and effort; empty for the defaults
	Effort                    string
	Route                     string // why that model (自动选的原因, 你指定的); "" without a choice
	// FullAccess: the round ran with the owner's 完全权限 (no sandbox,
	// nothing asked); the card says so.
	FullAccess bool
	// The end's small print (kiro-bridge's result footer): the session's
	// context usage at the round's end (ContextKnown false: not reported),
	// the Kiro account's credits (「已用 842.1 / 10000（8%）」, "" unknown)
	// and when the round ended.
	ContextPct   float64
	ContextKnown bool
	Quota        string
	EndedAt      time.Time
	// PlanRound: the round was judged too big and its reply is a proposal
	// (v7 第 3 步); the card offers 交给研发团队 (PlanTeam names the team, ""
	// when the project has none) and 就在这里做.
	PlanRound int64
	PlanTeam  string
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
	ExpiresAt  time.Time // approvals from before they stopped expiring; zero now
	ReplyTo    string    // the owner's message that started the round; the card answers it (R1.1)
	RoundID    int64     // the round the action belongs to
	Via        string    // task.ViaConsole when decided in the console
	// NoRoundGrant: the owner turned the round grant off, approving lets
	// only this action through.
	NoRoundGrant bool
}

// ReplyKind says which text reply to send.
type ReplyKind string

// Text replies (design「卡片」文本回复). The fields each one uses are listed.
const (
	ReplyHelp              ReplyKind = "help"               // Workspace: the current workspace; Executor: the line's
	ReplyUsage             ReplyKind = "usage"              // Word: the command word sent alone ("#" for a lone #n, "/use")
	ReplyNewNext           ReplyKind = "new_next"           // /new: the next message opens a new task
	ReplyWorkspaces        ReplyKind = "workspaces"         // Workspaces, Current, Executor
	ReplyWorkspaceSwitched ReplyKind = "workspace_switched" // Workspace
	ReplyWorkspaceUnknown  ReplyKind = "workspace_unknown"  // Text: what was asked; Workspaces, Current; "请用编号"
	ReplyStatus            ReplyKind = "status"             // Status
	ReplyIntakePaused      ReplyKind = "intake_paused"      // a new task or follow-up while intake is paused
	ReplyPaused            ReplyKind = "paused"             // /pause; Changed false when it already was
	ReplyResumed           ReplyKind = "resumed"            // /resume; Changed
	ReplyLinePaused        ReplyKind = "line_paused"        // Reason: the pause reason code; Executor
	ReplyKindUnverified    ReplyKind = "kind_unverified"    // Workspace, Executor: verify this kind in the setup page first
	ReplyWorkspaceRemoved  ReplyKind = "workspace_removed"  // Number: the task's workspace was removed; use /new
	ReplyNoWorkspace       ReplyKind = "no_workspace"       // no workspace to start a task in
	ReplyNoWorkspaceFor    ReplyKind = "no_workspace_for"   // Executor, Text: the current folder; /codex 内容 and Codex has no workspace there
	ReplyExecutorLogin     ReplyKind = "executor_login"     // Executor: /codex 内容 and Codex is logged out
	ReplyNotFound          ReplyKind = "not_found"          // Number: no such task in this chat
	ReplyStopped           ReplyKind = "stopped"            // Number, CancelledQueued, Running
	ReplyStopAll           ReplyKind = "stop_all"           // Count: the tasks /stop stopped (0: none was running or queued)
	ReplyUnknown           ReplyKind = "unknown"            // Word: the "/" word that is no command; the help follows in a red card
	ReplyNothingToStop     ReplyKind = "nothing_to_stop"    // Number (0: nothing runs in this chat), Running
	ReplyNoApproval        ReplyKind = "no_approval"        // Number: nothing waits for the owner
	ReplyAlreadyDecided    ReplyKind = "already_decided"    // Number, Decision, Source
	ReplySessions          ReplyKind = "sessions"           // Sessions (/list) or Text (/use and IDE replies), rendered by Sessions (task 18)
	ReplyUnavailable       ReplyKind = "unavailable"        // Word: /list, /use or an IDE reply before task 18
	ReplyFilesNotReceived  ReplyKind = "files_not_received" // Number, Files: the owner's files not received and why (attachments.ReasonText)
	ReplyFilesNotSent      ReplyKind = "files_not_sent"     // Files: the round's files not sent and why (attachments.ReasonText), a red card under the result
	ReplyWorkspaceMoved    ReplyKind = "workspace_moved"    // Workspace: 原来的工作区已移除，当前工作区改为 <名字> (nil when none is left)
	ReplyContinue          ReplyKind = "continue"           // Number: 接着这件事 made #n the current task
	// ReplyApprovalReminder: Number's approval has waited an hour (Text:
	// what the AI wants to do); ReplyTo is the approval card.
	ReplyApprovalReminder ReplyKind = "approval_reminder"
	// ReplyProxyModel: the stand-in model for while the proxy is down is
	// now Word ("" 不换); Reason "bad" when Word cannot stand in.
	ReplyProxyModel ReplyKind = "proxy_model"
	// ReplyNotice is a message of internal/ops in the notification chat
	// (R10.3–R10.4: 已上线, missing dependencies and their recovery, the
	// daily status). Text is rendered by ops; ReplyTo is empty, so it goes
	// out as a new message.
	ReplyNotice ReplyKind = "notice"
	// ReplyWorkSiteWrite: the answer to 允许 / 不允许 on a work site write
	// from this Mac; Text says what happened.
	ReplyWorkSiteWrite ReplyKind = "wt_write"
	// ReplyWorkSiteCode: the owner's message was the one-time code a work
	// site login waited for; Text says what happened.
	ReplyWorkSiteCode ReplyKind = "wt_code"
)

// The kinds of ReplyNotice (Reply.Word), for the card's title and color.
const (
	// 代理断了 / 代理恢复了 (kiro-bridge): Choices are the stand-in models
	// the 代理断了 notice offers as buttons.
	NoticeProxyDown = "proxy_down"
	NoticeProxyBack = "proxy_back"
	NoticeMissing   = "deps_gone" // a dependency is missing (R10.3)
	NoticeRestored  = "deps_back" // the dependencies are back (R10.3)
	NoticeDaily     = "daily"     // the daily status (R10.4)
	NoticeTest      = "test"      // 发一条测试消息 in the console
	NoticeSetting   = "setting"   // a permission or setting changed in the console
	// NoticeDailyMissing is the daily status when a dependency is missing:
	// red (kiro-bridge).
	NoticeDailyMissing = "daily_missing"
	// NoticeStarted is the card of every start (kiro-bridge 已上线).
	NoticeStarted = "started"
	// NoticeWorkSiteLogin: a work site's login is gone and did not renew
	// by itself (internal/wt).
	NoticeWorkSiteLogin = "wt_login"
	// NoticeWorkSiteCode: a work site's automatic login waits for the
	// owner's one-time code (the reply is the code, WorkSiteCode).
	NoticeWorkSiteCode = "wt_code"
	// NoticeWorkSiteWrite: the AI in the IDE wants to write on a work
	// site (…Prod: a production one); Number is what 允许 and 不允许
	// answer (WorkSiteWrite). NoticeWorkSiteWriteDone: how one ended when
	// it was answered on this Mac, in the console or not at all.
	NoticeWorkSiteWrite     = "wt_write"
	NoticeWorkSiteWriteProd = "wt_write_prod"
	NoticeWorkSiteWriteDone = "wt_write_done"
	// NoticeTeam: an AI team collaboration task started, ended or could
	// not start (internal/teamrun).
	NoticeTeam = "team"
	// NoticeTeamProgress: a team step started or ended as it should
	// (progress only; held for the morning at night).
	NoticeTeamProgress = "team_progress"
	// NoticeTeamCheck: a long-term team's check reported (长期团队); Reason
	// is the title, Number the check, Count the TeamCheck* bits. Its
	// buttons are 交给研发 and 先不管; a reply quoting it adds a key result.
	NoticeTeamCheck = "team_check"
	// NoticeTeamRetro: a need's retro (复盘); Reason is the title, Number
	// the retro, Count the proposals waiting (全部采纳, 都不要).
	NoticeTeamRetro = "team_retro"
	// NoticeConfig: a write-back of a project's configuration (写回项目文件);
	// Reason is the title, Number the change, Count which buttons
	// (ConfigWaiting 批准合进 main · 不要, ConfigFailed 重做, ConfigUndo 撤回).
	NoticeConfig = "config_change"
	// NoticeDelegate: 交给它定的事; Reason is the title, Number the
	// decision made (Count DelegateUse + 10×options + 100×chosen, the one
	// question's) or the proposal (Count DelegateProposal).
	NoticeDelegate = "delegate"
	// NoticeMember: 分工提议; Reason is the title, Number the proposal.
	// Its buttons are 换成 <tool> (Count 1 Kiro, 2 Codex, 3 Claude Code)
	// and 不换.
	NoticeMember = "member_proposal"
	// NoticeEvoPlan: a week's improvement plan (进化); Number the plan,
	// Count 1 when items wait (都交给研发 · 回电脑挑).
	NoticeEvoPlan = "evo_plan"
	// NoticeEvoUpgrade: a handed improvement is done, the next generation
	// can be had (升级 · 先不升); Number the item.
	NoticeEvoUpgrade = "evo_upgrade"
	// NoticeEvoEvent: an upgrade or going back ended; Count 1 done, 2
	// failed, 3 gone back by itself.
	NoticeEvoEvent = "evo_event"
	// NoticeEvoPilot: 先给一个团队试用一天; Number the trial, Count 1
	// started (停止试用), 2 the day is over (全部换, 再试一天), 3 stopped
	// (交给研发修, 知道了).
	NoticeEvoPilot = "evo_pilot"
	// NoticeMorning: the progress held overnight, in one (早报).
	NoticeMorning = "morning"
	// NoticeQuota: the month's Kiro credits left fell to 20% or 5%.
	NoticeQuota = "quota"
	// NoticeTeamResult: an acceptance's report was accepted; Reason is the
	// title (project and task), Number the collaboration task, Count the
	// TeamGaps (checks are missing: 安排补验 is offered), TeamCaution and
	// TeamProblem bits (the card is orange or red, not green: the report is
	// not a clean pass). Text is the notice for a chat without buttons,
	// ButtonText the card's body with its buttons. NoticeTeamReply is the
	// answer to one of its buttons; NoticeTeamSupplement the answer to
	// 安排补验, with 查看样例与验证步骤 and 稍后处理.
	NoticeTeamResult = "team_result"
	// NoticeTeamDesign: a need's design version waits for the owner
	// (P2.3.2); Reason is the title, Number the collaboration task, Count
	// the version times TeamDesignStep plus the TeamManual (approving
	// only makes an IDE instruction) and TeamQuestion (questions first,
	// answered on the computer: no buttons) bits.
	NoticeTeamDesign = "team_design"
	// NoticeTeamProduct: a need's product version waits for the owner's
	// experience (P2.3.3); Count the version times TeamDesignStep plus
	// TeamManual (passing only makes an IDE instruction), TeamNoPass
	// (not done or past the design: no 通过体验) and TeamSolo (一个人干:
	// passing is agreeing to merge it, there is no tester).
	NoticeTeamProduct = "team_product"
	// NoticeTeamResend: one file of a product version did not arrive on
	// the phone (P2.3.3 04D); Count the version times TeamDesignStep plus
	// the file's place (from 1, below TeamDesignStep).
	NoticeTeamResend = "team_resend"
	// NoticeTeamAssess: a need's test loop waits for the owner (P2.3.4):
	// 问题已修复, 需要你决定, 建议暂缓 · 需要补验, 暂缓上线 or 建议上线. Count is
	// the check step times TeamAssessStep plus the variant (team.Assess*)
	// and, for 需要你决定, the number of option buttons times 8.
	NoticeTeamAssess = "team_assess"
	// NoticeTeamRelease: a release's card (P3): Number is the task, Count
	// the release << 32 | the first 7 hex digits of its plan digest << 4 |
	// 8 when it cannot run (blocked) | the variant (team.Rel*). Its buttons
	// name the release and the digest.
	NoticeTeamRelease = "team_release"
	NoticeTeamReply   = "team_reply"
	// NoticeTeamChange: a change to a need waits for the owner (需求变了，
	// 计划要重排); Number is the task. 按新计划做 · 先不加 · 做完这个再加.
	NoticeTeamChange = "team_change"
	// NoticeTeamMember: a member's session card (手机 ⑲～㉑); Number is the
	// member. A reply quoting it says something to the member.
	NoticeTeamMember = "team_member"
	// NoticeTeamMembers: the members to choose from (㉒); Choices are
	// "id:name", a button each.
	NoticeTeamMembers = "team_members"
	// NoticeTeamButler: the team's butler (v26 16a-phone). Count
	// ButlerRec: a recommendation (Number the rec; 就这么办 · 回电脑配, a
	// reply 「按新功能做」 changes the flow), ButlerAsk: it asks (Number the
	// note, Choices its options), ButlerSaid: an answer, no buttons.
	NoticeTeamButler     = "team_butler"
	NoticeTeamSupplement = "team_supplement"
)

// The kinds of a NoticeTeamButler (its Count).
const (
	ButlerRec  = 1
	ButlerAsk  = 2
	ButlerSaid = 3
)

// The bits of Reply.Count of a NoticeTeamResult.
const (
	TeamGaps    = 1
	TeamCaution = 2
	TeamProblem = 4
	// A NoticeTeamDesign's Count.
	TeamManual     = 1
	TeamQuestion   = 2
	TeamNoPass     = 4
	TeamSolo       = 2 // a NoticeTeamProduct of 一个人干 (TeamQuestion's bit: design cards only)
	TeamPlan       = 8 // a NoticeTeamDesign of a plan (方案这一关)
	TeamRead       = 8 // a NoticeTeamProduct of a read-only answer (TeamPlan's bit: design cards only); with TeamSolo it is a research report (收下)
	TeamDesignStep = 16
	// A NoticeTeamAssess's Count.
	TeamAssessStep = 64
	// A NoticeTeamCheck's Count: a key result is over the line (交给研发,
	// 先不管), it advises something (a weekly summary: 交给研发排, 知道了),
	// it was decided already (no buttons).
	TeamCheckOver    = 1
	TeamCheckAdvice  = 2
	TeamCheckDecided = 4
)

// Reply is a text reply in the chat.
type Reply struct {
	Chat            Chat
	ReplyTo         string // the owner's message it answers
	Kind            ReplyKind
	Number          int64
	Word            string
	Reason          string
	CancelledQueued int
	Count           int     // StopAll: the tasks stopped
	Running         []int64 // numbers of the chat's tasks still running or queued
	Changed         bool
	Workspace       *task.WorkspaceInfo
	Workspaces      []task.WorkspaceInfo
	Current         int64 // the chat's current workspace ID
	Executor        task.Executor
	Status          *task.Status
	Decision        task.Decision
	Source          task.Source
	Text            string
	Files           []attachments.Refusal
	Sessions        *SessionList
	// Choices are a notice's model buttons (NoticeProxyDown); Word of a
	// ReplyProxyModel or the notice's Reason is the model chosen now.
	Choices []string
	// ButtonText is the body of a NoticeTeamResult's card drawn with its
	// buttons; Text is the notice everywhere else (a text reply, a card
	// without buttons). "": Text is the card's body too.
	ButtonText string
}

// SessionList is the answer to /list (R9.1). Text is the whole list as a
// text reply; Items are its entries, for a card with a button per entry
// (Lark, task 28). Items is empty when Text says why there is no list.
type SessionList struct {
	Executor string // the display name: Kiro, Codex
	Items    []SessionItem
	Text     string
}

// SessionItem is one entry of /list.
type SessionItem struct {
	N         int    // the number /use takes
	ID        string // the session (Kiro) or thread (Codex)
	Title     string
	Workspace string // the workspace's name
	When      string // the update time as shown
	Current   bool   // the chat's current task runs in it (当前)
	IDEOpen   bool   // open in a Kiro IDE window (IDE 开着)
	From      string // started from this chat app (Lark, 钉钉); "" in the IDE
}

// Marks are it's marks as /list shows them: 当前, IDE 开着, Lark.
func (it SessionItem) Marks() []string {
	var m []string
	if it.Current {
		m = append(m, "当前")
	}
	if it.IDEOpen {
		m = append(m, "IDE 开着")
	}
	if it.From != "" {
		m = append(m, it.From)
	}
	return m
}

// SessionPick is the session /use takes: number N of the chat's last
// /list, or (a /list card's button) the session ID, which must be in that
// list.
type SessionPick struct {
	N  int
	ID string
}

// IDENotice is an IDE completion push (R9.3), a new message in the
// notification chat: 「IDE 里的「<Title>」做完了：<Conclusion>」. The renderer
// pages and screens Conclusion like a full reply and records the platform
// ID of the message on CardID (a card of kind ide_notice that carries the
// session), so a long-press reply on it reaches Sessions.FromNotice.
type IDENotice struct {
	Chat      Chat
	CardID    int64
	SessionID string // the IDE session, for diagnostics only
	// Group: the push goes to a group chat (IDE 做完推到群), where the
	// card has no 在这个会话里继续 (only the owner's private chat takes it).
	Group      bool
	Workspace  string // the workspace's name
	Title      string
	Conclusion string // the session's last assistant reply
	Model      string // the session's model; "" when unknown
	// The footer's facts (kiro-bridge's IDE push): this Mac's name, the
	// session's context usage (ContextKnown false: unknown), the Kiro
	// account's credits text and when the turn ended.
	Host         string
	ContextPct   float64
	ContextKnown bool
	Quota        string
	At           time.Time
}

func (TaskCard) intent()     {}
func (ApprovalCard) intent() {}
func (Reply) intent()        {}
func (IDENotice) intent()    {}

// Buttons of a NoticeConfig card (its Count).
const (
	ConfigWaiting = 1 // 批准合进 main · 不要
	ConfigFailed  = 2 // 按最新 main 重做
	ConfigUndo    = 3 // 撤回
)

// Kinds of a NoticeDelegate card (Count % 10).
const (
	DelegateUse      = 1 // 改选 B … · 收回
	DelegateProposal = 2 // 交给它定 · 还是问我
	DelegateMulti    = 3 // several questions: 收回 only (改选 on the computer)
)
