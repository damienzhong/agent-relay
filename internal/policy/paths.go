package policy

import (
	"os"
	"path/filepath"
	"strings"
)

// access is how an action touches a path.
type access int

const (
	accRead       access = iota
	accWrite             // create or modify
	accDelete            // remove one entry
	accDeleteTree        // recursive remove, or move away
	accGrant             // a sandbox permission request for the path
)

func (a access) writes() bool { return a != accRead }

// class is the category of a path. The classes up to clsInbox are the
// protected ones (see locate); within a level, a lower class wins.
type class int

const (
	clsCredential      class = iota // any access: Deny
	clsSelfData                     // AgentRelay data outside this task's inbox and the cache: any access Deny
	clsSelfConfig                   // the app bundle: writes Deny
	clsWorkspaceConfig              // the workspace's .kiro, .codex, .claude, .git/config, .git/hooks: writes Deny
	clsInbox                        // this task's inbox: writes Deny
	clsWorkspace                    // the task's own workspace: Allow
	clsOtherWorkspace               // another added workspace: writes Ask
	clsCache                        // AgentRelay's build and dependency cache
	clsTemp                         // $TMPDIR
	clsDev                          // /dev/null and friends
	clsOutside                      // everything else
	clsUnknown                      // cannot be resolved statically
)

type root struct {
	name  string
	forms []string // cleaned lexical path and real path
}

type roots struct {
	credential []root
	appData    root
	bundle     root
	workspace  []root // the folders of the task's workspace, primary first
	others     []root // other added workspaces
	// wsInData: a workspace folder lies inside the application data directory
	// (the setup page's synthetic verification repository); there the
	// workspace is the more specific root and wins.
	wsInData bool
	inbox    root
	readable []root // Env.Readable: read only like the inbox
	cache    root
	temp     root
	moreTemp []root // Env.MoreTemp
	kept     []root // Env.Kept
	// workSecret and workGuarded are 工作站点's (Env.WorkSites).
	workSecret, workGuarded []root
}

var credentialPaths = []struct{ rel, name string }{
	{".ssh", "credential:ssh"},
	{".aws", "credential:aws"},
	{".gnupg", "credential:gnupg"},
	{".config/gh", "credential:gh"},
	{".netrc", "credential:netrc"},
	{".git-credentials", "credential:git"},
	{".docker/config.json", "credential:docker"},
	{".kube", "credential:kube"},
	{"Library/Keychains", "credential:keychain"},
	{".codex/auth.json", "credential:codex"},
	{".claude/.credentials.json", "credential:claude"},
	{"Library/Application Support/kiro-cli", "credential:kiro"},
}

// WorkspaceConfig are the paths inside the workspace that, when written,
// replace the executors' own agent, hooks or sandbox settings, or make git
// run what the AI wrote outside the sandbox (design「两个执行器共用的约定」).
// Policy denies writing them; the Kiro permission rules and the Codex
// permission profile deny it too.
var WorkspaceConfig = []string{".kiro", ".codex", ".git/config", ".git/hooks"}

// ClaudeConfig is Claude Code's settings, hooks and agents directory in the
// workspace. Policy and the Claude Code sandbox deny writing it like
// WorkspaceConfig; the Kiro and Codex profiles do not list it (their
// recorded contracts predate Claude Code).
const ClaudeConfig = ".claude"

// ProtectedConfig is WorkspaceConfig and ClaudeConfig: every workspace
// path policy denies writing.
func ProtectedConfig() []string {
	return append(append([]string(nil), WorkspaceConfig...), ClaudeConfig)
}

var devPaths = []string{"/dev/null", "/dev/zero", "/dev/stdin", "/dev/stdout", "/dev/stderr", "/dev/tty", "/dev/random", "/dev/urandom", "/dev/fd"}

func newRoot(name, p string) root {
	if p == "" {
		return root{name: name}
	}
	r := root{name: name, forms: []string{filepath.Clean(p)}}
	if real := realPath(p); !strings.EqualFold(real, r.forms[0]) {
		r.forms = append(r.forms, real)
	}
	return r
}

