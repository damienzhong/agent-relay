// Package executor defines the execution side of AgentRelay: an official
// coding assistant CLI runs one run of a task directly in the task's
// workspace. Executors
// never handle IM events or cards. Every action an executor is about to
// take is graded by Policy and, when it must be asked first, decided
// through Approval; the answer reaches the executor as a Judgement from
// Callbacks.Judge. Codex calls Judge in process for each approval request,
// Kiro's `agentrelay guard` hook reaches it through guard.sock.
package executor

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"agentrelay/internal/policy"
)

// Answer is what a tool-less turn (Ask of kiro, codexapp and claude) got
// back. Codex and Claude Code report tokens, Kiro reports credits.
type Answer struct {
	Text      string
	TokensIn  int64
	TokensOut int64
	Credits   float64
}

// ID identifies an executor, for example "kiro" or "codex".
type ID string

// FileReturnInstructions tells the model how to send the owner an image or
// a file (design「附件」): both executors put it in what the model reads
// before every turn, Kiro in the agent configuration's prompt and Codex in
// the thread's developerInstructions. internal/attachments takes those
// lines out of the final reply, checks the paths and sends the files.
// It also asks for the conclusion first and the details under a 「## 证据」
// heading at the end (EvidenceHeading), which the console's 对话 folds
// until the owner opens 证据 (v7, 需求第 59 条). When the owner is to pick
// one of a few ways, the model ends the conclusion with an OptionsMarker
// line: 对话 shows its options as buttons that send the pick, the phone
// card as words to reply with (v8, 需求第 96 条).
const FileReturnInstructions = "要发回图片或文件时，在回复里单独一行写【图片】/绝对路径 或【文件】/绝对路径，只能是工作区或收件目录里的文件。" +
	"回复先用几句话写结论；复现步骤、关键代码、命令和测试输出这类细节，放在最后单独一节，标题写「## 证据」。" +
	"要我在几个做法里选一个时，在结论最后单独一行写【选项】做法一｜做法二，最多 4 个，每个不超过 12 个字"

// OptionsMarker starts the line of a reply that lists the owner's options,
// split by 「｜」.
const OptionsMarker = "【选项】"

// EvidenceHeading starts the part of a reply the console folds under 证据.
const EvidenceHeading = "## 证据"

// WorkspaceKind is the kind of the task's workspace (workspace.kind).
type WorkspaceKind string

const (
	// WorkspaceGit: a git repository; the AI works on the branch that is
	// checked out.
	WorkspaceGit WorkspaceKind = "git"
	// WorkspacePlain: any other folder.
	WorkspacePlain WorkspaceKind = "plain"
)

