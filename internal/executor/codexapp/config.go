package codexapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// ProfileName is the permission profile default_permissions selects.
const ProfileName = "agentrelay"

// Features are the feature flags every run turns off (design「Codex 执行器」
// 配置), checked in config/read as features.<name> = false. view_image is
// the view_image tool: app-server reads the file itself, outside the
// sandbox and without an approval request, so it is off and the owner's
// images go to the turn as localImage input instead (design「附件」).
// experimentalFeature/list of 0.174.0 lists it as view_image, enabled by
// default; --config features.view_image=false shows in config/read as
// config.features.view_image = false (verification/task-13-v4.md).
var Features = []string{"hooks", "plugins", "apps", "browser_use", "computer_use", "image_generation", "memories", "view_image"}

// CredentialPaths are the credential locations, relative to the owner's
// home, that the permission profile denies. They are the credential
// locations of the policy rule table (internal/policy).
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
	"Library/Application Support/kiro-cli",
}

// Access is a permission profile access mode.
type Access string

const (
	Read  Access = "read"
	Write Access = "write"
	Deny  Access = "deny"
)

// Entry is one filesystem entry of the permission profile.
type Entry struct {
	Path   string
	Access Access
}

// layout is what one run's permission profile is built from.
type layout struct {
	kind      executor.WorkspaceKind
	task      int64
	workspace string // the task's own workspace, the process's working directory
	inbox     string
	more      []string // Request.MoreWritable
	home      string
	dataDir   string
	tmp       string
	// full is the owner's 完全权限 (executor.Request.FullAccess): the
	// thread runs with sandbox danger-full-access, like Codex on the
	// owner's own terminal. The approval policy stays untrusted, so every
	// action is still judged (and accepted) and audited.
	full bool
}

func newLayout(req executor.Request) (layout, error) {
	l := layout{
		kind: req.Kind, task: req.Task, workspace: req.Workspace, inbox: req.Inbox, more: req.MoreWritable,
		home: req.Env.Home, dataDir: req.Env.DataDir, tmp: req.Env.TmpDir, full: req.FullAccess,
	}
	need := map[string]string{"Workspace": l.workspace, "Env.Home": l.home, "Env.DataDir": l.dataDir}
	if l.kind != executor.WorkspaceGit && l.kind != executor.WorkspacePlain {
		return layout{}, fmt.Errorf("codexapp: workspace kind %q", l.kind)
	}
	for name, p := range need {
		if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return layout{}, fmt.Errorf("codexapp: %s must be a clean absolute path, got %q", name, p)
		}
	}
	for _, p := range append([]string{l.inbox, l.tmp}, l.more...) {
		if p != "" && (!filepath.IsAbs(p) || filepath.Clean(p) != p) {
			return layout{}, fmt.Errorf("codexapp: %q must be a clean absolute path", p)
		}
	}
	if l.task <= 0 {
		return layout{}, errors.New("codexapp: task number missing")
	}
	return l, nil
}

// entries is the permission profile of design「两个执行器共用的约定」: everything
// readable except the credential locations and the application data
// directory; inside the data directory the task's inbox and the git config
// file are readable, the cache writable; the workspace is writable except
// its executor and git configuration (policy.WorkspaceConfig), which is
// read only; the real $TMPDIR is writable.
func (l layout) entries() []Entry {
	e := []Entry{{":minimal", Read}, {"/", Read}}
	for _, c := range CredentialPaths {
		e = append(e, Entry{filepath.Join(l.home, c), Deny})
	}
	e = append(e,
		Entry{l.dataDir, Deny},
		Entry{l.workspace, Write},
	)
	for _, c := range policy.WorkspaceConfig {
		e = append(e, Entry{filepath.Join(l.workspace, c), Read})
	}
	if l.inbox != "" {
		e = append(e, Entry{l.inbox, Read})
	}
	e = append(e,
		Entry{executor.GitConfigPath(l.dataDir), Read},
		Entry{executor.CacheDir(l.dataDir), Write},
	)
	if l.tmp != "" {
		e = append(e, Entry{l.tmp, Write})
	}
	for _, p := range l.more {
		e = append(e, Entry{p, Write})
	}
	return e
}

// access returns the access the profile gives path: the most specific
// entry that contains it wins, as the real sandbox does
// (verification/task-8-v4.md).
func access(entries []Entry, path string) Access {
	best, acc := -1, Deny
	for _, e := range entries {
		if strings.HasPrefix(e.Path, ":") {
			continue
		}
		if within(path, e.Path) && len(e.Path) > best {
			best, acc = len(e.Path), e.Access
		}
	}
	return acc
}