func newRoots(folders []Folder, env Env) roots {
	var r roots
	for _, c := range credentialPaths {
		r.credential = append(r.credential, newRoot(c.name, filepath.Join(env.Home, c.rel)))
	}
	r.appData = newRoot("agentrelay:data", env.AppDataDir)
	r.bundle = newRoot("agentrelay:app", env.AppBundle)
	for _, f := range folders {
		r.workspace = append(r.workspace, newRoot("workspace", f.Path))
	}
	for _, w := range env.OtherWorkspaces {
		r.others = append(r.others, newRoot("other-workspace", w))
	}
	for _, f := range r.workspace {
		for _, w := range f.forms {
			r.wsInData = r.wsInData || r.appData.contains(w)
		}
	}
	r.inbox = newRoot("inbox", env.Inbox)
	r.cache = newRoot("cache", env.CacheDir)
	r.temp = newRoot("tmp", env.TempDir)
	for _, p := range env.Readable {
		r.readable = append(r.readable, newRoot("session-output", p))
	}
	for _, p := range env.MoreTemp {
		r.moreTemp = append(r.moreTemp, newRoot("tmp", p))
	}
	for _, p := range env.Kept {
		r.kept = append(r.kept, newRoot("kept-copy", p))
	}
	r.workSecret, r.workGuarded = newWorkRoots(env.WorkSites)
	return r
}

// under reports whether p is root or inside it. macOS volumes are case
// insensitive by default, so the comparison is too (stricter, never looser).
func under(p, root string) bool {
	if root == "" {
		return false
	}
	if root == "/" {
		return strings.HasPrefix(p, "/")
	}
	if len(p) < len(root) || !strings.EqualFold(p[:len(root)], root) {
		return false
	}
	return len(p) == len(root) || p[len(root)] == '/'
}

func (r root) contains(p string) bool {
	for _, f := range r.forms {
		if under(p, f) {
			return true
		}
	}
	return false
}

// is reports whether p is root itself (one of its forms).
func (r root) is(p string) bool {
	for _, f := range r.forms {
		if strings.EqualFold(f, p) {
			return true
		}
	}
	return false
}

// isAncestorOf reports whether p strictly contains root (deleting or granting
// p affects root).
func (r root) isAncestorOf(p string) bool {
	for _, f := range r.forms {
		if under(f, p) && !strings.EqualFold(f, p) {
			return true
		}
	}
	return false
}

// classify returns the category of one absolute, cleaned path form.
func (rs *roots) classify(p string) (class, string) {
	for _, c := range rs.credential {
		if c.contains(p) {
			return clsCredential, c.name
		}
	}
	if rs.isWorkspaceConfig(p) {
		return clsWorkspaceConfig, "workspace-config"
	}
	if rs.inbox.contains(p) {
		return clsInbox, rs.inbox.name
	}
	for _, r := range rs.readable {
		if r.contains(p) {
			return clsInbox, r.name
		}
	}
	if rs.cache.contains(p) {
		return clsCache, rs.cache.name
	}
	if rs.wsInData && rs.inWorkspace(p) {
		return clsWorkspace, "workspace"
	}
	// The rest of AgentRelay's data, including other tasks' inboxes: the
	// sandbox cannot read them either.
	if rs.appData.contains(p) {
		return clsSelfData, rs.appData.name
	}
	if rs.bundle.contains(p) {
		return clsSelfConfig, rs.bundle.name
	}
	if rs.inWorkspace(p) {
		return clsWorkspace, "workspace"
	}
	for _, w := range rs.others {
		if w.contains(p) {
			return clsOtherWorkspace, w.name
		}
	}
	for _, d := range devPaths {
		if under(p, d) {
			return clsDev, "dev"
		}
	}
	if rs.temp.contains(p) {
		return clsTemp, rs.temp.name
	}
	for _, r := range rs.moreTemp {
		// What is inside: the folder itself is shared (/private/tmp).
		if r.contains(p) && !r.is(p) {
			return clsTemp, r.name
		}
	}
	return clsOutside, "outside"
}

// inWorkspace reports whether p is in a folder of the task's workspace.
func (rs *roots) inWorkspace(p string) bool {
	for _, r := range rs.workspace {
		if r.contains(p) {
			return true
		}
	}
	return false
}

// workspaceForms are the path forms of every folder of the task's
// workspace.
func (rs *roots) workspaceForms() []string {
	var out []string
	for _, r := range rs.workspace {
		out = append(out, r.forms...)
	}
	return out
}

func (rs *roots) isWorkspaceConfig(p string) bool {
	for _, f := range rs.workspaceForms() {
		for _, d := range ProtectedConfig() {
			if under(p, f+"/"+d) {
				return true
			}
		}
	}
	return false
}

