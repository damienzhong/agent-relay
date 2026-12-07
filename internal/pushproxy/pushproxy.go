// Package pushproxy pushes the workspace's checked-out branch and opens a
// pull request on the AI's behalf, outside the sandbox, once the owner has
// approved (R5.13, design「代为推送和开 PR」). The AI's own command never
// runs.
//
// It reads HEAD when it runs, right after the approval, and pushes only
// refs/heads/<that branch> to the remote branch of the same name, never
// the default branch or a detached HEAD, never with --force, never tags,
// and only to a remote configured in the repository. git is called through
// internal/gitrepo (GIT_DIR from the database, -c core.fsmonitor=false
// -c core.hooksPath=/dev/null), except that the system config is read: the
// osxkeychain credential helper is configured there (task 1, P16).
package pushproxy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"agentrelay/internal/gitrepo"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// DefaultTimeout bounds one execution: push and PR. The Kiro
// guard hook waits at most 130 seconds for it (design「Kiro 执行器」).
const DefaultTimeout = 120 * time.Second

// Codes in Result.Code and, for failures, in proxy_action.result. They are
// stable and carry no remote address.
const (
	CodeUnsafePath     = "unsafe_path"           // the workspace's .git is a symbolic link or a file
	CodeNotConfigured  = "remote_not_configured" // no remote of that name in the repository
	CodeNonFastForward = "non_fast_forward"      // the remote branch has commits the local branch lacks
	CodeRemoteRejected = "remote_rejected"       // the remote refused the update (hook, protection)
	CodeRejected       = "rejected"              // git refused the update for another reason
	CodeTimeout        = "timeout"               // stopped (deadline or cancel) before git reported; the outcome is unknown
	CodePushFailed     = "push_failed"           // git push failed before any ref was updated
	CodePRFailed       = "pr_failed"             // pushed, but gh pr create failed
	CodeError          = "error"                 // AgentRelay could not run a step
	CodeDefaultBranch  = "default_branch"        // the workspace has the default branch checked out
	CodeDetached       = "detached_head"         // the workspace is on no branch
)

// ErrNotGranted means the approval is not the current grant of a round
// still in progress (a replayed round lost its grant, or the round ended).
// Nothing ran and nothing was recorded.
var ErrNotGranted = errors.New("pushproxy: approval is not the round's current grant")

// Recorder keeps proxy_action and writes the proxy_executed audit;
// *task.Store implements it.
type Recorder interface {
	StartProxy(ctx context.Context, in task.ProxyInput) (int64, error)
	FinishProxy(ctx context.Context, proxyID int64, succeeded bool, result string) error
}

// Proxy runs approved pushes and pull requests. One is built at startup.
type Proxy struct {
	Store Recorder
	// GH is the gh executable. Empty looks up "gh" in Request.PATH.
	GH string
	// Timeout bounds one Run once proxy_action is recorded; 0 is
	// DefaultTimeout.
	Timeout time.Duration
}

// Request is one approved push or pull request.
type Request struct {
	// ApprovalID is the round's current grant (round.grant_approval_id):
	// the approval just given, or the one that approved the round before.
	ApprovalID int64
	Kind       policy.ProxyKind // Decision.ProxyKind
	Remote     string           // Decision.Remote; empty is origin
	// Repo is the task's git workspace, from the database; Repo.Git is the
	// git executable.
	Repo gitrepo.Repo
	// Number is the task's number, the PR title when the command has none.
	Number int64
	// DefaultBranch is workspace.default_branch: the PR base, and the
	// branch never pushed.
	DefaultBranch string
	// Command is the AI's command (Action.Command). Only the literal title
	// and body of a gh pr create or glab mr create in it are used.
	Command string
	// Conclusion is the PR body when the command has none: what the AI
	// reported in this round so far.
	Conclusion string
	// PATH is the workspace's recorded PATH; gh is looked up there and runs
	// with it.
	PATH string

	branch    string // read from HEAD by Run
	branchErr error
}

// Result is the outcome of a Run, for the AI and the task card.
type Result struct {
	// OK: the branch is on the remote and, for a PR, the PR was opened or
	// the designed fallback applies (no gh, gh not logged in, not GitHub).
	OK     bool
	Pushed bool   // the remote branch has the local branch's commit
	Remote string // remote name, never its address
	Branch string // the checked-out branch, on the remote under the same name
	PRURL  string // the pull request gh opened
	WebURL string // where to open the pull request on the web when gh did not
	Code   string // one of the Code constants when something went wrong, else ""
	// Message is the redacted outcome in plain words: the <结果> in
	// "AgentRelay 已代为执行：<结果>" (Kiro guard, Kiro continue prompt,
	// Codex turn/steer) and on the task card.
	Message string
}

