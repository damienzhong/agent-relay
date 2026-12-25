package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
	// skills are the single skills of the run (Request.Skills) and bundles
	// its plugins; dirs are the temporary plugin folders made for them: one
	// for all the single skills, then one per plugin. named is what the AI
	// is told about the skills only the owner names. hide are the project's
	// own .claude/skills by name: Claude Code reads them itself without
	// --restricted, on or off, and the ones that are on come in dirs.
	skills  []executor.Skill
	bundles []executor.Plugin
	dirs    []string
	named   string
	hide    []string
}

// tools are the built-in tools of the run; init must list exactly these.
func (l layout) tools() []string {
	if len(l.dirs) == 0 {
		return Tools
	}
	out := append(append([]string(nil), Tools...), SkillTool, AgentTool)
	sort.Strings(out)
	return out
}

// addSkills makes the plugin folders of the run's skills and plugins below
// $TMPDIR; done removes them. Without any there is none, and skills stay
// off.
func (l *layout) addSkills(set *executor.SkillSet) (done func(), err error) {
	if !set.Any() {
		return func() {}, nil
	}
	done = func() {
		for _, d := range l.dirs {
			os.RemoveAll(d)
		}
	}
	defer func() {
		if err != nil {
			done()
			l.dirs = nil
			err = fmt.Errorf("claude: skills: %w", err)
		}
	}()
	if len(set.On) > 0 {
		dir, err := executor.LinkSkills(l.tmp, "skills", set.On)
		if err != nil {
			return nil, err
		}
		l.dirs = append(l.dirs, dir)
		if err := writeManifest(dir, pluginName); err != nil {
			return nil, err
		}
	}
	for _, p := range set.Plugins {
		dir, err := executor.LinkSkills(l.tmp, "skills", p.Skills)
		if err != nil {
			return nil, err
		}
		l.dirs = append(l.dirs, dir)
		if err := fillPlugin(dir, p); err != nil {
			return nil, err
		}
	}
	l.skills, l.bundles, l.named = set.On, set.Plugins, set.NamedPrompt(false)
	for _, k := range set.Own {
		if !k.Global {
			l.hide = append(l.hide, k.Name)
		}
	}
	return done, nil
}

func writeManifest(dir, name string) error {
	if err := os.Mkdir(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(map[string]string{"name": name, "version": "1.0.0", "description": "AgentRelay 里开着的 skill"})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), b, 0o600)
}

// notLoaded are the parts of a plugin's folder that Claude Code would act
// on by itself; skills, agents and commands are put in one by one.
var notLoaded = map[string]bool{"skills": true, "agents": true, "commands": true, "hooks": true, "monitors": true, "bin": true,
	"output-styles": true, "themes": true, "settings.json": true, "plugin.json": true}

// fillPlugin completes the folder dir, which has p's skills, to p without
// the parts that are not loaded. What the skills refer to in the plugin's
// folder is linked.
func fillPlugin(dir string, p executor.Plugin) error {
	if err := writeManifest(dir, p.Name); err != nil {
		return err
	}
	entries, err := os.ReadDir(p.Root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if n := e.Name(); !notLoaded[n] && !strings.HasPrefix(n, ".") {
			if err := os.Symlink(filepath.Join(p.Root, n), filepath.Join(dir, n)); err != nil {
				return err
			}
		}
	}
	if len(p.Agents) > 0 {
		if err := os.Mkdir(filepath.Join(dir, "agents"), 0o700); err != nil {
			return err
		}
	}
	for i, a := range p.Agents {
		b, err := os.ReadFile(a.File)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "agents", fmt.Sprintf("%d.md", i)), agentFile(a.Name, b), 0o600); err != nil {
			return err
		}
	}
	if len(p.Commands) > 0 {
		if err := os.Mkdir(filepath.Join(dir, "commands"), 0o700); err != nil {
			return err
		}
	}
	for _, c := range p.Commands {
		if err := os.Symlink(c, filepath.Join(dir, "commands", filepath.Base(c))); err != nil {
			return err
		}
	}
	return nil
}