// Request is one run of a task.
type Request struct {
	Task int64 // task number (#n); names the Kiro agent, AGENTRELAY_TASK
	Run  int64 // run ID; AGENTRELAY_RUN
	// Workspace is the real path of the task's own workspace and the
	// executor process's working directory: the AI changes it directly
	// (design「工作区」).
	Workspace string
	Kind      WorkspaceKind
	// MoreFolders are the real paths of the workspace's other folders (a
	// Kiro workspace with several folders): the AI changes them like
	// Workspace, by absolute path. Codex workspaces have none.
	MoreFolders []string
	// MoreWritable are the real paths of folders outside Workspace the run
	// may write (an AI team step's own folder in the handoff folder, where
	// the report and the design screens go). Codex only: its sandbox lists
	// them as writable; Kiro and Claude Code get theirs from the policy.
	MoreWritable []string
	// Inbox is the task's inbox directory inbox/<n>/. The AI may read it
	// but never write it.
	Inbox string
	// SessionID is the executor session to resume (Kiro --resume-id, Codex
	// thread/resume). Empty starts a new session.
	SessionID string
	// Prompt goes to stdin or the executor protocol, never into argv.
	Prompt string
	// Images are the owner's images of the round, saved in Inbox
	// (absolute paths; Prompt names them too). Codex gets them as
	// localImage input of turn/start, since its view_image tool is off;
	// Kiro reads them from the paths in Prompt.
	Images []string
	// Env is the base environment. The executor process gets KiroEnv or
	// CodexEnv as its whole environment.
	Env Env
	// Model and Effort are the --model and --effort of Kiro and Claude Code
	// and the model and effort of Codex's turn/start; empty leaves them out.
	Model  string
	Effort string
	// OwnModel (AI team members, with Codex and Claude Code): Model and
	// Effort are all there is to say, so an empty one means the CLI's
	// default even in a resumed session. Without it a resumed session keeps
	// the model its last turn ran with.
	OwnModel bool
	// TrustedConfig maps the absolute path of each Kiro hook or MCP
	// configuration file the owner let run (setup page) to the SHA-256 of
	// the content the owner saw. The Kiro executor starts only when every
	// such file in Workspace is in it with its current content
	// (internal/kiroconfig). Codex ignores it.
	TrustedConfig map[string]string
	// FullAccess is the owner's 「完全权限」, for every executor: it runs
	// like on the owner's own terminal. kiro-cli runs without its sandbox
	// and without AgentRelay's path rules; Codex's thread gets sandbox
	// danger-full-access; Claude Code runs with its sandbox off and
	// without --restricted. Actions are still reported (guard hook,
	// approval requests, can_use_tool) and audited, and the scheduler
	// accepts them.
	FullAccess bool
	// Loose is 「和 IDE 一样」 (Kiro only), the owner's default: kiro-cli
	// runs without its sandbox and AgentRelay's path rules, like the
	// owner's IDE, and the folder's hooks and MCP servers run as they do
	// there; the guard hook still asks about the owner's list (policy
	// Env.Loose). Off is 严格模式: the sandbox, the path rules, and the
	// folder's hook and MCP files only once the owner let them.
	Loose bool
	// Project is the project the run is for when it is not Workspace (a team
	// member whose session was opened on a folder that contains it).
	Project string
	// Skills is what 「技能」 gives the run; nil leaves the CLI as it is.
	Skills *SkillSet
	// ModelCheck (Kiro, AI team dispatches): before the session is touched,
	// the account's model list is read with the run's environment (its
	// proxy too) and the run does not start when Model, or a default model,
	// is not in it. A session continued without it would get an empty
	// failed turn and the status failed.
	ModelCheck bool
}

// Step is a redacted progress step, for example "在跑 go test".
type Step struct {
	Text string
}

// Verdict is the reply to an action the executor asked about.
type Verdict string

const (
	Accept  Verdict = "accept"
	Decline Verdict = "decline"
	Cancel  Verdict = "cancel" // the task is being stopped
)

// Judgement is the answer to an ActionRequest.
type Judgement struct {
	Verdict Verdict
	// Message is what the model is told, empty when there is nothing to
	// say. Kiro: the guard hook writes it to stderr when it blocks the
	// tool (Decline, Cancel), for example "这一步不能做：…". Codex: with
	// Decline, a non-empty Message goes into the current turn with
	// turn/steer before the decline is sent, for example the result of a
	// push AgentRelay made on the AI's behalf; when turn/steer fails it is
	// returned in Result.Undelivered.
	Message string
	// Paused, only with Decline, means the action now waits for the owner
	// and the round goes on in a new run once it is decided (Kiro): the
	// hook blocks the tool, the model ends the turn and Run reports
	// PausedForApproval. Codex never gets it: its Judge blocks until the
	// owner decides.
	Paused bool
}

// ActionRequest is an action the executor asks to take.
type ActionRequest struct {
	Action policy.Action
	// Fingerprint is the SHA-256 of the tool name, the normalized tool input
	// and the cwd. It only matches audit records and log lines to the
	// action; it does not grant anything (the round grant does).
	Fingerprint string
	// RequestID and ItemID reference the executor's pending request, for
	// example the Codex JSON-RPC id and itemId.
	RequestID string
	ItemID    string
	// Changes are the files the action changes as the executor reports
	// them: Codex fileChange items, Kiro fs_write and str_replace. Once the
	// action is allowed they go on the round's file list (design「工作区」
	// 文件清单); commands report none.
	Changes []FileChange
}

// File change kinds of FileChange.Change.
const (
	ChangeAdded    = "added"
	ChangeModified = "modified"
	ChangeDeleted  = "deleted"
)

// FileChange is one file an action changes.
type FileChange struct {
	Path   string // absolute, or relative to the action's Cwd
	Change string // ChangeAdded, ChangeModified or ChangeDeleted
}

