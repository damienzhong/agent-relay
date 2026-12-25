package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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
	// skills are the skills of the run (Request.Skills), linked in plugin, a
	// temporary plugin folder made for it. hide are the project's own
	// .claude/skills by name: Claude Code reads them itself without
	// --restricted, on or off, and the ones that are on come in plugin.
	skills []executor.Skill
	plugin string
	hide   []string
}

// tools are the built-in tools of the run; init must list exactly these.
func (l layout) tools() []string {
	if l.plugin == "" {
		return Tools
	}
	out := append(append([]string(nil), Tools...), SkillTool)
	sort.Strings(out)
	return out
}

// addSkills links the run's skills into a plugin folder below $TMPDIR; done
// removes it. Without skills there is none, and skills stay off.
func (l *layout) addSkills(set *executor.SkillSet) (done func(), err error) {
	if set == nil || len(set.On) == 0 {
		return func() {}, nil
	}
	dir, err := executor.LinkSkills(l.tmp, "skills", set.On)
	if err != nil {
		return nil, err
	}
	done = func() { os.RemoveAll(dir) }
	manifest := filepath.Join(dir, ".claude-plugin")
	if err = os.Mkdir(manifest, 0o700); err == nil {
		err = os.WriteFile(filepath.Join(manifest, "plugin.json"),
			[]byte(`{"name":"`+pluginName+`","version":"1.0.0","description":"AgentRelay 里开着的 skill"}`), 0o600)
	}
	if err != nil {
		done()
		return nil, fmt.Errorf("claude: skills: %w", err)
	}
	l.plugin, l.skills = dir, set.On
	for _, k := range set.Own {
		if !k.Global {
			l.hide = append(l.hide, k.Name)
		}
	}
	return done, nil
}

// skillDirs are the folders of the skills outside the workspace: the file
// tools need them as working directories to read what a skill refers to.
func (l layout) skillDirs() []string {
	var out []string
	for _, k := range l.skills {
		if rel, err := filepath.Rel(l.workspace, k.Dir); err != nil || !filepath.IsLocal(rel) {
			out = append(out, k.Dir)
		}
	}
	return out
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
	if l.plugin != "" {
		// Read like the workspace, never written: the owner's skills.
		denyWrite = append(append(denyWrite, l.plugin), l.skillDirs()...)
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
	if l.plugin != "" {
		// Only the run's skills: not Claude Code's bundled ones, not the
		// project's own. A skill's !`command` lines would run at once,
		// without asking, so they are off.
		s["disableBundledSkills"] = true
		s["disableSkillShellExecution"] = true
		off := map[string]string{}
		for _, n := range l.hide {
			off[n] = "off"
		}
		s["skillOverrides"] = off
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
	a = append(a, "--tools", strings.Join(l.tools(), ","), "--strict-mcp-config")
	if l.plugin == "" {
		a = append(a, "--disable-slash-commands")
	} else {
		// The CLI names a skill's files by the link in the plugin and checks
		// both that path and the real one, so both are added.
		a = append(a, "--plugin-dir", l.plugin, "--add-dir", l.plugin)
		for _, d := range l.skillDirs() {
			a = append(a, "--add-dir", d)
		}
	}
	a = append(a,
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
	switch {
	case req.Model != "":
		a = append(a, "--model", req.Model)
	case req.OwnModel && req.SessionID != "":
		// A resumed session runs with the model of its last answer, not
		// with the default (real runs of 2.1.354 and 2.1.358, 2026-12-25).
		a = append(a, "--model", "default")
	}
	if req.Effort != "" {
		a = append(a, "--effort", req.Effort)
	}
	if req.SessionID != "" {
		a = append(a, "--resume", req.SessionID)
	}
	return a
}

// skillName is the skill a Skill call names, without the plugin.
func skillName(input json.RawMessage) string {
	var in struct {
		Skill string `json:"skill"`
	}
	_ = json.Unmarshal(input, &in)
	return strings.TrimPrefix(strings.TrimPrefix(in.Skill, "/"), pluginName+":")
}

// hasSkill reports whether a Skill call names one of the run's skills.
func (l layout) hasSkill(input json.RawMessage) bool {
	name := skillName(input)
	for _, k := range l.skills {
		if k.Name == name {
			return true
		}
	}
	return false
}
