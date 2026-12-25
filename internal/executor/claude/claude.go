// Package claude runs Claude Code (`claude -p`) as an executor
// (.kiro/specs/claude-code-executor/verification/probe-claude-code.md).
// Every run starts one process in the task's workspace with stream-json on
// stdin and stdout, the official SDK's permission protocol
// (--permission-prompt-tool stdio), --restricted (no user, project or local
// settings files; the file tools stay in the working directories), only the
// tools Bash, Read, Edit and Write, no MCP servers, and settings that make
// every call of those tools ask and run Bash in Claude Code's sandbox. Each
// can_use_tool request becomes a policy.Action for Callbacks.Judge, one at
// a time in arrival order; the run waits for the owner like Codex does.
// Under 完全权限 (Request.FullAccess) the sandbox is off and --restricted
// is left out; every call still asks, and the scheduler accepts it.
//
// The permission protocol is not in `claude --help`: only the versions in
// the accepted range run (Accepts), and each run checks the session's
// init message (tools, sandbox, permission mode) before the prompt goes in.
package claude

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agentrelay/internal/executor"
)

// ID is the executor ID.
const ID executor.ID = "claude"

// Result.ErrorCode values. The ones with NeedsOwner set pause the line.
const (
	CodeMissing      = "claude_missing"     // NeedsOwner DependencyMissing: the CLI cannot be resolved or run
	CodeVersion      = "version_unverified" // NeedsOwner VersionUnverified
	CodeNotLoggedIn  = "not_logged_in"      // NeedsOwner LoginExpired: claude auth status says logged out
	CodeUnauthorized = "unauthorized"       // NeedsOwner LoginExpired: the turn failed for the login
	CodeConfig       = "config_mismatch"    // NeedsOwner ConfigCheckFailed: init shows other tools, no sandbox or another mode
	CodeStart        = "claude_start"       // NeedsOwner ConfigCheckFailed: the process ended before init
	CodeResume       = "resume_failed"      // --resume failed; the session cannot be continued
	CodeProtocol     = "protocol_error"     // a line that is not the protocol
	CodeExited       = "claude_exited"      // the process ended before the result
	CodeUsageLimit   = "usage_limit"        // the plan's usage limit was reached
	CodeTurnFailed   = "turn_failed"        // the result is an error for another reason
	// CodeNetwork: the API refused the network the request came from
	// (HTTP 403, unsupported region), or could not be reached: no proxy.
	CodeNetwork = "network_blocked"
	CodeModel   = "invalid_model" // the account does not have Request.Model (HTTP 404)
)

// Tools are the built-in tools a run gets; init must list exactly these.
var Tools = []string{"Bash", "Edit", "Read", "Write"}

// SkillTool is the tool a run with skills has besides Tools. It loads one
// skill's text into the conversation; what the skill has the AI do goes
// through the other tools and is judged as ever.
const SkillTool = "Skill"

// AgentTool sends a part of the work to a subagent: a run with skills has
// it, because skills tell the AI to use it and turning one on allows that.
// A subagent has no other tools than the run, and every one of its calls
// asks and is judged like the run's own (real runs of 2.1.354 and 2.1.358,
// 2026-12-25). initAgentTool is its name in the init message.
const (
	AgentTool     = "Agent"
	initAgentTool = "Task"
)

// pluginName is the plugin the run's skills come in: the AI sees them as
// agentrelay:<name>.
const pluginName = "agentrelay"

// MinVersion is the first version whose protocol passed the probes and the
// real runs. Claude Code updates itself, so every newer version is accepted
// (Accepts): each run checks the tools, sandbox and permission mode the
// session really has, and stops when an action was done without asking.
const MinVersion = "2.1.346"

// Accepts reports whether AgentRelay runs Claude Code version v.
func Accepts(v string) bool { return executor.AtLeast(v, MinVersion) }

const versionTimeout = 30 * time.Second

// versionsDir is where the native installer keeps its versions, relative
// to the home directory; ~/.local/bin/claude links to the current one.
const versionsDir = ".local/share/claude/versions"

// Current returns the path to use for a saved CLI path. Claude Code updates
// itself and deletes old versions, so a saved versions/<version> may be
// gone: then it is the installer's link of the same home directory, which
// points at the current version; for Homebrew's version folders it is
// Homebrew's link. Any other path is returned as it is, and so is a missing
// one when the link leads nowhere.
func Current(bin string) string {
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		return bin
	}
	if home, ok := strings.CutSuffix(filepath.Dir(bin), "/"+versionsDir); ok {
		link := filepath.Join(home, ".local", "bin", "claude")
		if _, err := os.Stat(link); err == nil {
			return link
		}
	}
	if link := executor.BrewCurrent(bin, "claude"); link != "" {
		return link
	}
	return bin
}

// Resolve returns the real path of bin (Current, then symbolic links
// resolved: the native
// install points ~/.local/bin/claude at versions/<version>) and the version
// that real binary reports. Run starts the real path, so the version read
// is the version that runs.
func Resolve(bin string, env []string) (path, version string, err error) {
	path, err = filepath.EvalSymlinks(Current(bin))
	if err != nil {
		return "", "", fmt.Errorf("claude: resolve %s: %w", bin, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("claude: %s --version: %w", path, err)
	}
	// "2.1.346 (Claude Code)"
	f := strings.Fields(string(out))
	if len(f) == 0 {
		return "", "", fmt.Errorf("claude: unexpected version output %q", strings.TrimSpace(string(out)))
	}
	return path, f[0], nil
}

// Executor runs Claude Code. One value serves every task; it is safe for
// concurrent runs.
type Executor struct {
	// Bin is the claude CLI as configured; every run resolves symbolic
	// links, reads the version of the real binary and starts that.
	Bin string
	// Logf receives diagnostics: error codes, mismatches and the last
	// stderr lines. Never prompts or command lines.
	Logf func(format string, args ...any)
}

var _ executor.Executor = (*Executor)(nil)

// ID implements executor.Executor.
func (e *Executor) ID() executor.ID { return ID }

func (e *Executor) logf(format string, args ...any) {
	if e.Logf != nil {
		e.Logf(format, args...)
	}
}

func owner(reason executor.OwnerReason, code string) executor.Result {
	return executor.Result{Outcome: executor.Failed, NeedsOwner: reason, ErrorCode: code}
}

// ProjectDir is where Claude Code keeps the sessions of a working
// directory: ~/.claude/projects/<cwd with every character other than a
// letter or digit turned into "-">.
func ProjectDir(home, cwd string) string {
	b := []byte(cwd)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	return filepath.Join(home, ".claude", "projects", string(b))
}

// DeleteSessions removes the sessions Claude Code kept for cwd, a
// synthetic directory AgentRelay made (the setup page's real-run check),
// so they never show in the owner's `claude --resume` list.
func DeleteSessions(home, cwd string) error {
	return os.RemoveAll(ProjectDir(home, cwd))
}