// Callbacks connect a run to the scheduler. Any of them may be nil.
type Callbacks struct {
	// Started is called once the executor process exists and before any
	// work is handed to it. pid and startedAt identify the process across
	// a restart. A non-nil error (for example a lost claim) aborts the
	// run: Run stops the process and returns that error.
	Started func(pid int, startedAt time.Time) error
	// Step reports a progress step.
	Step func(Step)
	// Output is called for every line the executor prints (Kiro
	// stream-json) and every notification it sends (Codex app-server).
	// The scheduler takes it as the round's last output time. It may be
	// called often and from several goroutines, so it must be cheap.
	Output func()
	// Judge grades an action and returns the final verdict. It may be
	// called concurrently, for example for Codex sub-agents.
	//
	// Codex calls it for every approval request. For "ask first" it
	// blocks until the owner agrees (Accept), disagrees or the approval
	// expires (Decline) or the task is stopped (Cancel). While another
	// approval of the round is pending the scheduler holds the call and
	// judges it again once that one is decided (the waiting queue in
	// design). The scheduler stops the round's clocks while a call is
	// held.
	//
	// For Kiro the guard.sock service calls it for each hook request of
	// the run. "Ask first" returns at once: Decline, Paused and the message
	// that asks the model to end the turn.
	Judge func(ctx context.Context, req ActionRequest) Judgement
	// Session is called as soon as the executor knows the session the run
	// works in (Codex: thread/start or thread/resume answered; Kiro: the
	// first stream-json event naming it), so that a restart can resume it
	// although the process never finished (design「重启恢复」: 用原会话续接),
	// and a Codex thread is never left without AgentRelay knowing it.
	Session func(id string)
}

// OnSession calls Session if set and id is not empty.
func (c Callbacks) OnSession(id string) {
	if c.Session != nil && id != "" {
		c.Session(id)
	}
}

// OnStarted calls Started if set.
func (c Callbacks) OnStarted(pid int, startedAt time.Time) error {
	if c.Started == nil {
		return nil
	}
	return c.Started(pid, startedAt)
}

// OnStep calls Step if set.
func (c Callbacks) OnStep(s Step) {
	if c.Step != nil {
		c.Step(s)
	}
}

// OnOutput calls Output if set.
func (c Callbacks) OnOutput() {
	if c.Output != nil {
		c.Output()
	}
}

// OnJudge calls Judge if set. Without a judge every action is declined, and
// so is one judged with a verdict other than Accept, Decline or Cancel.
func (c Callbacks) OnJudge(ctx context.Context, req ActionRequest) Judgement {
	if c.Judge == nil {
		return Judgement{Verdict: Decline}
	}
	j := c.Judge(ctx, req)
	switch j.Verdict {
	case Accept, Decline, Cancel:
	default:
		j.Verdict = Decline
	}
	if j.Verdict != Decline {
		j.Paused = false
	}
	return j
}

// Outcome is how a run ended. The values are the run states in design
// 「任务、确认和卡片」, so the scheduler stores them as they are.
type Outcome string

const (
	// Succeeded: the turn completed. The round is done.
	Succeeded Outcome = "succeeded"
	Failed    Outcome = "failed"
	// Cancelled: ctx was cancelled for a stop, a time limit or shutdown.
	// The time limits belong to the scheduler, which stores timed_out for
	// the runs it cancelled for them.
	Cancelled Outcome = "cancelled"
	// Interrupted means the process could not be confirmed gone. The run
	// must not be re-run.
	Interrupted Outcome = "interrupted"
	// PausedForApproval: the run ended because an action waits for the
	// owner (Kiro, after a Paused judgement). The round goes on in a new
	// run once the approval is decided.
	PausedForApproval Outcome = "paused_for_approval"
)

// OwnerReason says why the owner has to come back to the Mac. The values
// are the line pause reasons of setup_profile.
type OwnerReason string

