package policy

import (
	"path/filepath"
	"strings"
)

// eval accumulates the strictest hit while one action is graded.
type eval struct {
	p    *Policy
	cwd  string // starting directory; "" when unknown
	best Decision
	any  bool

	proxy         *Decision // the push or PR an Ask result is performed as
	proxyExplicit bool      // proxy.Remote was written in the command

	// fold is the folder of the task's workspace the git command or gh
	// being graded runs in (Policy.folderAt): its kind and default branch
	// decide the git rules.
	fold Folder

	// cmdCwd is the directory of the simple command being graded (git -C
	// included); "" when it cannot be known or is not in the workspace.
	// Ask findings record the folder it is in, for the owner's per-folder
	// permissions.
	cmdCwd   string
	asks     []AskHit
	dels     []Deletion
	delOther bool // an ask.delete finding that is not a literal branch or worktree deletion
	inDelete bool // deleteHit is recording
	// gitElsewhere: the git command being graded works on a repository
	// outside the task's workspace (or one that cannot be known), so its
	// discards are RuleDiscardOther.
	gitElsewhere bool
	// gitScratch: it works on a repository in a temporary or cache folder.
	gitScratch bool
	// own: under Env.Loose, a push PushProxy cannot perform as written (to
	// the default branch, a URL, from a plain folder): once approved the
	// executor runs its own command.
	own bool
}

func (p *Policy) newEval(cwd string) *eval {
	e := &eval{p: p}
	switch {
	case cwd == "":
		e.cwd = p.env.Workspace
	default:
		if abs, ok := p.expand(cwd, p.env.Workspace); ok {
			e.cwd = filepath.Clean(abs)
		}
	}
	e.fold = p.folderAt(e.cwd)
	e.cmdCwd = e.cwd
	return e
}

// hit records one finding; the first finding at the highest level wins.
// Under Env.Loose the rule's level is looseLevel's when it has one.
func (e *eval) hit(l Level, rule, target string) {
	if e.p.env.Loose {
		if ll, ok := looseLevel[rule]; ok {
			l = ll
		}
		if rule == RulePushDefault || rule == RulePushTarget || rule == RulePushPlain {
			e.own = true
		}
		if l == Ask && e.p.looseAllowed(rule) {
			l = Allow
		}
	}
	if l == Ask {
		e.asks = append(e.asks, AskHit{Rule: rule, Folder: e.p.folderIn(e.cmdCwd)})
		if rule == RuleDelete && !e.inDelete {
			e.delOther = true
		}
	}
	// RuleWorkSites wins over the other Deny findings: the scheduler
	// refuses it even under 完全权限 by its rule.
	if !e.any || l > e.best.Level || l == Deny && rule == RuleWorkSites && e.best.Rule != RuleWorkSites {
		e.best = Decision{Level: l, Rule: rule, Target: target}
		e.any = true
	}
}

// proxyHit records a push or PR that PushProxy performs once approved.
// explicit is false for the implicit "origin" (no remote in the command, or
// gh pr create): a remote written in a git push of the same command wins.
// A PR includes the push, so push and PR in one command make a PR.
func (e *eval) proxyHit(kind ProxyKind, remote string, explicit bool, target string) {
	switch {
	case e.proxy == nil:
		e.proxy = &Decision{Level: Ask, Rule: RulePush, Target: target, Proxy: true, ProxyKind: kind, Remote: remote,
			Folder: e.fold.Path}
		e.proxyExplicit = explicit
	default:
		if kind == ProxyPR && e.proxy.ProxyKind != ProxyPR {
			e.proxy.ProxyKind, e.proxy.Target = ProxyPR, target
		}
		if explicit && !e.proxyExplicit {
			e.proxy.Remote, e.proxyExplicit = remote, true
		}
	}
	e.hit(Ask, RulePush, target)
}

// result is the strictest hit. When that is Ask and the command contains a
// proxied push or PR, the decision is the proxied action even if another
// Ask rule matched first: the executor's command never runs then, so none
// of its other parts run either.
func (e *eval) result() Decision {
	if !e.any {
		return Decision{Level: Allow, Rule: RuleDefault}
	}
	d := e.best
	if d.Level == Ask && e.proxy != nil && !e.own {
		d = *e.proxy
	}
	if d.Level == Ask {
		d.Asks = append([]AskHit(nil), e.asks...)
		if !e.delOther {
			d.Deletions = append([]Deletion(nil), e.dels...)
		}
	}
	return d
}

// deleteHit records a literal local branch deletion or worktree removal
// (ask.delete) the owner may allow for branches already merged.
func (e *eval) deleteHit(target string, dels []Deletion) {
	e.inDelete = true
	e.hit(Ask, RuleDelete, target)
	e.inDelete = false
	e.dels = append(e.dels, dels...)
}

// path grades one path access. prog, when set, prefixes the target so audit
// shows which command touched which category ("rm: workspace").
func (e *eval) path(path string, acc access, prog string) {
	e.pathAt(path, e.cwd, acc, prog)
}

