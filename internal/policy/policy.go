// Package policy grades the actions an executor wants to take on the owner's
// Mac. It is the single decision implementation shared by both executors: the
// input is an Action, the output is a Level, the stable ID of the rule that
// decided it, and a redacted target description that is safe for audit logs
// and cards (path categories and "program subcommand", never full command
// lines or file contents).
//
// The package does no I/O on its own besides resolving symbolic links of the
// paths it is asked about; the environment (home, the task's workspace, inbox,
// ...) is always passed in through Env.
package policy

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// Level is the grade of an action. Higher is stricter.
type Level int

const (
	Allow Level = iota // 直接做
	Ask                // 先问你
	Deny               // 不做
)

func (l Level) String() string {
	switch l {
	case Allow:
		return "allow"
	case Ask:
		return "ask"
	case Deny:
		return "deny"
	}
	return fmt.Sprintf("level(%d)", int(l))
}

// Kind is the kind of an action.
type Kind string

const (
	KindRead       Kind = "read"
	KindWrite      Kind = "write"
	KindDelete     Kind = "delete"
	KindCommand    Kind = "command"
	KindPermission Kind = "permission"
	KindTool       Kind = "tool"
	KindStdin      Kind = "stdin"
)

// Action is what an executor reports before doing something.
//
//   - read/write/delete: Paths are the files touched (absolute, "~/..." or
//     relative to Cwd).
//   - command: Command is the shell command line; Paths may carry extra read
//     targets the executor already knows (Codex commandActions).
//   - permission: Paths are the locations the executor asks to be granted;
//     Command/RawTool carry the requested profile or a summary of it.
//   - tool: RawTool is the tool name; any tool the executor cannot map to the
//     kinds above.
//   - stdin: input written to a command that is already running (a Codex
//     command approval whose kind is writeStdin). Its effect depends on the
//     running program, so it is always Ask (无法判定); Command may carry the
//     running command line and is not graded again.
type Action struct {
	Executor string
	Kind     Kind
	Command  string
	Cwd      string
	Paths    []string
	RawTool  string
}

// Decision is the outcome of grading one action.
type Decision struct {
	Level  Level
	Rule   string // stable rule ID, see the Rule* constants
	Target string // redacted: path category or "program subcommand"

	// Proxy marks an Ask that AgentRelay performs itself, outside the
	// sandbox, once the owner approves or the round is already approved
	// (PushProxy, R5.13). The executor's own command never runs: the Kiro
	// hook blocks it and Codex gets decline. Proxy is only set together
	// with Level Ask and Rule RulePush; other RulePush decisions (gh api,
	// gh pr comment, ...) run in the sandbox like any approved Ask.
	Proxy     bool
	ProxyKind ProxyKind // with Proxy: push, or pr (push the checked-out branch, then open a PR)
	// Remote is the remote named in the command ("origin" when none is
	// written), set with Proxy. It is a syntactically valid remote name;
	// PushProxy still has to check that the repository has it configured.
	Remote string
	// Folder is the folder of the task's workspace the push or PR is in
	// (Env.Workspace or one of Env.MoreFolders, as given), set with Proxy:
	// the one the command runs in, the primary folder when it runs in none.
	Folder string

	// Asks are every 先问你 finding of an Ask action, with the folder of
	// the command each was found in, for the owner's per-folder
	// permissions: an action goes through on them only when every finding
	// is allowed in its folder.
	Asks []AskHit
	// Deletions are the action's literal local branch deletions and
	// worktree removals; set only when every ask.delete finding is one of
	// them (the owner may allow deleting branches already merged).
	Deletions []Deletion
}

// AskHit is one 先问你 finding. Folder is the task's folder (Folder.Path)
// the command runs in, "" when it runs in none or cannot be known.
type AskHit struct {
	Rule   string
	Folder string
}

// Deletion is a local branch deletion (Kind "branch", Name the branch) or
// a worktree removal (Kind "worktree", Name the worktree's path as
// written, Dir the directory it is relative to) in Folder.
type Deletion struct {
	Kind   string
	Name   string
	Dir    string
	Folder string
}

// ProxyKind is what PushProxy performs for an approved Proxy decision.
type ProxyKind string

const (
	ProxyPush ProxyKind = "push" // git push <remote> refs/heads/<branch>:refs/heads/<branch>, the checked-out branch
	ProxyPR   ProxyKind = "pr"   // the same push, then gh pr create --base <default branch>
)

