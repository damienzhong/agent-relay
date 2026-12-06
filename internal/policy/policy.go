// Package policy grades the actions an executor wants to take on the owner's
// Mac. It is the single decision implementation shared by both executors: the
// input is an Action, the output is a Level, the stable ID of the rule that
// decided it, and a redacted target description that is safe for audit logs
// and cards (path categories and "program subcommand", never full command
// lines or file contents).
//
// The package does no I/O on its own besides resolving symbolic links of the
// paths it is asked about; the environment (home, workspace, worktree, ...)
// is always passed in through Env.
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

// ParseLevel accepts "allow", "ask" and "deny".
func ParseLevel(s string) (Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "allow":
		return Allow, nil
	case "ask":
		return Ask, nil
	case "deny":
		return Deny, nil
	}
	return 0, fmt.Errorf("policy: unknown level %q (want allow, ask or deny)", s)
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
	Rule   string // stable rule ID, see the Rule* constants and local rules
	Target string // redacted: path category or "program subcommand"
}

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
)

var ruleTitles = map[string]string{
	RuleCredential:    "凭据位置",
	RuleAgentRelay:    "AgentRelay 自身",
	RuleSandboxBypass: "关闭沙箱或跳过审批",
	RuleDefaultBranch: "合并到默认分支",
	RuleWorkspace:     "改动工作目录",
	RulePush:          "推送和 PR",
	RuleDeploy:        "发布、部署、改服务器或集群",
	RuleDataWrite:     "写数据",
	RuleDelete:        "删除分支或数据",
	RuleDependency:    "新增依赖",
	RuleOutsideWrite:  "worktree 以外的写入",
	RuleUndecidable:   "无法判定",
	RulePrivilege:     "提升权限",
	RuleDefault:       "其余",
}

// RuleTitle returns the short Chinese title of a built-in rule ID, or the ID
// itself for local rules.
func RuleTitle(id string) string {
	if t, ok := ruleTitles[id]; ok {
		return t
	}
	return id
}

// Env is the machine and task context the policy grades against. All paths
// must be absolute. Nothing is read from the process environment.
type Env struct {
	Home          string   // the owner's home directory
	AppDataDir    string   // ~/Library/Application Support/AgentRelay
	AppBundle     string   // /Applications/AgentRelay.app
	Workspace     string   // real path of the owner's repository working directory
	DefaultBranch string   // e.g. "main"
	Worktree      string   // this task's worktree
	CacheDirs     []string // build and dependency caches (GOCACHE, GOMODCACHE, ~/.npm, ...)
	TempDir       string   // $TMPDIR
}

// Policy grades actions. It is immutable and safe for concurrent use.
type Policy struct {
	env   Env
	roots roots
	local []localRule
}

// New validates env and prepares the path roots.
func New(env Env) (*Policy, error) {
	need := map[string]string{
		"Home": env.Home, "AppDataDir": env.AppDataDir,
		"Workspace": env.Workspace, "Worktree": env.Worktree,
	}
	for name, p := range need {
		if p == "" || !filepath.IsAbs(p) {
			return nil, fmt.Errorf("policy: Env.%s must be an absolute path", name)
		}
	}
	for _, p := range append([]string{env.AppBundle, env.TempDir}, env.CacheDirs...) {
		if p != "" && !filepath.IsAbs(p) {
			return nil, fmt.Errorf("policy: env path %q must be absolute", p)
		}
	}
	if env.DefaultBranch == "" || strings.ContainsAny(env.DefaultBranch, " \t\n:") {
		return nil, errors.New("policy: Env.DefaultBranch is required")
	}
	return &Policy{env: env, roots: newRoots(env)}, nil
}

// Decide grades a, combining the default rules with any local rules
// (the stricter one wins).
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

// permission grades a request to widen the executor's sandbox. Such requests
// are never granted silently: at least Ask, and asking for full access is
// Deny.
func (e *eval) permission(a Action) {
	marker := strings.NewReplacer("-", "", "_", "", " ", "").Replace(strings.ToLower(a.Command + " " + a.RawTool))
	for _, m := range []string{"dangerfullaccess", "fullaccess", "disablesandbox", "nosandbox", "sandboxdisabled"} {
		if strings.Contains(marker, m) {
			e.hit(Deny, RuleSandboxBypass, "permission:full-access")
		}
	}
	for _, p := range a.Paths {
		if filepath.Clean(p) == "/" {
			e.hit(Deny, RuleSandboxBypass, "permission:full-access")
			continue
		}
		e.path(p, accGrant, "permission")
	}
	e.hit(Ask, RuleUndecidable, "permission")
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