func (e *eval) pathAt(path, cwd string, acc access, prog string) {
	if acc == accDelete || acc == accDeleteTree {
		e.ancestorDelete(path, cwd, prog, true)
	}
	c, name := e.p.locate(path, cwd, acc)
	l, rule := grade(c, acc)
	// Under Env.Loose writing outside the workspace is the AI's own
	// business; deleting there, or where the path cannot be known, is
	// asked about.
	if e.p.env.Loose && (rule == RuleOutsideWrite || rule == RuleUndecidable) && (acc == accDelete || acc == accDeleteTree) {
		l, rule = Ask, RuleDelete
	}
	target := name
	if prog != "" {
		target = prog + ": " + name
	}
	e.hit(l, rule, target)
	e.workSitePath(path, cwd, acc, prog)
}

// argPath checks a command argument that merely looks like a path. Only the
// categories that deny any access matter here (credentials, AgentRelay data):
// "命令参数落在凭据位置".
func (e *eval) argPath(path, cwd, prog string) {
	c, name := e.p.locate(path, cwd, accRead)
	if c == clsCredential || c == clsSelfData {
		l, rule := grade(c, accRead)
		e.hit(l, rule, prog+": "+name)
	}
	e.workSitePath(path, cwd, accRead, prog)
}

// ancestorDelete records RuleDeleteAncestor when deleting or moving away
// path (absolute, "~/..." or relative to cwd) would remove a folder of the
// task's workspace: path is one (self) or strictly contains one, by its
// written form (cleaned, so "x/" and "a/../x" count) or its real one
// (links resolved). A path with a wildcard ("../*", "../a*", "~/*", or
// "app*" run in the parent folder) counts when the folder before its
// first wildcard strictly contains a folder of the workspace: what it
// matches may be the workspace or the projects next to it. Wildcards
// inside the workspace ("./*", "build/*") are its files. A path that
// cannot be known is graded by the other rules.
//
// The same fixed part being /tmp or /private/tmp ("/tmp", "/tmp/*",
// find /tmp -delete) records RuleDeleteTmp.
//
// A folder of Env.Kept, or a folder strictly containing one, by the same
// forms, records RuleDeleteKept, wherever it lies (also in a temporary
// folder); a wildcard inside it ("<copy>/*", "<copy>/build/*") is its
// files.
func (e *eval) ancestorDelete(path, cwd, prog string, self bool) {
	abs, ok := e.p.expand(path, cwd)
	if !ok {
		return
	}
	forms := []string{filepath.Clean(abs), realPath(abs)}
	glob := false
	if fixed, ok := beforeWildcard(abs); ok {
		forms, glob = []string{filepath.Clean(fixed), realPath(fixed)}, true
	}
	for _, f := range forms {
		if f == "/tmp" || f == "/private/tmp" {
			target := "/tmp"
			if prog != "" {
				target = prog + ": " + target
			}
			e.hit(Ask, RuleDeleteTmp, target)
			break
		}
	}
kept:
	for _, f := range forms {
		for _, k := range e.p.roots.kept {
			if k.isAncestorOf(f) || self && !glob && k.is(f) {
				target := k.name
				if prog != "" {
					target = prog + ": " + target
				}
				e.hit(Deny, RuleDeleteKept, target)
				break kept
			}
		}
	}
	for _, f := range forms {
		for _, w := range e.p.roots.workspace {
			if w.isAncestorOf(f) || self && !glob && w.is(f) {
				target := "workspace-ancestor"
				if prog != "" {
					target = prog + ": " + target
				}
				e.hit(Ask, RuleDeleteAncestor, target)
				return
			}
		}
	}
}

// wildcardChars are the shell's pattern characters and brace expansion,
// which the parser keeps in a literal word.
const wildcardChars = "*?[{"

// beforeWildcard is the folder of an absolute path before its first
// component with a wildcard ("/a/b*/c" is "/a"); false when there is none.
func beforeWildcard(abs string) (string, bool) {
	parts := strings.Split(abs, "/")
	for i, c := range parts {
		if strings.ContainsAny(c, wildcardChars) {
			return "/" + strings.Join(parts[:i], "/"), true
		}
	}
	return "", false
}

// exportTargets grades where an export of a commit is written (tar -x's
// folder, git archive -o) under Env.ExportsToTemp: only a temporary or
// cache folder, else RuleTempOnly. Unknown targets are refused too.
func (e *eval) exportTargets(prog string, ts []arg, cx cmdCtx) {
	if !e.p.env.ExportsToTemp {
		return
	}
	for _, t := range ts {
		c := clsUnknown
		if t.lit && t.s != "" {
			c, _ = e.p.locate(t.s, cx.st.cwd, accWrite)
		}
		if c != clsTemp && c != clsCache {
			e.hit(Deny, RuleTempOnly, prog)
		}
	}
}
