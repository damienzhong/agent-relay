// Package codexapp runs OpenAI Codex through `codex app-server` (design
// 「Codex 执行器」). Every run of a task starts one app-server process in the
// task's copy, with --config overrides that select AgentRelay's permission
// profile and turn off hooks, plugins, apps, browser and computer use,
// image generation, memories, the login shell, web search and every MCP
// server of the owner's configuration. Before the turn starts, config/read
// and the thread's sandbox are compared with the overrides, account/read
// must show a login, and a project-level .codex/ that Codex loads must
// match the task's baseline. Each approval request becomes a policy.Action
// for Callbacks.Judge; requests wait in arrival order while one is with
// the owner.
//
// Protocol names and fields come from `codex app-server generate-ts` of
// codex-cli 0.174.0, behaviour from verification/task-1-v3.md,
// task-1-v4.md and task-8-v4.md.
package codexapp

import (
	"context"
	"path/filepath"
	"sort"
	"sync"

	"agentrelay/internal/executor"
)

// ID is the executor ID.
const ID executor.ID = "codex"

// Result.ErrorCode values. The ones with NeedsOwner set pause the line.
const (
	CodeCodexMissing    = "codex_missing"      // NeedsOwner DependencyMissing: the CLI cannot be resolved or run
	CodeVersion         = "version_unverified" // NeedsOwner VersionUnverified
	CodeStart           = "app_server_start"   // NeedsOwner ConfigCheckFailed: app-server did not come up
	CodeConfig          = "config_mismatch"    // NeedsOwner ConfigCheckFailed: config/read differs from the overrides
	CodeSandbox         = "sandbox_mismatch"   // NeedsOwner ConfigCheckFailed: the thread's sandbox differs from the profile
	CodeNotLoggedIn     = "not_logged_in"      // NeedsOwner LoginExpired: account/read has no account
	CodeUnauthorized    = "unauthorized"       // NeedsOwner LoginExpired: the turn failed with HTTP 401
	CodeCodexDir        = "codex_dir_changed"  // the copy's .codex/ differs from the task's baseline and Codex loads it
	CodeResume          = "resume_failed"      // thread/resume failed; the session cannot be continued
	CodeProtocol        = "protocol_error"     // app-server broke the protocol or answered with an error
	CodeExited          = "app_server_exited"  // app-server ended before the turn completed
	CodeUsageLimit      = "usage_limit"        // the turn failed with usageLimitExceeded
	CodeTurnFailed      = "turn_failed"        // the turn failed for another reason
	CodeTurnInterrupted = "turn_interrupted"   // Codex interrupted the turn without a stop from AgentRelay
)

// Executor runs codex app-server. One value serves every task; it is safe
// for concurrent runs.
type Executor struct {
	// Bin is the codex CLI as configured; every run resolves symbolic
	// links, reads the version of the real binary and starts that.
	Bin string
	// CodexHome is the shared ~/.codex (CODEX_HOME). Empty means
	// <Env.Home>/.codex.
	CodexHome string
	// GitDir returns the .git directory of a git task's repository, taken
	// from the database and never through the worktree's .git file. The
	// profile opens refs/heads/ar/<n>/, logs/refs/heads/ar/<n>/ and
	// worktrees/<n>/ in it. Required for git tasks.
	GitDir func(req executor.Request) (string, error)
	// CheckCodexDir compares the copy's .codex/ with the task's baseline
	// (git: the version in base_commit; plain: the one in base/) and
	// returns an error when the AI created or changed it. It is called only
	// when Codex loads the project configuration (config/read shows a
	// project layer without disabledReason, or none). Without it such a
	// run does not start.
	CheckCodexDir func(ctx context.Context, req executor.Request) error
	// Unjudged is called for an action item that completed without an
	// approval request, for the audit record action_judged with decision
	// source executor_auto. It runs on the protocol reader and must not
	// block.
	Unjudged func(req executor.Request, a executor.ActionRequest)
	// Effort, when set, is passed to turn/start. The product leaves it
	// empty so the owner's configured model and effort apply; the real-run
	// verification sets "low".
	Effort string
	// Logf receives diagnostics: error codes, mismatching key names and
	// app-server's last stderr lines. Never prompts or command lines.
	Logf func(format string, args ...any)

	mu  sync.Mutex
	mcp []string // MCP server names seen in config/read, turned off on start

	tap *tap // tests: records every protocol line
}

var _ executor.Executor = (*Executor)(nil)

// ID implements executor.Executor.
func (e *Executor) ID() executor.ID { return ID }

func (e *Executor) logf(format string, args ...any) {
	if e.Logf != nil {
		e.Logf(format, args...)
	}
}

func (e *Executor) codexHome(req executor.Request) string {
	if e.CodexHome != "" {
		return e.CodexHome
	}
	return filepath.Join(req.Env.Home, ".codex")
}

func (e *Executor) knownMCP() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.mcp...)
}

func (e *Executor) setMCP(names []string) {
	names = append([]string(nil), names...)
	sort.Strings(names)
	e.mu.Lock()
	e.mcp = names
	e.mu.Unlock()
}
