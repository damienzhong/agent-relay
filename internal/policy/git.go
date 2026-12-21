package policy

import (
	"path/filepath"
	"regexp"
	"strings"
)

// gitLoc is where a git command operates, from least to most sensitive.
type gitLoc int

const (
	locWorkspace gitLoc = iota // the task's own workspace
	locScratch                 // tmp or cache: some throwaway repository
	locOther                   // any other directory
	locUnknown                 // cannot be known statically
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
// may have no default branch. It only matters for pushes: the AI may change
// the workspace's local branches, the default one included.
func (e *eval) isDefaultRef(s string) bool {
	d := e.fold.DefaultBranch
	if d == "" {
		return false
	}
	s = strings.TrimPrefix(s, "+")
	return strings.EqualFold(s, d) || strings.EqualFold(s, "refs/heads/"+d) || strings.EqualFold(s, "heads/"+d)
}

func (e *eval) git(_ string, rest []arg, cx cmdCtx) {
	globals, sub, args := gitSplit(rest)
	dir, loc := e.gitLocation(globals, cx)
	e.fold = e.p.folderAt(dir)
	e.cmdCwd = dir
	if loc != locWorkspace || gitRedirected(globals, cx) {
		e.cmdCwd = "" // another repository than the directory says, or an unknown or outside one
	}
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
		if e.fold.Kind == WorkspacePlain {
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
	elsewhere, scratch := e.gitElsewhere, e.gitScratch
	e.gitElsewhere, e.gitScratch = loc == locOther || loc == locUnknown, loc == locScratch
	e.gitRules(sub, args, t, gx)
	e.gitElsewhere, e.gitScratch = elsewhere, scratch
	if !gitMutating[sub] || gitQuery(sub, args) {
		return
	}
	switch loc {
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
	case clsWorkspace, clsWorkspaceConfig:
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

// gitRules are the per-subcommand rules: discarding changes, rewriting
// history and switching branches (Ask), deletions, the repository's own
// configuration (Deny), pushes and paths written outside the repository.
func (e *eval) gitRules(sub string, args []arg, t string, cx cmdCtx) {
	elsewhere := e.gitElsewhere
	discard := func(target string) {
		if elsewhere {
			e.hit(Ask, RuleDiscardOther, target)
		} else {
			e.hit(Ask, RuleDiscard, target)
		}
	}
	switch sub {
	case "checkout":
		// git checkout <branch>, -b, --detach, -- <paths>, . : each one
		// switches the branch or overwrites the working tree.
		if len(args) > 0 {
			discard(t)
		}
	case "switch":
		discard(t)
	case "restore":
		p := parseArgs(args, "-s --source --conflict")
		if !(p.has("--staged") || p.short('S')) || p.has("--worktree") || p.short('W') {
			discard(t)
		}
	case "reset":
		p := parseArgs(args, "")
		if p.has("--hard", "--keep", "--merge") {
			discard(t + " --hard")
		}
	case "clean":
		p := parseArgs(args, "-e --exclude")
		if !p.has("--dry-run") && !p.short('n') {
			discard(t)
		}
	case "stash":
		if !gitQuery(sub, args) {
			discard(t)
		}
	case "commit":
		if parseArgs(args, "-m --message -F --file -C -c --reuse-message --reedit-message --fixup --squash --author --date -t --template --cleanup").has("--amend") {
			discard(t + " --amend")
		}
	case "rebase":
		p := parseArgs(args, "--onto -s --strategy -X --strategy-option -x --exec")
		for _, x := range p.val("-x", "--exec") {
			if x.lit {
				e.script(x.s, &shState{cwd: cx.st.cwd}, cx.depth+1)
			} else {
				e.hit(Ask, RuleUndecidable, t+" --exec")
			}
		}
		discard(t)
	case "symbolic-ref":
		p := parseArgs(args, "-m")
		if p.has("-d", "--delete") {
			e.hit(Ask, RuleDelete, t+" -d")
		} else if !gitQuery(sub, args) {
			discard(t) // HEAD onto another branch
		}
	case "fetch", "pull":
		p := parseArgs(args, "--depth --deepen --shallow-since --shallow-exclude -j --jobs --refmap --upload-pack -o --server-option --negotiation-tip --filter -s --strategy -X --strategy-option")
		if len(p.val("--upload-pack")) > 0 {
			e.hit(Ask, RuleUndecidable, t+" --upload-pack")
		}
	case "push":
		e.gitPush(args, t)
	case "update-ref":
		p := parseArgs(args, "-m")
		if p.has("--stdin") {
			e.hit(Ask, RuleUndecidable, t+" --stdin")
			return
		}
		if p.has("-d") {
			e.hit(Ask, RuleDelete, t+" -d")
		}
	case "branch":
		p := parseArgs(args, "-u --set-upstream-to --format --sort --contains --no-contains --merged --no-merged --points-at --column")
		if !gitQuery(sub, args) && (p.has("--delete") || p.short('d') || p.short('D')) {
			e.branchDelete(p, cx)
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
		case "remove":
			e.worktreeRemove(p, cx)
		case "prune":
			e.hit(Ask, RuleDelete, "git worktree "+first)
		case "add":
			if len(p.pos) >= 2 {
				e.targets(t, p.pos[1:2], accWrite, cx)
			}
			// It writes the repository's .git: only a scratch repository's
			// (in a temporary or cache folder) may be.
			if e.p.env.ExportsToTemp && !e.gitScratch {
				e.hit(Deny, RuleTempOnly, "git worktree add")
			}
		case "move", "lock", "unlock", "repair":
			e.hit(Ask, RuleOutsideWrite, "git worktree "+first)
		}
	case "config":
		if gitQuery(sub, args) {
			return
		}
		p := parseArgs(args, "-f --file --blob --type --default --comment")
		switch {
		case p.has("--global", "--system"):
			e.hit(Ask, RuleOutsideWrite, t+" --global") // GIT_CONFIG_GLOBAL or /etc, outside the workspace
		case len(p.val("-f", "--file")) > 0:
			e.targets(t, p.val("-f", "--file"), accWrite, cx)
		default:
			e.hit(Deny, RuleWorkspaceConfig, t) // .git/config
		}
	case "remote":
		if !gitQuery(sub, args) {
			e.hit(Deny, RuleWorkspaceConfig, t) // .git/config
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
		if sub == "archive" {
			e.exportTargets(t, p.val("-o", "--output"), cx)
		}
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
// A plain workspace task has nothing to push: every push is Deny. In a git
// workspace task an approved push is performed by PushProxy, which only
// pushes the branch checked out in the workspace to the remote branch of
// the same name and never runs the executor's own command (design「代为推送
// 和开 PR」). So:
//   - writing the remote's default branch (destination, + or --force onto
//     it, --delete of it, matching or wildcard refspecs, --all, --branches,
//     --mirror) is Deny, without a card;
//   - a repository given as a URL, a path or a variable cannot be proxied
//     and must not run as written: Deny;
//   - everything else is Ask, proxied, with the remote named in the
//     command ("origin" when none is written).
func (e *eval) gitPush(args []arg, t string) {
	if e.fold.Kind == WorkspacePlain {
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
	if d := e.fold.DefaultBranch; wild && d != "" {
		for _, full := range []string{d, "refs/heads/" + d, "heads/" + d} {
			if len(full) >= len(before)+len(after) &&
				strings.EqualFold(full[:len(before)], before) && strings.EqualFold(full[len(full)-len(after):], after) {
				return true
			}
		}
	}
	return false
}

// branchDelete grades git branch -d/-D. Literal local branch names are
// recorded as deletions the owner may allow when merged; remote-tracking
// branches (-r) and names that are not literal are plain ask.delete.
func (e *eval) branchDelete(p parsed, cx cmdCtx) {
	var dels []Deletion
	ok := !p.has("-r", "--remotes", "-a", "--all") && !p.short('r') && !p.short('a') && len(p.pos) > 0
	for _, a := range p.pos {
		if !a.lit || a.s == "" || strings.HasPrefix(a.s, "-") || strings.ContainsAny(a.s, "*?[") {
			ok = false
			break
		}
		dels = append(dels, Deletion{Kind: "branch", Name: a.s, Folder: e.p.folderIn(e.cmdCwd)})
	}
	if !ok || e.cmdCwd == "" {
		e.hit(Ask, RuleDelete, "git branch -d")
		return
	}
	e.deleteHit("git branch -d", dels)
}

// worktreeRemove grades git worktree remove: without --force (which drops
// uncommitted changes) and with a literal path it is a deletion the owner
// may allow when the worktree's branch is merged.
func (e *eval) worktreeRemove(p parsed, cx cmdCtx) {
	w, _ := p.word(1)
	if p.has("-f", "--force") || p.short('f') || len(p.pos) != 2 || !p.pos[1].lit || w == "" || e.cmdCwd == "" {
		e.hit(Ask, RuleDelete, "git worktree remove")
		return
	}
	e.deleteHit("git worktree remove", []Deletion{{Kind: "worktree", Name: w, Dir: cx.st.cwd, Folder: e.p.folderIn(e.cmdCwd)}})
}

// gitRedirected reports whether git is pointed at a repository or work
// tree other than its directory (--git-dir, --work-tree, GIT_DIR, ...).
func gitRedirected(globals []arg, cx cmdCtx) bool {
	for _, g := range globals {
		if g.s == "--git-dir" || g.s == "--work-tree" || strings.HasPrefix(g.s, "--git-dir=") || strings.HasPrefix(g.s, "--work-tree=") {
			return true
		}
	}
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE"} {
		if _, ok := cx.env[k]; ok {
			return true
		}
	}
	return false
}
