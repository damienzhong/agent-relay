// Package executor defines the execution side of AgentRelay: an official
// coding assistant CLI runs one round of a task in the task's git worktree.
// Executors never handle IM events or cards. Every action an executor is
// about to take is graded by Policy and, when it must be asked first,
// decided through Approval: Codex reports actions in process through
// Callbacks.Judge, Kiro through `agentrelay guard` over the local socket.
package executor

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"agentrelay/internal/policy"
)

// ID identifies an executor, for example "kiro" or "codex".
type ID string

// Request is one run of a task.
type Request struct {
	Task     int64  // task number (#n); names the Kiro agent, AGENTRELAY_TASK
	Run      int64  // run ID; AGENTRELAY_RUN
	Worktree string // the task's git worktree; the process runs here
	// SessionID is the executor session to resume (Kiro --resume-id, Codex
	// thread/resume). Empty starts a new session.
	SessionID string
	// Prompt goes to stdin or the executor protocol, never into argv.
	Prompt string
	// Env is the base environment (PATH, HOME, USER, TMPDIR, LANG,
	// GIT_CONFIG_GLOBAL). The executor adds its own variables.
	Env []string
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

// ActionRequest is an action the executor asks to take.
type ActionRequest struct {
	Action policy.Action
	// Fingerprint is the SHA-256 of the tool name, the normalized tool input
	// and the cwd. It identifies the action in the approval record.
	Fingerprint string
	// RequestID and ItemID reference the executor's pending request, for
	// example the Codex JSON-RPC id and itemId.
	RequestID string
	ItemID    string
}

// Callbacks connect a run to the scheduler. Any of them may be nil.
type Callbacks struct {
	// Started is called once the executor process exists and before any
	// work is handed to it. pid and startedAt identify the process across
	// a restart. A non-nil error (for example a lost claim) aborts the
	// run: Run stops the process and returns that error.
	Started func(pid int, startedAt time.Time) error
	// Step reports progress.
	Step func(Step)
	// Judge grades an action and returns the final verdict. For "ask
	// first" it blocks until the owner decides, the approval expires
	// (Decline) or the task is stopped (Cancel). It may be called
	// concurrently, for example by Codex sub-agents.
	Judge func(ctx context.Context, req ActionRequest) Verdict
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

// OnJudge calls Judge if set. Without a judge every action is declined.
func (c Callbacks) OnJudge(ctx context.Context, req ActionRequest) Verdict {
	if c.Judge == nil {
		return Decline
	}
	return c.Judge(ctx, req)
}

// Outcome is the terminal state of a run.
type Outcome string

const (
	Succeeded Outcome = "succeeded"
	Failed    Outcome = "failed"
	Cancelled Outcome = "cancelled" // ctx was cancelled: stop, time limit or shutdown
	// Interrupted means the process could not be confirmed gone. The run
	// must not be re-run.
	Interrupted Outcome = "interrupted"
	// PausedForApproval means the run ended because an action is waiting
	// for the owner (Kiro: the guard hook stopped the turn). The round
	// continues in a new run once the approval is decided.
	PausedForApproval Outcome = "paused_for_approval"
)

// TestResult is the last command of the run recognized as a test command.
type TestResult struct {
	Command  string // redacted "program subcommand", for example "go test"
	ExitCode int
	// Passed and Failed are test case counts, both -1 when the output
	// could not be parsed.
	Passed, Failed int
}

// Result is reported only after the executor process and all of its
// descendants are gone.
type Result struct {
	Outcome Outcome
	// Conclusion is the final assistant text. The caller redacts and
	// truncates it before it reaches a card.
	Conclusion string
	// SessionID is the session to resume in the next run, set whenever the
	// executor reported one.
	SessionID string
	Test      *TestResult // nil when no test command ran
	ErrorCode string      // redacted error code, may be empty
	// NeedsOwner means the owner has to fix something on the Mac first:
	// login lost, CLI version not verified, config or sandbox check failed.
	NeedsOwner bool
}

// Executor is implemented by every coding assistant CLI adapter.
type Executor interface {
	ID() ID
	// Run runs one executor process for req in req.Worktree. It returns
	// only after the process, its process group and every recorded
	// descendant are gone (see internal/proc); when that cannot be
	// confirmed the outcome is Interrupted. Cancelling ctx cancels through
	// the executor protocol first, then stops the process; the outcome is
	// Cancelled. Pre-start checks the owner must fix are reported as a
	// Result with NeedsOwner. A non-nil error means no work was done.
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
