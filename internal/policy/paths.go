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

// class is the category of a path. The classes up to clsWorkspace are the
// protected ones (see locate); within a level, a lower class wins.
type class int

const (
	clsCredential     class = iota // any access: Deny
	clsSelfData                    // AgentRelay data outside this task's copy, inbox, object dir and cache: any access Deny
	clsSelfConfig                  // app bundle, executor config inside the copy: writes Deny
	clsInbox                       // this task's inbox: writes Deny
	clsWorkspace                   // the task's own workspace: writes Deny
	clsCopy                        // this task's copy
	clsObjects                     // this task's git object directory
	clsOtherWorkspace              // another added workspace: writes Ask
	clsCache                       // AgentRelay's build and dependency cache
	clsTemp                        // $TMPDIR
	clsDev                         // /dev/null and friends
	clsOutside                     // everything else
	clsUnknown                     // cannot be resolved statically
)

type root struct {
	name  string
	forms []string // cleaned lexical path and real path
}

type roots struct {
	credential []root
	appData    root
	bundle     root
	workspace  root
	others     []root // other added workspaces
	copy       root
	inbox      root
	objects    root
	base       root
	putbacks   root
	cache      root
	temp       root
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
	{"Library/Application Support/kiro-cli", "credential:kiro"},
}

// executorConfig are the directories inside the copy that, when written,
// can replace the executor's own agent, hooks or sandbox settings.
var executorConfig = []string{".kiro/agents", ".kiro/hooks", ".kiro/settings", ".codex"}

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

func newRoots(env Env) roots {
	var r roots
	for _, c := range credentialPaths {
		r.credential = append(r.credential, newRoot(c.name, filepath.Join(env.Home, c.rel)))
	}
	r.appData = newRoot("agentrelay:data", env.AppDataDir)
	r.bundle = newRoot("agentrelay:app", env.AppBundle)
	r.workspace = newRoot("workspace", env.Workspace)
	for _, w := range env.OtherWorkspaces {
		r.others = append(r.others, newRoot("other-workspace", w))
	}
	r.copy = newRoot("copy", env.Copy)
	r.inbox = newRoot("inbox", env.Inbox)
	r.objects = newRoot("objects", env.Objects)
	r.base = newRoot("agentrelay:base", env.Base)
	r.putbacks = newRoot("agentrelay:putbacks", env.PutBacks)
	r.cache = newRoot("cache", env.CacheDir)
	r.temp = newRoot("tmp", env.TempDir)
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
	if rs.isExecutorConfig(p) {
		return clsSelfConfig, "agentrelay:executor-config"
	}
	// The baseline and the put-back backups first, so that no nesting of the
	// task's directories ever makes them reachable.
	for _, r := range []root{rs.base, rs.putbacks} {
		if r.contains(p) {
			return clsSelfData, r.name
		}
	}
	if rs.copy.contains(p) {
		return clsCopy, rs.copy.name
	}
	if rs.inbox.contains(p) {
		return clsInbox, rs.inbox.name
	}
	if rs.objects.contains(p) {
		return clsObjects, rs.objects.name
	}
	if rs.cache.contains(p) {
		return clsCache, rs.cache.name
	}
	// The rest of AgentRelay's data, including other tasks' copies, inboxes
	// and object directories: the sandbox cannot read them either.
	if rs.appData.contains(p) {
		return clsSelfData, rs.appData.name
	}
	if rs.bundle.contains(p) {
		return clsSelfConfig, rs.bundle.name
	}
	if rs.workspace.contains(p) {
		return clsWorkspace, rs.workspace.name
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
	return clsOutside, "outside"
}

func (rs *roots) isExecutorConfig(p string) bool {
	for _, f := range rs.copy.forms {
		for _, d := range executorConfig {
			if under(p, f+"/"+d) {
				return true
			}
		}
	}
	return false
}

// parentOfExecutorConfig reports whether p strictly contains the executor
// config of the copy (e.g. the copy itself or its .kiro).
func (rs *roots) parentOfExecutorConfig(p string) bool {
	for _, f := range rs.copy.forms {
		for _, d := range executorConfig {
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
	if rs.parentOfExecutorConfig(p) {
		return clsSelfConfig, "agentrelay:executor-config", true
	}
	if rs.bundle.isAncestorOf(p) {
		return clsSelfConfig, rs.bundle.name, true
	}
	if rs.workspace.isAncestorOf(p) {
		return clsWorkspace, rs.workspace.name, true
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
	case clsWorkspace:
		if acc.writes() {
			return Deny, RuleWorkspace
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
// (credential, AgentRelay, workspace), never loosen or merely "outside".
func (p *Policy) locate(path, cwd string, acc access) (class, string) {
	abs, ok := p.expand(path, cwd)
	if !ok {
		return clsUnknown, "unknown"
	}
	lex, real := filepath.Clean(abs), realPath(abs)
	bestC, bestN := p.roots.classify(real)
	bestL, _ := grade(bestC, acc)
	consider := func(c class, n string) {
		if c > clsWorkspace {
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