// within reports whether path is dir or inside it, lexically.
func within(path, dir string) bool {
	if dir == "/" {
		return strings.HasPrefix(path, "/")
	}
	return path == dir || strings.HasPrefix(path, dir+"/")
}

// writableRoots are the write entries Codex reports in thread/start's
// sandbox: every write entry except the workspace, which is the process's
// working directory and is not listed (verification/task-1-v4.md P9).
func (l layout) writableRoots() []string {
	var roots []string
	for _, e := range l.entries() {
		if e.Access == Write && e.Path != l.workspace {
			roots = append(roots, e.Path)
		}
	}
	sort.Strings(roots)
	return roots
}

// mcpName is a bare TOML key. Quoted keys (mcp_servers."a.b".enabled) make
// app-server fail to load the configuration, so servers with other names
// cannot be turned off and the run does not start.
var mcpName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// overrides are the --config values of one app-server process.
func overrides(entries []Entry, mcp []string) []string {
	var fs strings.Builder
	fs.WriteString("{")
	for i, e := range entries {
		if i > 0 {
			fs.WriteString(",")
		}
		fs.WriteString(tomlString(e.Path) + "=" + tomlString(string(e.Access)))
	}
	fs.WriteString("}")
	o := []string{
		`default_permissions="` + ProfileName + `"`,
		"permissions." + ProfileName + ".filesystem=" + fs.String(),
		"permissions." + ProfileName + ".network.enabled=true",
	}
	for _, f := range Features {
		o = append(o, "features."+f+"=false")
	}
	o = append(o, "allow_login_shell=false", `web_search="disabled"`)
	for _, name := range mcp {
		o = append(o, "mcp_servers."+name+".enabled=false")
	}
	return o
}

// args are app-server's command line arguments.
func args(entries []Entry, mcp []string) []string {
	a := []string{"app-server", "--listen", "stdio://"}
	for _, o := range overrides(entries, mcp) {
		a = append(a, "--config", o)
	}
	return a
}

// tomlString quotes s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// configCheck is the outcome of comparing config/read with the overrides.
type configCheck struct {
	// Mismatches name the keys whose effective value differs; never values.
	Mismatches []string
	// MCP are all MCP server names in the effective configuration;
	// Enabled are the ones not turned off.
	MCP, Enabled []string
	// Model and Effort are the owner's configured ones, "" when unset.
	Model, Effort string
}

type configRead struct {
	Config map[string]json.RawMessage `json:"config"`
	Layers []struct {
		Name struct {
			Type string `json:"type"`
		} `json:"name"`
		DisabledReason *string `json:"disabledReason"`
	} `json:"layers"`
}

