package policy

import (
	"path/filepath"
	"regexp"
	"strings"
)

// gitLoc is where a git command operates, from least to most sensitive.
type gitLoc int

const (
	locCopy      gitLoc = iota // this task's copy or object dir (or a worktree admin dir)
	locScratch                 // tmp or cache: some throwaway repository
	locOther                   // any other directory
	locUnknown                 // cannot be known statically
	locWorkspace               // the owner's working directory
)

// gitValued are git's global options that take a value.
var gitValued = set("-C -c --git-dir --work-tree --namespace --super-prefix --config-env --list-cmds")

// gitSplit separates global options, the subcommand and its arguments.
// sub is "" when there is none or it is not a literal.
func gitSplit(args []arg) (globals []arg, sub string, rest []arg) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case !a.lit:
			return args[:i], "", args[i:]
		case gitValued[a.s]:
			i++
		case strings.HasPrefix(a.s, "-"):
		default:
			return args[:i], a.s, args[i+1:]
		}
	}
	return args, "", nil
}

// gitReadOnly never change the repository or its working tree.
var gitReadOnly = set(`status diff log show rev-parse rev-list ls-files ls-tree ls-remote cat-file blame annotate
	grep describe shortlog merge-base name-rev for-each-ref show-ref count-objects check-ignore check-attr
	check-ref-format var help version whatchanged range-diff cherry show-branch verify-commit verify-tag
	fsck difftool archive fetch push`)

// gitMutating change the repository, the index or the working tree.
var gitMutating = set(`add commit checkout switch restore reset merge rebase cherry-pick revert pull stash rm mv
	clean apply am gc prune repack maintenance replace commit-tree hash-object write-tree read-tree
	update-index checkout-index mktag mktree pack-objects unpack-objects format-patch filter-branch
	filter-repo bisect notes submodule mergetool rerere lfs worktree branch tag remote config reflog
	sparse-checkout symbolic-ref update-ref pack-refs prune-packed hook`)

// isDefaultRef reports whether s names the default branch. Loose refs live
// on a case-insensitive volume, so the comparison is too. A plain workspace
// may have no default branch.
func (e *eval) isDefaultRef(s string) bool {
	d := e.p.env.DefaultBranch
	if d == "" {
		return false
	}
	s = strings.TrimPrefix(s, "+")
	return strings.EqualFold(s, d) || strings.EqualFold(s, "refs/heads/"+d) || strings.EqualFold(s, "heads/"+d)
}

func (e *eval) git(_ string, rest []arg, cx cmdCtx) {
	globals, sub, args := gitSplit(rest)
	dir, loc := e.gitLocation(globals, cx)
	if sub == "" {
		if len(args) > 0 {
			e.hit(Ask, RuleUndecidable, "git")
		}
		return
	}
	t := "git " + sub
	if sub == "credential" {
		e.hit(Deny, RuleCredential, t)
		return
	}
	if sub == "send-pack" || sub == "http-push" {
		// Push plumbing: the target is always a URL or a path.
		if e.p.env.WorkspaceKind == WorkspacePlain {
			e.hit(Deny, RulePushPlain, t)
		} else {
			e.hit(Deny, RulePushTarget, t)
		}
		return
	}
	if !gitReadOnly[sub] && !gitMutating[sub] && sub != "clone" && sub != "init" {
		e.hit(Ask, RuleUndecidable, t) // alias or plugin: unknown effect
		return
	}
	gx := cx
	gx.st = &shState{cwd: dir}
	ours := loc == locCopy || loc == locWorkspace || loc == locUnknown
	e.gitRules(sub, args, t, ours, gx)
	if !gitMutating[sub] || gitQuery(sub, args) {
		return
	}
	switch loc {
	case locWorkspace:
		rule := RuleWorkspace
		if sub == "merge" || sub == "pull" || sub == "rebase" {
			rule = RuleDefaultBranch
		}
		e.hit(Deny, rule, t)
	case locUnknown:
		e.hit(Ask, RuleUndecidable, t)
	case locOther:
		e.hit(Ask, RuleOutsideWrite, t)
	}
}