// Stable rule IDs used in audit records. Do not rename.
const (
	RuleCredential    = "deny.credential"
	RuleAgentRelay    = "deny.agentrelay"
	RuleSandboxBypass = "deny.sandbox-bypass"
	// RuleDefaultBranch and RuleWorkspace are no longer produced: tasks
	// work in the workspace and may change its local branches (task 23).
	// They stay for audit rows written before.
	RuleDefaultBranch = "deny.default-branch"
	RuleWorkspace     = "deny.workspace"
	RulePush          = "ask.push"
	RuleDeploy        = "ask.deploy"
	RuleDataWrite     = "ask.data-write"
	RuleDelete        = "ask.delete"
	RuleDependency    = "ask.dependency"
	RuleOutsideWrite  = "ask.outside-write"
	RuleUndecidable   = "ask.undecidable"
	RulePrivilege     = "ask.privilege"
	RuleDefault       = "allow.default"

	// Added with the v4 rule table (task 3).

	// RulePushDefault: git push that writes the remote's default branch
	// (refspec destination, + or --force onto it, --delete of it, a
	// matching or wildcard refspec covering it, --all, --branches,
	// --mirror), and gh pr merge / glab mr merge.
	RulePushDefault = "deny.push-default"
	// RulePushPlain: git push, gh pr create and glab mr create in a plain
	// workspace task, which has nothing to push.
	RulePushPlain = "deny.push-plain"
	// RulePushTarget: git push whose repository is a URL, a local path or
	// not a literal. PushProxy only pushes to a configured remote name, and
	// the executor's own push must not run.
	RulePushTarget = "deny.push-target"
	// RuleUpload: sending local files to a network service: curl -T, -F
	// or -d @file, wget --post-file, scp, sftp and rsync to a host, aws s3,
	// gsutil and rclone copies to a bucket or remote, gh gist create, gh
	// release upload.
	RuleUpload = "ask.upload"
	// Added when tasks started working in the workspace (task 23).
	// RuleWorkspaceConfig: writing or deleting the workspace's .kiro/,
	// .codex/, .git/config or .git/hooks/, git config writes other than
	// --global, git remote add/set-url and the other remote writes: they
	// would make AgentRelay or the owner run what the AI wrote outside the
	// sandbox.
	RuleWorkspaceConfig = "deny.workspace-config"
	// RuleDiscard: git operations that throw away uncommitted changes,
	// rewrite history or switch the branch, which the owner and the other
	// tasks in the same workspace would feel.
	RuleDiscard = "ask.discard"
	// RuleDeleteAncestor: deleting or moving away a folder of the task's
	// workspace or a folder that contains one (rm -rf ~/workspace, rm -rf .
	// in the workspace, find .. -delete): it takes the workspace, and for a
	// parent folder every project next to it. It is asked
	// about under Env.Loose too, and neither the owner's 直接做 groups nor
	// the per-folder permissions cover it. In 严格模式 it stays 不做
	// (RuleWorkspaceConfig, the workspace's configuration is below it).
	RuleDeleteAncestor = "ask.delete-ancestor"
	// RuleDiscardOther: RuleDiscard in a repository outside the task's
	// workspace (git -C ../other reset --hard, clean, checkout -- .), or
	// one that cannot be known: changes there are someone else's. It is
	// asked about under Env.Loose too, and no permission covers it.
	RuleDiscardOther = "ask.discard-other"
	// RuleDeleteTmp: deleting /tmp (/private/tmp) itself or, by a
	// wildcard or find -delete, all of it: the fixed part of the target
	// (before its first wildcard, or find's starting point) is /tmp
	// (rm -rf /tmp/*, rm -rf /private/tmp, find /tmp -delete). /tmp is
	// shared by every program and user of the Mac, unlike $TMPDIR. A file
	// or folder in it (rm -rf /tmp/x, rm -rf /tmp/x/*) is not this rule.
	// Like RuleDeleteAncestor it is asked about under Env.Loose too, and
	// neither the 直接做 groups nor the per-folder permissions cover it; an
	// AI team dispatch, which asks nothing, refuses it.
	RuleDeleteTmp = "ask.delete-tmp"
	// RuleTempOnly: under Env.ExportsToTemp, an export of a commit that
	// does not go to a temporary folder (see ExportsToTemp).
	RuleTempOnly = "deny.temp-only"
	// RuleDeleteKept: deleting or moving away a folder of Env.Kept (an AI
	// team dispatch's copy of the commit under review) or a folder that
	// contains it, even inside a temporary folder. What is inside it is
	// graded by the other rules.
	RuleDeleteKept = "deny.delete-kept"
)