// ownModel is a model Claude Code takes: a family, or an ID of names and
// numbers. Plugins made for another program name models it does not have.
var ownModel = regexp.MustCompile(`^(inherit|opus|sonnet|haiku|fable|claude-[a-z]+(-[0-9]+)+)$`)

// agentFile is a plugin agent's file for the run: without the front matter
// that sets how it runs, which is the run's to say, and without a model
// Claude Code does not have (the agent then runs with the run's).
func agentFile(name string, b []byte) []byte {
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	if strings.TrimSpace(lines[0]) != "---" {
		return []byte("---\nname: " + name + "\ndescription: " + name + "\n---\n" + string(b))
	}
	out := lines[:1:1]
	drop, head := false, true
	for _, line := range lines[1:] {
		if head && strings.TrimSpace(line) == "---" {
			drop, head = false, false
		}
		if head && line != "" && line[0] != ' ' && line[0] != '\t' && line[0] != '-' {
			key, value, _ := strings.Cut(line, ":")
			switch strings.TrimSpace(key) {
			case "permissionMode", "hooks", "mcpServers", "background", "isolation":
				drop = true
			case "model":
				drop = !ownModel.MatchString(strings.Trim(strings.TrimSpace(value), `"'`))
			default:
				drop = false
			}
		}
		if !drop {
			out = append(out, line)
		}
	}
	return []byte(strings.Join(out, "\n"))
}

// skillDirs are the folders of the skills and plugins outside the
// workspace: the file tools need them as working directories to read what
// a skill refers to.
func (l layout) skillDirs() []string {
	var out []string
	add := func(dir string) {
		if rel, err := filepath.Rel(l.workspace, dir); err != nil || !filepath.IsLocal(rel) {
			out = append(out, dir)
		}
	}
	for _, k := range l.skills {
		add(k.Dir)
	}
	for _, p := range l.bundles {
		add(p.Root)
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
	// Read like the workspace, never written: the owner's skills.
	denyWrite = append(append(denyWrite, l.dirs...), l.skillDirs()...)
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
	ask := Tools
	if len(l.dirs) > 0 {
		ask = append(append([]string(nil), Tools...), AgentTool)
	}
	s := map[string]any{
		"permissions":     map[string]any{"ask": ask, "defaultMode": "default"},
		"disableAllHooks": true,
		"sandbox":         sandbox,
	}
	if len(l.dirs) > 0 {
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
	if len(l.dirs) == 0 {
		a = append(a, "--disable-slash-commands")
	} else {
		// The CLI names a skill's files by the link in the plugin and checks
		// both that path and the real one, so both are added.
		for _, d := range l.dirs {
			a = append(a, "--plugin-dir", d, "--add-dir", d)
		}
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
		"--append-system-prompt", executor.FileReturnInstructions+l.named,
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
	for _, p := range l.bundles {
		short := strings.TrimPrefix(name, p.Name+":")
		for _, k := range p.Skills {
			if k.Name == short {
				return true
			}
		}
		for _, c := range p.Commands {
			if strings.TrimSuffix(filepath.Base(c), ".md") == short {
				return true
			}
		}
	}
	return false
}

// agentInput is the input an Agent call runs with: in the foreground,
// because the run ends with the main turn, and in the run's own folder,
// which the policy judges by. ok is false for an input that is no object.
func agentInput(input json.RawMessage) (json.RawMessage, bool) {
	in := map[string]json.RawMessage{}
	if json.Unmarshal(input, &in) != nil || in == nil {
		return nil, false
	}
	in["run_in_background"] = json.RawMessage("false")
	for _, k := range []string{"isolation", "mode", "team_name"} {
		delete(in, k)
	}
	b, err := json.Marshal(in)
	return b, err == nil
}