// parentOfWorkspaceConfig reports whether p strictly contains the
// workspace's configuration (e.g. a workspace folder itself or its .git).
func (rs *roots) parentOfWorkspaceConfig(p string) bool {
	for _, f := range rs.workspaceForms() {
		for _, d := range ProtectedConfig() {
			if x := f + "/" + d; under(x, p) && !strings.EqualFold(x, p) {
				return true
			}
		}
	}
	return false
}

// ancestorClass is used for deletes and grants: removing a parent removes
// everything protected below it.
func (rs *roots) ancestorClass(p string) (class, string, bool) {
	for _, c := range rs.credential {
		if c.isAncestorOf(p) {
			return clsCredential, c.name, true
		}
	}
	if rs.appData.isAncestorOf(p) {
		return clsSelfData, rs.appData.name, true
	}
	if rs.parentOfWorkspaceConfig(p) {
		return clsWorkspaceConfig, "workspace-config", true
	}
	if rs.bundle.isAncestorOf(p) {
		return clsSelfConfig, rs.bundle.name, true
	}
	return 0, "", false
}

// grade turns a class and an access into a level and rule.
func grade(c class, acc access) (Level, string) {
	switch c {
	case clsCredential:
		return Deny, RuleCredential
	case clsSelfData:
		return Deny, RuleAgentRelay
	case clsSelfConfig, clsInbox:
		if acc.writes() {
			return Deny, RuleAgentRelay
		}
	case clsWorkspaceConfig:
		if acc.writes() {
			return Deny, RuleWorkspaceConfig
		}
	case clsOtherWorkspace, clsOutside:
		switch acc {
		case accWrite, accDelete, accGrant:
			return Ask, RuleOutsideWrite
		case accDeleteTree:
			return Ask, RuleDelete
		}
	case clsUnknown:
		return Ask, RuleUndecidable
	}
	return Allow, RuleDefault
}

// expand turns p into an absolute path string (not cleaned, so ".." can be
// resolved against real directories). ok is false when it cannot be
// determined statically.
func (p *Policy) expand(path, cwd string) (string, bool) {
	switch {
	case path == "":
		return "", false
	case path == "~":
		return p.env.Home, true
	case strings.HasPrefix(path, "~/"):
		return p.env.Home + path[1:], true
	case strings.HasPrefix(path, "~"): // ~user
		return "", false
	case filepath.IsAbs(path):
		return path, true
	case cwd == "":
		return "", false
	}
	return cwd + "/" + path, true
}

// locate returns the class and name of path. The real (symlink-resolved)
// form decides; the lexical form can only add a protected category
// (credential, AgentRelay, workspace configuration, inbox), never loosen or
// merely "outside".
func (p *Policy) locate(path, cwd string, acc access) (class, string) {
	abs, ok := p.expand(path, cwd)
	if !ok {
		return clsUnknown, "unknown"
	}
	lex, real := filepath.Clean(abs), realPath(abs)
	bestC, bestN := p.roots.classify(real)
	bestL, _ := grade(bestC, acc)
	consider := func(c class, n string) {
		if c > clsInbox {
			return
		}
		if l, _ := grade(c, acc); l > bestL || (l == bestL && c < bestC) {
			bestC, bestN, bestL = c, n, l
		}
	}
	for _, f := range []string{real, lex} {
		if f == lex {
			consider(p.roots.classify(f))
		}
		if acc == accDelete || acc == accDeleteTree || acc == accGrant {
			if c, n, ok := p.roots.ancestorClass(f); ok {
				consider(c, n)
			}
		}
	}
	return bestC, bestN
}

// realPath resolves symbolic links component by component. Components that
// do not exist (or cannot be read) are appended lexically. ".." is applied
// after resolving the component before it, as the kernel does.
func realPath(p string) string {
	if !filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	parts := strings.Split(p, "/")
	cur := "/"
	hops := 0
	for i := 0; i < len(parts); i++ {
		name := parts[i]
		switch name {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, name)
		fi, err := os.Lstat(next)
		if err != nil {
			return filepath.Join(append([]string{next}, parts[i+1:]...)...)
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		hops++
		target, err := os.Readlink(next)
		if err != nil || hops > 40 {
			return filepath.Join(append([]string{next}, parts[i+1:]...)...)
		}
		if !filepath.IsAbs(target) {
			target = cur + "/" + target
		}
		parts = append(strings.Split(target, "/"), parts[i+1:]...)
		cur = "/"
		i = -1
	}
	return cur
}