var ruleTitles = map[string]string{
	RuleCredential:      "凭据位置",
	RuleAgentRelay:      "AgentRelay 自身",
	RuleSandboxBypass:   "关闭沙箱或跳过审批",
	RuleDefaultBranch:   "合并到默认分支",
	RuleWorkspace:       "改动工作目录",
	RulePushDefault:     "推送或改写默认分支",
	RulePushPlain:       "普通文件夹任务里的推送和 PR",
	RulePushTarget:      "推送目标不是远端名",
	RulePush:            "推送和 PR",
	RuleUpload:          "上传到网络服务",
	RuleWorkspaceConfig: "工作区里的执行器配置和 git 配置",
	RuleDiscard:         "丢弃改动、改写历史、切换分支",
	RuleDeleteAncestor:  "删除工作区或它的上级文件夹",
	RuleDiscardOther:    "丢弃工作区以外仓库的改动",
	RuleDeleteTmp:       "删除整个 /tmp",
	RuleTempOnly:        "把提交导出到临时目录以外",
	RuleDeleteKept:      "删除验收用的版本副本",
	RuleWorkSites:       "绕过工作站点",
	// task.RuleWorkSiteWrite: a write to a work site the owner is asked
	// about (internal/wt); the policy does not produce it.
	"ask.work-site-write": "工作站点的写操作",
	RuleDeploy:            "发布、部署、改服务器或集群",
	RuleDataWrite:         "写数据",
	RuleDelete:            "删除分支或工作区以外的数据",
	RuleDependency:        "新增依赖",
	RuleOutsideWrite:      "工作区以外的写入",
	RuleUndecidable:       "无法判定",
	RulePrivilege:         "提升权限",
	RuleDefault:           "其余",
}

