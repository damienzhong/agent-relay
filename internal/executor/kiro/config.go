package kiro

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// AgentName is the dedicated agent of task n, agentrelay-<n>.
func AgentName(task int64) string { return "agentrelay-" + strconv.FormatInt(task, 10) }

// AgentFile is the agent configuration of task n in kiroHome. It stays
// after the task ends and is removed with its inbox (design「附件」).
func AgentFile(kiroHome string, task int64) string {
	return filepath.Join(kiroHome, "agents", AgentName(task)+".json")
}

// SandboxFile and CLIFile are the settings files in kiroHome.
func SandboxFile(kiroHome string) string { return filepath.Join(kiroHome, "settings", "sandbox.json") }
func CLIFile(kiroHome string) string     { return filepath.Join(kiroHome, "settings", "cli.json") }

// HookTimeout is the hook timeout in the agent configuration, in seconds:
// room for a push AgentRelay performs on an approved round (up to 120 s);
// ordinary verdicts come within 5 s.
const HookTimeout = 150

// credentialPaths are the credential locations under the home directory,
// the same list as Policy's 凭据位置 (TestCredentialsMatchPolicy).
var credentialPaths = []string{
	".ssh", ".aws", ".gnupg", ".config/gh", ".netrc", ".git-credentials",
	".docker/config.json", ".kube", "Library/Keychains", ".codex/auth.json", ".claude/.credentials.json",
	"Library/Application Support/kiro-cli",
}

// scope is the task's directories the configuration is written for. All
// paths are absolute and resolved.
type scope struct {
	task    int64
	home    string
	appData string
	// workspace is the task's own workspace, the working directory.
	workspace string
	// more are the workspace's other folders: writable like workspace.
	more    []string
	inbox   string
	tmp     string
	cache   string
	gitconf string
	// hookCommand is the hook command, HookCommand of the app's agentrelay
	// at its actual location.
	hookCommand string
	// plugins is what the prompt says about the plugins that are on: their
	// skills are read where they are.
	plugins string
	// skills are the project's skills told in the prompt (projectSkills).
	skills []executor.Skill
}

type rule struct {
	Capability string   `json:"capability"`
	Match      []string `json:"match"`
	Exclude    []string `json:"exclude,omitempty"`
	Effect     string   `json:"effect"`
}

type hookAction struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

type hook struct {
	Name    string     `json:"name"`
	Trigger string     `json:"trigger"`
	Matcher string     `json:"matcher"`
	Action  hookAction `json:"action"`
	Timeout int        `json:"timeout"`
}

type agentConfig struct {
	Name           string         `json:"name"`
	Description    string         `json:"description"`
	Prompt         string         `json:"prompt"`
	Tools          []string       `json:"tools"`
	IncludeMCPJSON bool           `json:"includeMcpJson"`
	IncludePowers  bool           `json:"includePowers"`
	MCPServers     map[string]any `json:"mcpServers"`
	Hooks          []hook         `json:"hooks"`
	Permissions    struct {
		Rules []rule `json:"rules"`
	} `json:"permissions"`
}

// shellQuote quotes s for a POSIX shell: kiro-cli runs hook commands with
// /bin/sh -c, and the app path may have spaces.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// HookCommand is the hook command for the agentrelay executable exe.
func HookCommand(exe string) string { return shellQuote(exe) + " guard" }

// tree is a directory and everything below it: Kiro patterns without
// wildcards match children, and the explicit /** form does too.
func tree(p string) []string { return []string{p, p + "/**"} }

func trees(ps ...string) []string {
	var out []string
	for _, p := range ps {
		if p != "" {
			out = append(out, tree(p)...)
		}
	}
	return out
}