// recorded is proxy_action.result: the PR or web link on success, the code
// on failure.
func (r Result) recorded() string {
	switch {
	case !r.OK:
		return r.Code
	case r.PRURL != "":
		return r.PRURL
	}
	return r.WebURL
}

// Run performs an approved push or PR once. It records a running
// proxy_action first (task.Store.StartProxy accepts only the round's
// current grant, so a restart cannot replay it), runs within the timeout,
// then records the outcome, which also writes the proxy_executed audit.
// A failure is reported in the Result, never retried. The error is
// ErrNotGranted or a database error when nothing ran, or a failure to
// record the outcome after the Result was produced (the proxy_action stays
// running and becomes unknown at the next restart).
func (p *Proxy) Run(ctx context.Context, req Request) (Result, error) {
	remote := req.Remote
	if remote == "" {
		remote = "origin"
	}
	switch req.Kind {
	case policy.ProxyPush:
	case policy.ProxyPR:
		if req.DefaultBranch == "" {
			return Result{}, errors.New("pushproxy: a pull request needs the default branch")
		}
	default:
		return Result{}, fmt.Errorf("pushproxy: unknown kind %q", req.Kind)
	}
	req.branch, req.branchErr = req.Repo.CurrentBranch(ctx)
	id, err := p.Store.StartProxy(ctx, task.ProxyInput{ApprovalID: req.ApprovalID, Kind: string(req.Kind), Remote: remote, Branch: req.branch})
	if errors.Is(err, task.ErrConflict) {
		return Result{}, ErrNotGranted
	}
	if err != nil {
		return Result{}, err
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	res := p.execute(runCtx, req, remote, timeout)
	cancel()
	if err := p.Store.FinishProxy(context.WithoutCancel(ctx), id, res.OK, res.recorded()); err != nil {
		return res, fmt.Errorf("pushproxy: record the outcome of proxy action %d: %w", id, err)
	}
	return res, nil
}

func (p *Proxy) execute(ctx context.Context, req Request, remote string, timeout time.Duration) Result {
	branch, r := req.branch, req.Repo
	res := Result{Remote: remote, Branch: branch}
	fail := func(code, msg string) Result {
		res.Code, res.Message = code, msg
		return res
	}
	// Only the checked-out branch, and never the default one (design「代为
	// 推送和开 PR」; Policy already refuses these, this is the last check).
	switch {
	case errors.Is(req.branchErr, gitrepo.ErrUnsafe):
		return fail(CodeUnsafePath, "没有推送：工作区的 .git 不是普通目录（符号链接或文件），AgentRelay 不在这里执行 git")
	case req.branchErr != nil:
		return fail(CodeError, "没有推送：读不到工作区当前的分支（"+redact(req.branchErr.Error())+"）")
	case branch == "":
		return fail(CodeDetached, "没有推送：工作区现在不在任何分支上（detached HEAD）")
	case strings.EqualFold(branch, req.DefaultBranch):
		return fail(CodeDefaultBranch, fmt.Sprintf("没有推送：工作区当前是默认分支 %s，不代为推送默认分支", branch))
	}
	remotes, err := remoteNames(ctx, r)
	if err != nil {
		return fail(CodeError, "没有推送：读不到仓库配置的远端（"+redact(err.Error())+"）")
	}
	if !remotes[remote] {
		return fail(CodeNotConfigured, fmt.Sprintf("没有推送：仓库里没有名为 %s 的远端", redact(remote)))
	}
	out := push(ctx, r, remote, branch)
	switch out.code {
	case "":
	case CodeTimeout:
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fail(CodeTimeout, "推送被中止，结果不明，回到电脑看一下")
		}
		return fail(CodeTimeout, fmt.Sprintf("推送超过 %d 秒没有完成，已中止，结果不明，回到电脑看一下", int(timeout.Seconds())))
	default:
		return fail(out.code, out.message)
	}
	res.Pushed = true
	pushed := fmt.Sprintf("已把 %s 推到 %s 的同名分支", branch, remote)
	if out.upToDate {
		pushed = fmt.Sprintf("%s 的 %s 已经是最新，没有要推的提交", remote, branch)
	}
	if req.Kind == policy.ProxyPush {
		res.OK, res.Message = true, pushed
		return res
	}
	return p.openPR(ctx, req, res, pushed, out.remoteLink)
}
