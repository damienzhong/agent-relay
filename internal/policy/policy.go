// Package policy grades the actions an executor wants to take on the owner's
// Mac. It is the single decision implementation shared by both executors: the
// input is an Action, the output is a Level, the stable ID of the rule that
// decided it, and a redacted target description that is safe for audit logs
// and cards (path categories and "program subcommand", never full command
// lines or file contents).
//
// The package does no I/O on its own besides resolving symbolic links of the
// paths it is asked about; the environment (home, workspace, the task's copy,
// ...) is always passed in through Env.
package policy

import (
	"errors"
	"fmt"
	"path/filepath"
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
	ProxyKind ProxyKind // with Proxy: push, or pr (push the task branch, then open a PR)
	// Remote is the remote named in the command ("origin" when none is
	// written), set with Proxy. It is a syntactically valid remote name;
	// PushProxy still has to check that the repository has it configured.
	Remote string
}

// ProxyKind is what PushProxy performs for an approved Proxy decision.
type ProxyKind string

const (
	ProxyPush ProxyKind = "push" // git push <remote> refs/heads/<task branch>:refs/heads/<task branch>
	ProxyPR   ProxyKind = "pr"   // the same push, then gh pr create --base <default branch>
)

// Stable rule IDs used in audit records. Do not rename.
const (
	RuleCredential    = "deny.credential"
	RuleAgentRelay    = "deny.agentrelay"
	RuleSandboxBypass = "deny.sandbox-bypass"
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
	// workspace task, which has no task branch.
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
)

var ruleTitles = map[string]string{
	RuleCredential:    "凭据位置",
	RuleAgentRelay:    "AgentRelay 自身",
	RuleSandboxBypass: "关闭沙箱或跳过审批",
	RuleDefaultBranch: "合并到默认分支",
	RuleWorkspace:     "改动工作目录",
	RulePushDefault:   "推送或改写默认分支",
	RulePushPlain:     "普通文件夹任务里的推送和 PR",
	RulePushTarget:    "推送目标不是远端名",
	RulePush:          "推送和 PR",
	RuleUpload:        "上传到网络服务",
	RuleDeploy:        "发布、部署、改服务器或集群",
	RuleDataWrite:     "写数据",
	RuleDelete:        "删除分支或数据",
	RuleDependency:    "新增依赖",
	RuleOutsideWrite:  "副本以外的写入",
	RuleUndecidable:   "无法判定",
	RulePrivilege:     "提升权限",
	RuleDefault:       "其余",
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
	// WorkspaceGit: the copy is a git worktree on the task branch
	// ar/<n>/<slug>; pushes and PRs are performed by PushProxy.
	WorkspaceGit WorkspaceKind = "git"
	// WorkspacePlain: the copy is copies/<n>/files/ and only PutBack
	// writes the workspace; there is no task branch to push.
	WorkspacePlain WorkspaceKind = "plain"
)

// Env is the machine and task context the policy grades against. All paths
// must be absolute; pass real (symlink-resolved) paths. Nothing is read from
// the process environment.
//
// The task's directories normally live in AppDataDir:
//
//	worktrees/<n>      Copy (git)
//	copies/<n>/files   Copy (plain)
//	copies/<n>/base    Base (plain)
//	inbox/<n>          Inbox
//	objects/<n>        Objects (git)
//	putbacks           PutBacks
//	cache              CacheDir
//
// Everything else in AppDataDir (database, sockets, KIRO_HOME, other tasks'
// copies, inboxes and object directories) is neither readable nor writable.
type Env struct {
	Home       string // the owner's home directory
	AppDataDir string // ~/Library/Application Support/AgentRelay
	AppBundle  string // the app's actual location (…/AgentRelay.app); writes are Deny
	TempDir    string // real path of $TMPDIR; writable
	CacheDir   string // AgentRelay's build and dependency cache (AppDataDir/cache); writable

	WorkspaceKind   WorkspaceKind // git or plain
	Workspace       string        // the task's own workspace; writes are Deny
	DefaultBranch   string        // its default branch, e.g. "main"; required for git
	OtherWorkspaces []string      // the other added workspaces; writes are Ask

	Copy     string // the task's copy; reads and writes are Allow
	Inbox    string // the task's inbox: reads are Allow, writes Deny
	Objects  string // git only: the task's object directory; reads and writes are Allow
	Base     string // plain only: the copy's baseline; no access
	PutBacks string // put-back backups; no access
}

// Policy grades actions. It is immutable and safe for concurrent use.
type Policy struct {
	env   Env
	roots roots
}

// New validates env and prepares the path roots.
func New(env Env) (*Policy, error) {
	need := map[string]string{
		"Home": env.Home, "AppDataDir": env.AppDataDir,
		"Workspace": env.Workspace, "Copy": env.Copy,
	}
	for name, p := range need {
		if p == "" || !filepath.IsAbs(p) {
			return nil, fmt.Errorf("policy: Env.%s must be an absolute path", name)
		}
	}
	for _, p := range []string{env.AppBundle, env.TempDir, env.CacheDir, env.Inbox, env.Objects, env.Base, env.PutBacks} {
		if p != "" && !filepath.IsAbs(p) {
			return nil, fmt.Errorf("policy: env path %q must be absolute", p)
		}
	}
	for _, p := range env.OtherWorkspaces {
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("policy: Env.OtherWorkspaces entry %q must be an absolute path", p)
		}
	}
	switch env.WorkspaceKind {
	case WorkspaceGit:
		if env.DefaultBranch == "" {
			return nil, errors.New("policy: Env.DefaultBranch is required for a git workspace")
		}
		if env.Base != "" {
			return nil, errors.New("policy: Env.Base only applies to a plain workspace")
		}
	case WorkspacePlain:
		if env.Objects != "" {
			return nil, errors.New("policy: Env.Objects only applies to a git workspace")
		}
	default:
		return nil, fmt.Errorf("policy: Env.WorkspaceKind %q must be %q or %q", env.WorkspaceKind, WorkspaceGit, WorkspacePlain)
	}
	if strings.ContainsAny(env.DefaultBranch, " \t\n:") {
		return nil, fmt.Errorf("policy: Env.DefaultBranch %q is not a branch name", env.DefaultBranch)
	}
	return &Policy{env: env, roots: newRoots(env)}, nil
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