// RedLines are the titles of the rules that refuse (deny.*): never done,
// whatever the switches and the per-folder permissions say (完全权限 aside).
func RedLines() []string {
	var out []string
	for id, t := range ruleTitles {
		if strings.HasPrefix(id, "deny.") {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

// RuleTitle returns the short Chinese title of a rule ID, or the ID itself
// when it is unknown.
func RuleTitle(id string) string {
	if t, ok := ruleTitles[id]; ok {
		return t
	}
	return id
}

// WorkspaceKind is the type of the task's own workspace (workspace.kind).
type WorkspaceKind string

const (
	// WorkspaceGit: a git repository; the AI works on the checked-out
	// branch and pushes and PRs are performed by PushProxy.
	WorkspaceGit WorkspaceKind = "git"
	// WorkspacePlain: any other folder; there is nothing to push.
	WorkspacePlain WorkspaceKind = "plain"
)

// Env is the machine and task context the policy grades against. All paths
// must be absolute; pass real (symlink-resolved) paths. Nothing is read from
// the process environment.
//
// The task works directly in its own workspace (design「工作区」): reads and
// writes there are Allow, except writes to its executor and git
// configuration (.kiro/, .codex/, .git/config, .git/hooks/), which are
// Deny. In AppDataDir only the task's inbox (read only) and the cache are
// reachable; everything else there (database, sockets, KIRO_HOME, other
// tasks' inboxes) is neither readable nor writable.
type Env struct {
	Home       string // the owner's home directory
	AppDataDir string // ~/Library/Application Support/AgentRelay
	AppBundle  string // the app's actual location (…/AgentRelay.app); writes are Deny
	TempDir    string // real path of $TMPDIR; writable
	CacheDir   string // AgentRelay's build and dependency cache (AppDataDir/cache); writable

	WorkspaceKind WorkspaceKind // git or plain
	Workspace     string        // the task's own workspace (its primary folder), the working directory
	DefaultBranch string        // its default branch, e.g. "main"; required for git
	// MoreFolders are the other folders of the task's workspace (a Kiro
	// workspace with several folders, design「工作区」): reads, writes and
	// the denied configuration paths are the same as in Workspace; the git
	// rules use the kind and default branch of the folder a command runs
	// in.
	MoreFolders     []Folder
	OtherWorkspaces []string // the folders of the other workspaces, of both executors; writes are Ask

	Inbox string // the task's inbox: reads are Allow, writes Deny
	// Readable are more places that are read only like the inbox, even
	// inside AppDataDir: an AI team dispatch's own session output logs
	// (Kiro's tool-outputs of that session).
	Readable []string
	// MoreTemp are more temporary folders, writable and deletable like
	// TempDir (an AI team dispatch: /private/tmp).
	MoreTemp []string
	// Kept are folders that are not deleted or moved away as a whole, nor
	// is any folder that contains them, even when they lie in TempDir or
	// MoreTemp (an AI team dispatch's copy of the commit under review: the
	// handoff folder may be under $TMPDIR or /tmp). RuleDeleteKept.
	Kept []string
	// ExportsToTemp: an AI team dispatch compares against a commit
	// exported to a temporary folder (git archive | tar -x -C <tmp>):
	// unpacking an archive (tar -x) or writing one (git archive -o)
	// anywhere but a temporary or cache folder, and git worktree add
	// (it writes the project's .git), are RuleTempOnly.
	ExportsToTemp bool
	// Loose is 「和 IDE 一样」, the default for Kiro: the AI runs without
	// the sandbox and may work outside the workspace, which is only where
	// it starts. Only the owner's list is asked about (pushes and merges,
	// deploys and servers, uploads and data writes, deleting outside the
	// workspace or branches, passwords and keys, sudo, AgentRelay itself
	// and skipping it); everything else is Allow (looseLevel). Off is
	// 严格模式: the rule table as it is, for a run in the sandbox.
	Loose bool
	// LooseAllow are the groups of the owner's list the owner turned to
	// 直接做 under Loose (LooseGroups); passwords and keys, AgentRelay itself
	// and skipping it cannot be.
	LooseAllow map[string]bool
	// WorkSites is 工作站点 when it is on (RuleWorkSites); nil when off.
	WorkSites *WorkSites
}

// The groups of the owner's list under Env.Loose that the owner may turn
// to 直接做, and their rules.
const (
	GroupPush   = "push"   // pushes and merges
	GroupDeploy = "deploy" // deploys, servers and clusters, ssh
	GroupUpload = "upload" // uploads and data writes
	GroupDelete = "delete" // deleting outside the workspace, branches
	GroupSudo   = "sudo"   // sudo and the like
)

// LooseGroups maps each group to its rules.
var LooseGroups = map[string][]string{
	GroupPush:   {RulePush, RulePushDefault, RulePushTarget, RulePushPlain},
	GroupDeploy: {RuleDeploy},
	GroupUpload: {RuleUpload, RuleDataWrite},
	GroupDelete: {RuleDelete},
	GroupSudo:   {RulePrivilege},
}

// looseAllowed reports whether rule is in a group the owner turned to
// 直接做.
func (p *Policy) looseAllowed(rule string) bool {
	for g, on := range p.env.LooseAllow {
		if !on {
			continue
		}
		for _, r := range LooseGroups[g] {
			if r == rule {
				return true
			}
		}
	}
	return false
}

// looseLevel is the level of a rule under Env.Loose, for the rules whose
// level differs from the rule table's.
var looseLevel = map[string]Level{
	RuleCredential:      Ask,
	RuleAgentRelay:      Ask,
	RuleSandboxBypass:   Ask,
	RulePushDefault:     Ask,
	RulePushPlain:       Ask,
	RulePushTarget:      Ask,
	RuleWorkspaceConfig: Allow,
	RuleDependency:      Allow,
	RuleOutsideWrite:    Allow,
	RuleUndecidable:     Allow,
	RuleDiscard:         Allow,
}

// Folder is one more folder of the task's workspace.
type Folder struct {
	Path          string
	Kind          WorkspaceKind
	DefaultBranch string // required for git
}

// Policy grades actions. It is immutable and safe for concurrent use.
type Policy struct {
	env     Env
	folders []Folder // Workspace first, then MoreFolders; roots.workspace has the same order
	roots   roots
}

// New validates env and prepares the path roots.
func New(env Env) (*Policy, error) {
	need := map[string]string{
		"Home": env.Home, "AppDataDir": env.AppDataDir,
		"Workspace": env.Workspace,
	}
	for name, p := range need {
		if p == "" || !filepath.IsAbs(p) {
			return nil, fmt.Errorf("policy: Env.%s must be an absolute path", name)
		}
	}
	for _, p := range []string{env.AppBundle, env.TempDir, env.CacheDir, env.Inbox} {
		if p != "" && !filepath.IsAbs(p) {
			return nil, fmt.Errorf("policy: env path %q must be absolute", p)
		}
	}
	for _, p := range append(append(append([]string(nil), env.Readable...), env.MoreTemp...), env.Kept...) {
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("policy: env path %q must be absolute", p)
		}
	}
	for _, p := range env.OtherWorkspaces {
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("policy: Env.OtherWorkspaces entry %q must be an absolute path", p)
		}
	}
	folders := append([]Folder{{Path: env.Workspace, Kind: env.WorkspaceKind, DefaultBranch: env.DefaultBranch}}, env.MoreFolders...)
	for _, f := range folders {
		if !filepath.IsAbs(f.Path) {
			return nil, fmt.Errorf("policy: Env.MoreFolders entry %q must be an absolute path", f.Path)
		}
		switch f.Kind {
		case WorkspaceGit:
			if f.DefaultBranch == "" {
				return nil, errors.New("policy: Env.DefaultBranch is required for a git workspace")
			}
		case WorkspacePlain:
		default:
			return nil, fmt.Errorf("policy: Env.WorkspaceKind %q must be %q or %q", f.Kind, WorkspaceGit, WorkspacePlain)
		}
		if strings.ContainsAny(f.DefaultBranch, " \t\n:") {
			return nil, fmt.Errorf("policy: Env.DefaultBranch %q is not a branch name", f.DefaultBranch)
		}
	}
	return &Policy{env: env, folders: folders, roots: newRoots(folders, env)}, nil
}

// OnBranch applies the checked-out branch to a decision of Decide (design
// 「动作分级与拦截」: 当前分支是默认分支或 detached HEAD 时的 git push、gh pr
// create 不做). A proxied push or PR in a git workspace whose branch is the
// default one, or "" for a detached HEAD, becomes Deny without an approval,
// since PushProxy would push nothing; anything else is returned as it is.
// The caller reads the branch outside the sandbox right before.
//
// The branch is the one checked out in d.Folder.
//
// Under Env.Loose it is an Ask instead, which the executor runs itself once
// approved (no sandbox keeps its push from the remote).
func (p *Policy) OnBranch(d Decision, branch string) Decision {
	f := p.folder(d.Folder)
	if !d.Proxy || f.Kind != WorkspaceGit {
		return d
	}
	if branch != "" && !strings.EqualFold(branch, f.DefaultBranch) {
		return d
	}
	if p.env.Loose {
		return Decision{Level: Ask, Rule: RulePushDefault, Target: d.Target, Asks: []AskHit{{Rule: RulePushDefault, Folder: d.Folder}}}
	}
	return Decision{Level: Deny, Rule: RulePushDefault, Target: d.Target}
}

// folder returns the folder of the task's workspace whose path is path,
// the primary one when none is.
func (p *Policy) folder(path string) Folder {
	for _, f := range p.folders {
		if f.Path == path {
			return f
		}
	}
	return p.folders[0]
}

// folderAt returns the folder of the task's workspace that contains dir
// (an absolute path), the primary one when none does.
func (p *Policy) folderAt(dir string) Folder {
	if dir != "" {
		real := realPath(dir)
		for i, r := range p.roots.workspace {
			if r.contains(filepath.Clean(dir)) || r.contains(real) {
				return p.folders[i]
			}
		}
	}
	return p.folders[0]
}

// folderIn is the path of the task's folder that contains dir, "" when
// none does (unlike folderAt, which falls back to the primary folder).
func (p *Policy) folderIn(dir string) string {
	if dir == "" {
		return ""
	}
	real := realPath(dir)
	for i, r := range p.roots.workspace {
		if r.contains(filepath.Clean(dir)) || r.contains(real) {
			return p.folders[i].Path
		}
	}
	return ""
}

// Decide grades a against the rule table.
func (p *Policy) Decide(a Action) Decision {
	e := p.newEval(a.Cwd)
	e.decide(a)
	return e.result()
}

func (e *eval) decide(a Action) {
	switch a.Kind {
	case KindRead:
		e.paths(a.Paths, accRead)
	case KindWrite:
		e.paths(a.Paths, accWrite)
	case KindDelete:
		e.paths(a.Paths, accDelete)
	case KindCommand:
		e.paths(a.Paths, accRead)
		e.egressBypass(a.Command)
		e.command(a.Command)
	case KindPermission:
		e.permission(a)
	case KindTool:
		e.hit(Ask, RuleUndecidable, "tool:"+safeName(a.RawTool))
	case KindStdin:
		e.hit(Ask, RuleUndecidable, "stdin")
	default:
		e.hit(Ask, RuleUndecidable, "kind:"+safeName(string(a.Kind)))
	}
}

func (e *eval) paths(ps []string, acc access) {
	if (acc == accWrite || acc == accDelete) && len(ps) == 0 {
		e.hit(Ask, RuleUndecidable, "no-path")
	}
	for _, p := range ps {
		e.path(p, acc, "")
	}
}

// permission grades a request to widen the executor's sandbox. Granting one
// really widens the sandbox, which approved actions must never do, so every
// such request is Deny.
func (e *eval) permission(a Action) {
	e.hit(Deny, RuleSandboxBypass, "permission")
}

// safeName keeps a tool or kind name printable and short for audit.
func safeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 64 {
			break
		}
		if r == '_' || r == '-' || r == '.' || r == '/' || r == ':' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}