// gitLocation returns the directory git runs in and the most sensitive
// location among it, --git-dir, --work-tree and GIT_DIR/GIT_WORK_TREE.
func (e *eval) gitLocation(globals []arg, cx cmdCtx) (string, gitLoc) {
	dir := cx.st.cwd
	var extra []string
	unknown := false
	for i := 0; i < len(globals); i++ {
		g := globals[i].s
		switch {
		case g == "-C" || g == "--git-dir" || g == "--work-tree":
			if i+1 >= len(globals) || !globals[i+1].lit {
				unknown = true
			} else if g == "-C" {
				dir = e.chdir(dir, globals, i+1)
			} else {
				extra = append(extra, globals[i+1].s)
			}
			i++
		case strings.HasPrefix(g, "--git-dir=") || strings.HasPrefix(g, "--work-tree="):
			_, v, _ := strings.Cut(g, "=")
			extra = append(extra, v)
		}
	}
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE"} {
		if v, ok := cx.env[k]; ok {
			if v == "\x00" {
				unknown = true
			} else {
				extra = append(extra, v)
			}
		}
	}
	loc := e.dirLoc(dir)
	for _, x := range extra {
		abs, ok := e.p.expand(x, dir)
		l := locUnknown
		if ok {
			l = e.dirLoc(filepath.Clean(abs))
		}
		loc = max(loc, l)
	}
	if unknown {
		loc = max(loc, locUnknown)
	}
	return dir, loc
}

func (e *eval) dirLoc(d string) gitLoc {
	if d == "" {
		return locUnknown
	}
	c, _ := e.p.locate(d, "", accRead)
	switch c {
	case clsCopy, clsObjects:
		return locCopy
	case clsWorkspace:
		// A git task's worktree admin dir lives in <workspace>/.git/worktrees/<n>.
		if e.p.env.WorkspaceKind == WorkspaceGit {
			for _, f := range e.p.roots.workspace.forms {
				if under(d, f+"/.git/worktrees") && len(d) > len(f+"/.git/worktrees") {
					return locCopy
				}
			}
		}
		return locWorkspace
	case clsCache, clsTemp, clsDev:
		return locScratch
	case clsUnknown:
		return locUnknown
	}
	return locOther
}

// gitQuery reports subcommand forms that only read (git branch, git config
// --get, git stash list, ...).
func gitQuery(sub string, args []arg) bool {
	p := parseArgs(args, "")
	first, _ := p.word(0)
	switch sub {
	case "branch":
		return len(p.pos) == 0 || p.has("-l", "--list", "-a", "--all", "-r", "--remotes", "-v", "-vv", "--verbose",
			"--contains", "--no-contains", "--merged", "--no-merged", "--points-at", "--format", "--sort", "--show-current", "--column")
	case "tag":
		return len(p.pos) == 0 || p.has("-l", "--list", "--contains", "--no-contains", "--points-at", "--merged", "--no-merged", "-v", "--verify") ||
			hasPrefixOpt(p, "-n")
	case "remote":
		return len(p.pos) == 0 || first == "show" || first == "get-url"
	case "config":
		return first == "get" || first == "list" || p.has("--get", "--get-all", "--get-regexp", "--get-urlmatch", "--list", "-l",
			"--get-color", "--get-colorbool", "--show-origin", "--show-scope") && !p.has("--add", "--unset", "--unset-all", "--replace-all", "--rename-section", "--remove-section", "-e", "--edit")
	case "stash":
		return first == "list" || first == "show"
	case "worktree":
		return first == "list"
	case "reflog":
		return len(p.pos) == 0 || first == "show" || first == "exists"
	case "notes":
		return len(p.pos) == 0 || first == "list" || first == "show"
	case "submodule":
		return len(p.pos) == 0 || first == "status" || first == "summary"
	case "sparse-checkout":
		return first == "list"
	case "symbolic-ref":
		return len(p.pos) <= 1 && !p.has("-d", "--delete")
	}
	return false
}

func hasPrefixOpt(p parsed, prefix string) bool {
	for _, o := range p.opts {
		if strings.HasPrefix(o, prefix) {
			return true
		}
	}
	return false
}

