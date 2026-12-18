package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// CredentialPaths are the credential locations, relative to the owner's
// home, the sandbox never lets a command read: the credential locations of
// the policy rule table (internal/policy).
var CredentialPaths = []string{
	".ssh",
	".aws",
	".gnupg",
	".config/gh",
	".netrc",
	".git-credentials",
	".docker/config.json",
	".kube",
	"Library/Keychains",
	".codex/auth.json",
	".claude/.credentials.json",
	"Library/Application Support/kiro-cli",
}

// layout is what one run's settings are built from.
type layout struct {
	workspace string // the process's working directory, writable
	inbox     string // readable, never writable
	home      string
	dataDir   string
	tmp       string
	// full is the owner's 完全权限 (executor.Request.FullAccess): no
	// sandbox and no --restricted, like Claude Code on the owner's own
	// terminal. Every tool call still asks, so each one is judged (and
	// accepted) and audited.
	full bool
}

func newLayout(req executor.Request) (layout, error) {
	l := layout{workspace: req.Workspace, inbox: req.Inbox, home: req.Env.Home, dataDir: req.Env.DataDir, tmp: req.Env.TmpDir, full: req.FullAccess}
	if req.Kind != executor.WorkspaceGit && req.Kind != executor.WorkspacePlain {
		return layout{}, fmt.Errorf("claude: workspace kind %q", req.Kind)
	}
	if len(req.MoreFolders) > 0 {
		return layout{}, errors.New("claude: a Claude Code workspace has one folder")
	}
	for name, p := range map[string]string{"Workspace": l.workspace, "Env.Home": l.home, "Env.DataDir": l.dataDir} {
		if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return layout{}, fmt.Errorf("claude: %s must be a clean absolute path, got %q", name, p)
		}
	}
	for _, p := range []string{l.inbox, l.tmp} {
		if p != "" && (!filepath.IsAbs(p) || filepath.Clean(p) != p) {
			return layout{}, fmt.Errorf("claude: %q must be a clean absolute path", p)
		}
	}
	if req.Task <= 0 {
		return layout{}, errors.New("claude: task number missing")
	}
	return l, nil
}

// settings is the --settings JSON (probe 4, 7 and the follow-ups): every
// call of the four tools asks; Bash runs in the sandbox with no way out;
// the sandbox reads everything but the credential locations and the
// application data directory (the task's inbox and the git config file
// excepted) and writes the workspace (its executor and git configuration
// excepted), the build caches and $TMPDIR. Hooks are off. /tmp stays
// writable: Claude Code keeps its own state there (/tmp/claude-<uid>).
// Under 完全权限 the sandbox is off (enabled false, which also wins over a
// project's settings); the ask rules stay.
func (l layout) settings() string {
	denyRead := []string{l.dataDir}
	for _, c := range CredentialPaths {
		denyRead = append(denyRead, filepath.Join(l.home, c))
	}
	allowRead := []string{executor.GitConfigPath(l.dataDir), executor.CacheDir(l.dataDir)}
	allowWrite := []string{executor.CacheDir(l.dataDir)}
	if l.tmp != "" {
		allowWrite = append(allowWrite, l.tmp)
	}
	var denyWrite []string
	for _, c := range policy.ProtectedConfig() {
		denyWrite = append(denyWrite, filepath.Join(l.workspace, c))
	}
	if l.inbox != "" {
		allowRead = append(allowRead, l.inbox)
		denyWrite = append(denyWrite, l.inbox)
	}
	sandbox := map[string]any{"enabled": false}
	if !l.full {
		sandbox = map[string]any{
			"enabled":                  true,
			"allowUnsandboxedCommands": false,
			"filesystem": map[string]any{
				"denyRead": denyRead, "allowRead": allowRead,
				"allowWrite": allowWrite, "denyWrite": denyWrite,
			},
		}
	}
	s := map[string]any{
		"permissions":     map[string]any{"ask": Tools, "defaultMode": "default"},
		"disableAllHooks": true,
		"sandbox":         sandbox,
	}
	b, err := json.Marshal(s)
	if err != nil {
		panic(err) // only strings and lists
	}
	return string(b)
}

// args is the command line after the binary. The prompt never goes here:
// it is the first user message on stdin.
func (l layout) args(req executor.Request) []string {
	a := []string{"-p",
		"--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--permission-prompt-tool", "stdio", "--permission-mode", "default",
	}
	if !l.full {
		// The file tools stay in the working directories; 完全权限 lets
		// them reach the whole Mac, as the owner's own Claude Code does.
		a = append(a, "--restricted")
	}
	a = append(a, "--tools", strings.Join(Tools, ","), "--strict-mcp-config", "--disable-slash-commands",
		// Only the project's settings and CLAUDE.md: the owner's ~/.claude
		// settings (plugins, env, apiKeyHelper) stay out. --settings wins
		// over the project's: its ask rules, the permission mode and the
		// sandbox hold even against a project allow list (probe, round 2).
		"--setting-sources", "project",
		"--settings", l.settings(),
		"--append-system-prompt", executor.FileReturnInstructions,
	)
	if l.inbox != "" {
		a = append(a, "--add-dir", l.inbox)
	}
	if req.Model != "" {
		a = append(a, "--model", req.Model)
	}
	if req.Effort != "" {
		a = append(a, "--effort", req.Effort)
	}
	if req.SessionID != "" {
		a = append(a, "--resume", req.SessionID)
	}
	return a
}