// checkConfig compares a config/read result with what the overrides set.
func checkConfig(raw json.RawMessage, entries []Entry) (configCheck, error) {
	var cr configRead
	if err := json.Unmarshal(raw, &cr); err != nil {
		return configCheck{}, fmt.Errorf("codexapp: config/read: %w", err)
	}
	var c configCheck
	bad := func(key string) { c.Mismatches = append(c.Mismatches, key) }
	str := func(key, want string) {
		var v string
		if json.Unmarshal(cr.Config[key], &v) != nil || v != want {
			bad(key)
		}
	}
	_ = json.Unmarshal(cr.Config["model"], &c.Model)
	_ = json.Unmarshal(cr.Config["model_reasoning_effort"], &c.Effort)
	str("default_permissions", ProfileName)
	str("web_search", "disabled")
	var b *bool
	if json.Unmarshal(cr.Config["allow_login_shell"], &b) != nil || b == nil || *b {
		bad("allow_login_shell")
	}

	var features map[string]json.RawMessage
	_ = json.Unmarshal(cr.Config["features"], &features)
	for _, f := range Features {
		var v *bool
		if json.Unmarshal(features[f], &v) != nil || v == nil || *v {
			bad("features." + f)
		}
	}

	var perms map[string]struct {
		Filesystem map[string]json.RawMessage `json:"filesystem"`
		Network    struct {
			Enabled *bool `json:"enabled"`
		} `json:"network"`
	}
	_ = json.Unmarshal(cr.Config["permissions"], &perms)
	p, ok := perms[ProfileName]
	if !ok {
		bad("permissions." + ProfileName)
	} else {
		want := map[string]string{}
		for _, e := range entries {
			want[e.Path] = string(e.Access)
		}
		got := map[string]string{}
		for k, v := range p.Filesystem {
			if string(v) == "null" {
				continue // glob_scan_max_depth and other unset options
			}
			var s string
			if json.Unmarshal(v, &s) != nil {
				got[k] = string(v)
				continue
			}
			got[k] = s
		}
		if !equalMaps(want, got) {
			bad("permissions." + ProfileName + ".filesystem")
		}
		if p.Network.Enabled == nil || !*p.Network.Enabled {
			bad("permissions." + ProfileName + ".network.enabled")
		}
	}

	if raw := cr.Config["mcp_servers"]; len(raw) > 0 && string(raw) != "null" {
		var servers map[string]json.RawMessage
		if json.Unmarshal(raw, &servers) != nil {
			bad("mcp_servers")
		}
		for name, s := range servers {
			c.MCP = append(c.MCP, name)
			var server struct {
				Enabled *bool `json:"enabled"`
			}
			if json.Unmarshal(s, &server) != nil || server.Enabled == nil || *server.Enabled {
				c.Enabled = append(c.Enabled, name)
			}
		}
	}
	sort.Strings(c.MCP)
	sort.Strings(c.Enabled)

	sort.Strings(c.Mismatches)
	return c, nil
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// threadStarted is the part of the thread/start and thread/resume
// responses that is checked.
type threadStarted struct {
	Thread struct {
		ID string `json:"id"`
	} `json:"thread"`
	Cwd               string          `json:"cwd"`
	ApprovalPolicy    json.RawMessage `json:"approvalPolicy"`
	ApprovalsReviewer string          `json:"approvalsReviewer"`
	Sandbox           struct {
		Type          string   `json:"type"`
		WritableRoots []string `json:"writableRoots"`
		NetworkAccess bool     `json:"networkAccess"`
	} `json:"sandbox"`
	ActivePermissionProfile *struct {
		ID string `json:"id"`
	} `json:"activePermissionProfile"`
}

// checkSandbox compares the sandbox a thread got with the profile: Codex
// derives workspaceWrite from default_permissions, and the writable roots
// are the profile's write entries without the workspace. Under 完全权限
// the thread asked for danger-full-access, which replaces the profile:
// app-server answers dangerFullAccess and no active profile (codex-cli
// 0.178.0-alpha.5).
func checkSandbox(ts threadStarted, l layout) []string {
	var bad []string
	if l.full {
		if ts.Sandbox.Type != "dangerFullAccess" {
			bad = append(bad, "sandbox.type")
		}
	} else {
		if ts.Sandbox.Type != "workspaceWrite" {
			bad = append(bad, "sandbox.type")
		}
		roots := append([]string(nil), ts.Sandbox.WritableRoots...)
		sort.Strings(roots)
		if strings.Join(roots, "\x00") != strings.Join(l.writableRoots(), "\x00") {
			bad = append(bad, "sandbox.writableRoots")
		}
		if !ts.Sandbox.NetworkAccess {
			bad = append(bad, "sandbox.networkAccess")
		}
		if ts.ActivePermissionProfile == nil || ts.ActivePermissionProfile.ID != ProfileName {
			bad = append(bad, "activePermissionProfile")
		}
	}
	var policy string
	if json.Unmarshal(ts.ApprovalPolicy, &policy) != nil || policy != "untrusted" {
		bad = append(bad, "approvalPolicy")
	}
	if ts.ApprovalsReviewer != "user" {
		bad = append(bad, "approvalsReviewer")
	}
	if ts.Cwd != l.workspace {
		bad = append(bad, "cwd")
	}
	return bad
}

// skillArgs turn off the skills Codex finds in its own folders and the
// owner turned off in 「技能」. With none off nothing is passed, and the
// owner's own skills.config applies.
func skillArgs(set *executor.SkillSet) []string {
	off := set.Off()
	if len(off) == 0 {
		return nil
	}
	var b strings.Builder
	for i, k := range off {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString("{path=" + tomlString(filepath.Join(k.Path, "SKILL.md")) + ",enabled=false}")
	}
	return []string{"--config", "skills.config=[" + b.String() + "]"}
}

// instructions are the thread's developerInstructions: Codex lists the
// plugins' skills itself, but knows neither their agents nor 「/名字」.
func instructions(set *executor.SkillSet) string {
	s := executor.FileReturnInstructions
	if set != nil && len(set.Plugins) > 0 {
		s += "\n\n消息里写了 /名字 或 /插件:名字，就是用户点名要用那个 skill：先读它的 SKILL.md，按它做。"
	}
	return s + set.AgentsPrompt()
}