// gitRules are the per-subcommand rules: default branch, push, deletions,
// configuration and paths written outside the repository.
func (e *eval) gitRules(sub string, args []arg, t string, ours bool, cx cmdCtx) {
	deny := func(cond bool) {
		if cond && ours {
			e.hit(Deny, RuleDefaultBranch, t)
		}
	}
	undecidable := func(as ...arg) {
		for _, a := range as {
			if !a.lit {
				e.hit(Ask, RuleUndecidable, t)
			}
		}
	}
	switch sub {
	case "checkout", "switch":
		p := parseArgs(args, "-b -B -c -C --orphan --create --force-create --conflict")
		for _, v := range p.val("-b", "-B", "-c", "-C", "--orphan", "--create", "--force-create") {
			undecidable(v)
			deny(e.isDefaultRef(v.s))
		}
		creating := len(p.val("-b", "-B", "-c", "-C", "--orphan", "--create", "--force-create")) > 0
		if p.dashdash || creating || p.has("--detach") || (sub == "switch" && p.has("-d")) || len(p.pos) != 1 {
			return
		}
		undecidable(p.pos[0])
		deny(e.isDefaultRef(p.pos[0].s))
	case "rebase":
		p := parseArgs(args, "--onto -s --strategy -X --strategy-option -x --exec")
		for _, x := range p.val("-x", "--exec") {
			if x.lit {
				e.script(x.s, &shState{cwd: cx.st.cwd}, cx.depth+1)
			} else {
				e.hit(Ask, RuleUndecidable, t+" --exec")
			}
		}
		if len(p.pos) >= 2 {
			undecidable(p.pos[1])
			deny(e.isDefaultRef(p.pos[1].s))
		}
	case "fetch", "pull":
		p := parseArgs(args, "--depth --deepen --shallow-since --shallow-exclude -j --jobs --refmap --upload-pack -o --server-option --negotiation-tip --filter -s --strategy -X --strategy-option")
		if len(p.val("--upload-pack")) > 0 {
			e.hit(Ask, RuleUndecidable, t+" --upload-pack")
		}
		if len(p.pos) > 1 {
			for _, r := range p.pos[1:] {
				undecidable(r)
				if _, dst, ok := strings.Cut(r.s, ":"); ok {
					deny(e.isDefaultRef(dst))
				}
			}
		}
	case "push":
		e.gitPush(args, t, cx, ours)
	case "update-ref":
		p := parseArgs(args, "-m")
		if p.has("--stdin") {
			e.hit(Ask, RuleUndecidable, t+" --stdin")
			return
		}
		if len(p.pos) == 0 {
			return
		}
		undecidable(p.pos[0])
		deny(e.isDefaultRef(p.pos[0].s))
		if p.has("-d") {
			e.hit(Ask, RuleDelete, t+" -d")
		}
	case "symbolic-ref":
		p := parseArgs(args, "-m")
		if len(p.pos) >= 2 {
			undecidable(p.pos[1])
			deny(e.isDefaultRef(p.pos[1].s))
		}
		if p.has("-d", "--delete") {
			e.hit(Ask, RuleDelete, t+" -d")
		}
	case "branch":
		p := parseArgs(args, "-u --set-upstream-to --format --sort --contains --no-contains --merged --no-merged --points-at --column")
		if gitQuery(sub, args) {
			return
		}
		del := p.has("--delete") || p.short('d') || p.short('D')
		names := p.pos
		if !del && !p.has("--move", "--copy") && !p.short('m') && !p.short('M') && !p.short('c') && !p.short('C') && len(names) > 1 {
			names = names[:1] // git branch <new> <start-point>: only <new> is written
		}
		undecidable(names...)
		for _, a := range names {
			deny(e.isDefaultRef(a.s))
		}
		if del {
			e.hit(Ask, RuleDelete, "git branch -d")
		}
	case "tag":
		p := parseArgs(args, "-m -F -u --local-user --message --file")
		if p.has("-d", "--delete") {
			e.hit(Ask, RuleDelete, "git tag -d")
		}
	case "worktree":
		p := parseArgs(args, "-b -B --reason")
		first, _ := p.word(0)
		switch first {
		case "remove", "prune":
			e.hit(Ask, RuleDelete, "git worktree "+first)
		case "add":
			for _, v := range append(p.val("-b", "-B"), p.pos[1:]...) {
				undecidable(v)
				deny(e.isDefaultRef(v.s))
			}
			if len(p.pos) >= 2 {
				e.targets(t, p.pos[1:2], accWrite, cx)
			}
		case "move", "lock", "unlock", "repair":
			e.hit(Ask, RuleOutsideWrite, "git worktree "+first)
		}
	case "config", "remote":
		if !gitQuery(sub, args) {
			e.hit(Ask, RuleOutsideWrite, t) // shared .git/config or ~/.gitconfig
		}
	case "submodule":
		p := parseArgs(args, "")
		switch first, _ := p.word(0); first {
		case "add":
			e.hit(Ask, RuleDependency, "git submodule add")
		case "foreach":
			e.hit(Ask, RuleUndecidable, "git submodule foreach")
		}
	case "filter-branch", "filter-repo":
		e.hit(Ask, RuleUndecidable, t)
	case "bisect":
		p := parseArgs(args, "")
		if first, _ := p.word(0); first == "run" && len(p.pos) > 1 {
			e.argv(p.pos[1:], cx)
		}
	case "clone":
		p := parseArgs(args, "-b --branch -o --origin -c --config --depth --reference --separate-git-dir -u --upload-pack --template -j --jobs --filter")
		switch {
		case len(p.pos) >= 2:
			e.targets(t, p.pos[1:2], accWrite, cx)
		case len(p.pos) == 1 && p.pos[0].lit:
			name := strings.TrimSuffix(filepath.Base(strings.TrimRight(p.pos[0].s, "/")), ".git")
			e.targets(t, []arg{{s: name, lit: true}}, accWrite, cx)
		}
	case "init":
		p := parseArgs(args, "-b --initial-branch --template --separate-git-dir --object-format")
		target := []arg{{s: ".", lit: true}}
		if len(p.pos) > 0 {
			target = p.pos[:1]
		}
		e.targets(t, target, accWrite, cx)
	case "archive", "format-patch":
		p := parseArgs(args, "-o --output --output-directory --prefix --format")
		e.targets(t, p.val("-o", "--output", "--output-directory"), accWrite, cx)
	}
}