// globChars are Kiro pattern syntax; a path with them cannot be written as
// a literal pattern.
const globChars = `*?[]{}\`

// rules are permissions.rules (design「Kiro 执行器」): they bind the
// built-in file tools and the sandboxed shell commands alike.
func (s scope) rules() ([]rule, error) {
	for _, p := range append([]string{s.home, s.appData, s.workspace, s.inbox, s.tmp, s.cache, s.gitconf}, s.more...) {
		if strings.ContainsAny(p, globChars) {
			return nil, errors.New(ErrPathUnsupported)
		}
	}
	var creds []string
	for _, c := range credentialPaths {
		creds = append(creds, tree(filepath.Join(s.home, c))...)
	}
	// Readable inside the application data directory: this task's inbox,
	// the shared cache, and the GIT_CONFIG_GLOBAL file git reads in every
	// command.
	readable := append(trees(s.inbox, s.cache), s.gitconf)
	// Writable at all: the workspace's folders (with their .git), $TMPDIR,
	// the cache.
	folders := append([]string{s.workspace}, s.more...)
	writable := trees(append(append([]string(nil), folders...), s.tmp, s.cache)...)
	// Inside each folder: its executor and git configuration.
	var config []string
	for _, f := range folders {
		for _, c := range policy.WorkspaceConfig {
			config = append(config, tree(filepath.Join(f, c))...)
		}
	}
	return []rule{
		{Capability: "fs_read", Match: creds, Effect: "deny"},
		{Capability: "fs_write", Match: creds, Effect: "deny"},
		{Capability: "fs_read", Match: tree(s.appData), Exclude: readable, Effect: "deny"},
		{Capability: "fs_write", Match: tree(s.appData), Exclude: trees(s.cache), Effect: "deny"},
		{Capability: "fs_write", Match: tree(s.inbox), Effect: "deny"},
		{Capability: "fs_write", Match: []string{"/**"}, Exclude: writable, Effect: "deny"},
		{Capability: "fs_write", Match: config, Effect: "deny"},
	}, nil
}

// prompt is the agent's prompt: the file return lines and, for a workspace
// with several folders, every folder's real path (kiro-cli takes one
// working directory; design「工作区」多个文件夹).
func (s scope) prompt() string {
	if len(s.more) == 0 {
		return executor.FileReturnInstructions + skillsPrompt(s.skills) + s.plugins
	}
	var b strings.Builder
	b.WriteString(executor.FileReturnInstructions)
	b.WriteString("\n\n这个工作区有 " + strconv.Itoa(len(s.more)+1) + " 个文件夹，都可以直接读写，其他文件夹用绝对路径：")
	b.WriteString("\n- " + s.workspace + "（当前目录）")
	for _, f := range s.more {
		b.WriteString("\n- " + f)
	}
	b.WriteString(skillsPrompt(s.skills) + s.plugins)
	return b.String()
}

// agentJSON is the dedicated agent configuration of the task. With full
// access (the owner's 完全权限) it has no permission rules.
//
// servers are the owner's MCP servers a run sharing the owner's ~/.kiro
// gets (includeMcpJson and an "@server" tool each).
func (s scope) agentJSON(full bool, servers []string) ([]byte, error) {
	rules, err := s.rules()
	if err != nil {
		return nil, err
	}
	if full {
		rules = []rule{}
	}
	a := agentConfig{
		Name:        AgentName(s.task),
		Description: "AgentRelay task #" + strconv.FormatInt(s.task, 10),
		Prompt:      s.prompt(),
		Tools:       []string{"read", "write", "shell"},
		MCPServers:  map[string]any{},
		Hooks: []hook{{
			Name: "agentrelay-guard", Trigger: "PreToolUse", Matcher: "*",
			Action:  hookAction{Type: "command", Command: s.hookCommand},
			Timeout: HookTimeout,
		}},
	}
	a.Permissions.Rules = rules
	if len(servers) > 0 {
		a.IncludeMCPJSON = true
		for _, n := range servers {
			a.Tools = append(a.Tools, "@"+n)
		}
	}
	return marshal(a)
}

var (
	sandboxJSON = mustMarshal(map[string]any{"enabled": true, "networkAccess": "DEFAULT_ALLOWED", "fsMode": "allow"})
	// sandboxOffJSON is sandbox.json with full access: kiro-cli's sandbox
	// also keeps ~/.ssh and the like from commands when no rule does (P57).
	sandboxOffJSON = mustMarshal(map[string]any{"enabled": false})
	cliJSON        = mustMarshal(map[string]any{"app.disableAutoupdates": true})
)

// sandboxSettings is the content of sandbox.json for a run. The file is
// shared by every run of the dedicated KIRO_HOME (kiro-cli has no
// per-run sandbox option): a run with full access started while another
// is going may turn that one's sandbox off as well when kiro-cli reads it
// again; the guard hook still judges every action of the other run by
// the rules.
func sandboxSettings(full bool) []byte {
	if full {
		return sandboxOffJSON
	}
	return sandboxJSON
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func mustMarshal(v any) []byte {
	b, err := marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// written is a file AgentRelay wrote and the SHA-256 of its content.
type written struct {
	path string
	sum  [32]byte
}

// writeFile replaces path atomically with content, readable only by the
// owner, and returns its hash.
func writeFile(path string, content []byte) (written, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return written{}, err
	}
	f, err := os.CreateTemp(dir, ".agentrelay-*")
	if err != nil {
		return written{}, err
	}
	_, err = f.Write(content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o600)
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
		return written{}, err
	}
	return written{path: path, sum: sha256.Sum256(content)}, nil
}

// check reports whether the file still has the content AgentRelay wrote.
func (w written) check() error {
	b, err := os.ReadFile(w.path)
	if err != nil {
		return err
	}
	if sha256.Sum256(b) != w.sum {
		return fmt.Errorf("kiro: %s changed after it was written", filepath.Base(w.path))
	}
	return nil
}

// hookCommandOf reads the hook command back from an agent configuration,
// so the self-check runs exactly what kiro-cli will run.
func hookCommandOf(agent []byte) (string, error) {
	var a agentConfig
	if err := json.Unmarshal(agent, &a); err != nil {
		return "", err
	}
	for _, h := range a.Hooks {
		if h.Trigger == "PreToolUse" && h.Action.Type == "command" && h.Action.Command != "" {
			return h.Action.Command, nil
		}
	}
	return "", errors.New("kiro: agent configuration has no PreToolUse command hook")
}