const (
	// LoginExpired: kiro-cli whoami fails or runError has stage "auth";
	// Codex account/read has no account or a turn fails with HTTP 401.
	LoginExpired OwnerReason = "login_expired"
	// VersionUnverified: the CLI version is not in the verified list.
	VersionUnverified OwnerReason = "version_unverified"
	// GuardSelfcheckFailed: the Kiro hook self-check did not pass.
	GuardSelfcheckFailed OwnerReason = "guard_selfcheck_failed"
	// ConfigCheckFailed: the agent or sandbox configuration differs from
	// what AgentRelay wrote, the sandbox is not active, or Codex
	// config/read or the thread/start sandbox does not match.
	ConfigCheckFailed OwnerReason = "config_check_failed"
	// DependencyMissing: the CLI is gone or not executable.
	DependencyMissing OwnerReason = "dependency_missing"
)

// ExitUnknown is TestResult.ExitCode when the exit code of the command
// line is not the test command's.
const ExitUnknown = -1

// TestResult is the last test command of a run, see RecognizeTest.
type TestResult struct {
	Command  string // "program subcommand" from a fixed list, for example "go test"
	ExitCode int    // the test command's exit code, or ExitUnknown
}

// Result is reported only after the executor process and all of its
// descendants are gone.
type Result struct {
	Outcome Outcome
	// SessionID is the session to resume in the next run, set whenever the
	// executor reported one.
	SessionID string
	// Reply is the full final reply (Kiro runFinished.finalText, the last
	// Codex agentMessage). The caller pages and screens it before it
	// leaves the Mac.
	Reply string
	Test  *TestResult // nil when no test command ran
	// ErrorCode is a stable, redacted code for what went wrong, empty when
	// nothing did. Codes are defined next to the executor that reports
	// them.
	ErrorCode string
	// ErrorDetail is what the tool itself said went wrong when no code
	// names it (Kiro's kiro_error: the runError's type and message,
	// screened for credentials and cut short); "" otherwise.
	ErrorDetail string
	// NeedsOwner is set, with Outcome Failed, when the owner has to fix
	// something on the Mac first.
	NeedsOwner OwnerReason
	// Credits are what this run cost (Kiro meteringUsage with unit
	// credit); 0 for Codex.
	Credits float64
	// ContextPct is the session's context usage (0–100) at the end, Kiro's
	// contextUsagePercentage; ContextKnown is false when none was reported.
	ContextPct   float64
	ContextKnown bool
	// InputTokens and OutputTokens are the run's tokens (custom models,
	// whose budgets and cards count tokens); 0 for the CLIs.
	InputTokens  int64
	OutputTokens int64
	// Undelivered are Judgement messages the model never got (Codex:
	// turn/steer failed). The scheduler adds them to the task's next
	// prompt.
	Undelivered []string
	// TookFromIDE (Kiro): the run took the session from the Kiro IDE (it
	// removed the IDE's lease). GaveBack: the run ended before kiro-cli
	// started and the lease went back to the IDE; otherwise the IDE loads
	// the session again on its next message.
	TookFromIDE bool
	GaveBack    bool
}

// Executor is implemented by every coding assistant CLI adapter.
type Executor interface {
	ID() ID
	// Run runs one executor process in req.Workspace, with
	// req.KiroEnv or req.CodexEnv as its whole environment. It returns
	// only after the process, its process group and every recorded
	// descendant are gone (see internal/proc); when that cannot be
	// confirmed the outcome is Interrupted. Cancelling ctx cancels through
	// the executor protocol first (Codex turn/interrupt), then closes
	// stdin and stops the process group; the outcome is Cancelled. Checks
	// before the start that fail are reported as a Result: with NeedsOwner
	// when the owner must fix something, otherwise Failed with an
	// ErrorCode. A non-nil error means no work was done.
	Run(ctx context.Context, req Request, cb Callbacks) (Result, error)
}

// Registry holds the executors registered at startup.
type Registry struct {
	mu        sync.RWMutex
	executors map[ID]Executor
}

func NewRegistry() *Registry {
	return &Registry{executors: map[ID]Executor{}}
}

func (r *Registry) Register(e Executor) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.executors[e.ID()]; ok {
		return fmt.Errorf("executor: %q already registered", e.ID())
	}
	r.executors[e.ID()] = e
	return nil
}

func (r *Registry) Get(id ID) (Executor, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.executors[id]
	return e, ok
}

func (r *Registry) IDs() []ID {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]ID, 0, len(r.executors))
	for id := range r.executors {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