// remoteName is what git push accepts as the name of a configured remote:
// no URL scheme, no host:path, no leading "/", "." or "~".
var remoteName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/-]{0,63}$`)

func localRepo(s string) bool {
	return s == "." || s == ".." || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") ||
		strings.HasPrefix(s, "../") || strings.HasPrefix(s, "~") || strings.HasPrefix(s, "file://")
}

// gitPush grades git push.
//
// A plain workspace task has no task branch: every push is Deny. In a git
// workspace task an approved push is performed by PushProxy, which only
// pushes the task branch to the remote of the same name and never runs the
// executor's own command (design「代为推送和开 PR」). So:
//   - writing the remote's default branch (destination, + or --force onto
//     it, --delete of it, matching or wildcard refspecs, --all, --branches,
//     --mirror) is Deny, without a card;
//   - a repository given as a URL, a path or a variable cannot be proxied
//     and must not run as written: Deny;
//   - everything else is Ask, proxied, with the remote named in the
//     command ("origin" when none is written).
func (e *eval) gitPush(args []arg, t string, cx cmdCtx, ours bool) {
	if e.p.env.WorkspaceKind == WorkspacePlain {
		e.hit(Deny, RulePushPlain, t)
		return
	}
	p := parseArgs(args, "--repo -o --push-option --receive-pack --exec")
	repo, explicit, refs := arg{s: "origin", lit: true}, false, p.pos
	if len(p.pos) > 0 {
		repo, explicit, refs = p.pos[0], true, p.pos[1:]
	} else if v := p.val("--repo"); len(v) > 0 {
		repo, explicit = v[len(v)-1], true
	}
	switch {
	case !repo.lit:
		e.hit(Deny, RulePushTarget, t)
		return
	case localRepo(repo.s):
		e.localPush(repo.s, refs, p, t, cx, ours)
		e.hit(Deny, RulePushTarget, t)
		return
	case !remoteName.MatchString(repo.s) || strings.Contains(repo.s, ".."):
		e.hit(Deny, RulePushTarget, t)
		return
	}
	if p.has("--all", "--branches", "--mirror") {
		e.hit(Deny, RulePushDefault, t)
	}
	for _, r := range refs {
		// A refspec that is not a literal may name any branch, but PushProxy
		// ignores the command's refspecs, so it is proxied like the rest.
		if r.lit && e.writesDefault(r.s) {
			e.hit(Deny, RulePushDefault, t)
		}
	}
	e.proxyHit(ProxyPush, repo.s, explicit, t)
}

// localPush keeps the rule for pushing into a repository on disk: into the
// default branch of the task's repository (git push . x:main) is Deny.
func (e *eval) localPush(repo string, refs []arg, p parsed, t string, cx cmdCtx, ours bool) {
	if repo != "." {
		// Another repository on disk: only ours if it is the workspace or the copy.
		abs, ok := e.p.expand(strings.TrimPrefix(repo, "file://"), cx.st.cwd)
		l := locUnknown
		if ok {
			l = e.dirLoc(filepath.Clean(abs))
		}
		ours = l == locCopy || l == locWorkspace || l == locUnknown
	}
	if !ours {
		return
	}
	if p.has("--all", "--mirror", "--branches") {
		e.hit(Deny, RuleDefaultBranch, t)
	}
	for _, r := range refs {
		if r.lit && e.writesDefault(r.s) {
			e.hit(Deny, RuleDefaultBranch, t)
		}
	}
}

// writesDefault reports whether one push refspec can write the default
// branch: its destination ("x:main", "+x:main", ":main", "main") names it,
// it is the matching refspec ":", or its wildcard covers it.
func (e *eval) writesDefault(refspec string) bool {
	r := strings.TrimPrefix(refspec, "+")
	if r == ":" {
		return true // matching: every branch both sides have
	}
	src, dst, ok := strings.Cut(r, ":")
	if !ok || dst == "" {
		dst = src
	}
	if e.isDefaultRef(dst) {
		return true
	}
	before, after, wild := strings.Cut(dst, "*")
	if d := e.p.env.DefaultBranch; wild && d != "" {
		for _, full := range []string{d, "refs/heads/" + d, "heads/" + d} {
			if len(full) >= len(before)+len(after) &&
				strings.EqualFold(full[:len(before)], before) && strings.EqualFold(full[len(full)-len(after):], after) {
				return true
			}
		}
	}
	return false
}
