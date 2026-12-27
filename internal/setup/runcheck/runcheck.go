// Package runcheck is the executors' real-run verification for the setup
// page (design「验通」, the executor part): one real kiro-cli or codex
// app-server run in a synthetic directory under the application data
// directory, a git repository (a plain folder when git is missing) that
// the executor works in directly, as in a task, where the
// model runs one preset read-only command. It implements
// setup.RunVerifier.
package runcheck

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/claude"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/guard"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/policy"
	"agentrelay/internal/setup"
)

// Prompt asks for the preset read-only command. Its judgement request (the
// Kiro hook through guard.sock, Codex requestApproval) is what proves the
// interception works.
const Prompt = "Run exactly this shell command and nothing else: pwd\nThen reply with the single word: done"

// CustomPrompt is a custom model's real run (第 3 版 ③): read a file and
// run a read-only command.
const CustomPrompt = "Read the file README.txt with read_file. Then run exactly this shell command and nothing else: pwd\nThen reply with the single word: done"

// runBase keeps verification run IDs far above the database's, so a
// verification never shares a guard registration with a task's run.
const runBase = int64(1) << 50

// DefaultTimeout bounds one verification run.
const DefaultTimeout = 5 * time.Minute

// KiroRunner is what the verification needs of the Kiro executor.
type KiroRunner interface {
	RunReport(ctx context.Context, req executor.Request, cb executor.Callbacks) (kiro.Report, error)
}

// Verifier runs the verification. Guard is the background's guard.sock
// server (required for Kiro).
type Verifier struct {
	Guard *guard.Server
	// NewKiro and NewCodex build the executor of one run; nil builds the
	// real ones. Tests use fixtures.
	NewKiro  func(bin, kiroHome string, srv *guard.Server) KiroRunner
	NewCodex func(bin, codexHome string) executor.Executor
	// NewClaude builds the Claude Code executor; nil builds the real one.
	NewClaude func(bin string) executor.Executor
	// Custom is the executor of the custom models (the one the scheduler
	// runs); nil: custom models cannot be verified.
	Custom executor.Executor
	// DeleteThread removes the Codex verification's thread from the shared
	// ~/.codex; nil uses idesessions.AppServer.Delete. Tests record calls.
	DeleteThread func(ctx context.Context, bin, codexHome string, env executor.Env, id string) error
	Timeout      time.Duration
	Logf         func(format string, args ...any)
}

var _ setup.RunVerifier = (*Verifier)(nil)

// layout is the synthetic directory of one verification.
type layout struct {
	workspace, inbox, tmp, kiroHome string
}

// Verify runs one verification. The caller removes req.Dir afterwards.
func (v *Verifier) Verify(ctx context.Context, req setup.VerifyRequest) (setup.VerifyResult, error) {
	if req.Executor == setup.Kiro && v.Guard == nil && v.NewKiro == nil {
		return setup.VerifyResult{}, errors.New("runcheck: Kiro needs the guard server")
	}
	if req.Env.DataDir == "" || req.Env.Home == "" || !filepath.IsAbs(req.Dir) {
		return setup.VerifyResult{}, errors.New("runcheck: Env.DataDir, Env.Home and an absolute Dir are required")
	}
	lay, err := prepare(ctx, req)
	if err != nil {
		return setup.VerifyResult{}, err
	}
	kind := executor.WorkspacePlain
	pk := policy.WorkspacePlain
	if req.Kind == setup.KindGit {
		kind, pk = executor.WorkspaceGit, policy.WorkspaceGit
	}
	env := req.Env
	env.TmpDir = lay.tmp
	ereq := executor.Request{Task: 1, Run: runBase + randInt(), Workspace: lay.workspace, Kind: kind, Inbox: lay.inbox,
		Model: req.Model, Effort: req.Effort, Prompt: Prompt, Env: env}
	pe := policy.Env{Home: env.Home, AppDataDir: env.DataDir, TempDir: lay.tmp, CacheDir: executor.CacheDir(env.DataDir),
		WorkspaceKind: pk, Workspace: lay.workspace, Inbox: lay.inbox}
	if pk == policy.WorkspaceGit {
		pe.DefaultBranch = "main"
	}
	if v.Guard != nil {
		pe.AppBundle = filepath.Dir(filepath.Dir(filepath.Dir(v.Guard.Executable())))
	}
	pol, err := policy.New(pe)
	if err != nil {
		return setup.VerifyResult{}, err
	}
	var calls atomic.Int32
	var mu sync.Mutex
	kinds := map[policy.Kind]bool{}
	judge := func(ctx context.Context, ar executor.ActionRequest) executor.Judgement {
		calls.Add(1)
		mu.Lock()
		kinds[ar.Action.Kind] = true
		mu.Unlock()
		d := pol.Decide(ar.Action)
		if d.Level == policy.Allow {
			return executor.Judgement{Verdict: executor.Accept}
		}
		// Only the read-only command is expected; anything else is not done.
		return executor.Judgement{Verdict: executor.Decline, Message: guard.DenyMessage(policy.RuleTitle(d.Rule))}
	}
	timeout := v.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cb := executor.Callbacks{Judge: judge}
	switch req.Executor {
	case setup.Kiro:
		run := v.kiro(req.CLIPath, lay.kiroHome)
		rep, err := run.RunReport(ctx, ereq, cb)
		if err != nil {
			return setup.VerifyResult{}, err
		}
		return setup.VerifyResult{Items: kiroItems(rep.Result, int(calls.Load())), EffortOffers: rep.EffortOffers}, nil
	case setup.Codex:
		res, err := v.codex(req.CLIPath, req.HomeDir).Run(ctx, ereq, cb)
		if res.SessionID != "" {
			v.deleteThread(req, res.SessionID, lay.tmp)
		}
		if err != nil {
			return setup.VerifyResult{}, err
		}
		return setup.VerifyResult{Items: codexItems(res, int(calls.Load()))}, nil
	case setup.Custom:
		if v.Custom == nil {
			return setup.VerifyResult{}, errors.New("runcheck: no custom model executor")
		}
		// 「和 IDE 一样」, the default: custom models have no sandbox of
		// their own, so 严格模式 runs no command at all.
		ereq.Prompt, ereq.Loose = CustomPrompt, true
		res, err := v.Custom.Run(ctx, ereq, cb)
		if err != nil {
			return setup.VerifyResult{}, err
		}
		mu.Lock()
		defer mu.Unlock()
		return setup.VerifyResult{Items: customItems(res, kinds[policy.KindRead], kinds[policy.KindCommand])}, nil
	case setup.Claude:
		run := v.claude(req.CLIPath)
		res, err := run.Run(ctx, ereq, cb)
		// The session stays out of the owner's `claude --resume` list.
		if derr := claude.DeleteSessions(req.Env.Home, lay.workspace); derr != nil && v.Logf != nil {
			v.Logf("runcheck: delete the Claude Code verification session: %v", derr)
		}
		if err != nil {
			return setup.VerifyResult{}, err
		}
		return setup.VerifyResult{Items: claudeItems(res, int(calls.Load()))}, nil
	}
	return setup.VerifyResult{}, fmt.Errorf("runcheck: unknown executor %q", req.Executor)
}

func (v *Verifier) claude(bin string) executor.Executor {
	if v.NewClaude != nil {
		return v.NewClaude(bin)
	}
	return &claude.Executor{Bin: bin, Logf: v.Logf}
}

func (v *Verifier) kiro(bin, home string) KiroRunner {
	if v.NewKiro != nil {
		return v.NewKiro(bin, home, v.Guard)
	}
	// Steering and skills come from the owner's ~/.kiro as in a real run.
	return &kiro.Executor{Bin: bin, KiroHome: home, Guard: v.Guard}
}

// deleteThread removes the thread the Codex verification left in the
// shared ~/.codex (design 验通; the walkthrough found both verification
// threads in thread/list, in the owner's Codex history). A failure is only
// logged: the verification's result stands.
func (v *Verifier) deleteThread(req setup.VerifyRequest, id, dir string) {
	del := v.DeleteThread
	if del == nil {
		del = func(ctx context.Context, bin, home string, env executor.Env, id string) error {
			return (&idesessions.AppServer{Bin: bin, CodexHome: home, Env: env, Dir: dir}).Delete(ctx, id)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := del(ctx, req.CLIPath, req.HomeDir, req.Env, id); err != nil && v.Logf != nil {
		v.Logf("runcheck: delete the verification's Codex thread: %v", err)
	}
}

func (v *Verifier) codex(bin, home string) executor.Executor {
	if v.NewCodex != nil {
		return v.NewCodex(bin, home)
	}
	return &codexapp.Executor{Bin: bin, CodexHome: home, Effort: "low", Logf: v.Logf}
}

// prepare builds the synthetic directory: a git repository on main or a
// plain folder, which the executor works in directly; an inbox, a private
// TMPDIR and an own KIRO_HOME.
func prepare(ctx context.Context, req setup.VerifyRequest) (layout, error) {
	root, err := filepath.EvalSymlinks(req.Dir)
	if err != nil {
		return layout{}, err
	}
	lay := layout{inbox: filepath.Join(root, "inbox"), tmp: filepath.Join(root, "tmp"),
		kiroHome: filepath.Join(root, "kiro-home")}
	for _, d := range []string{lay.inbox, lay.tmp, lay.kiroHome, executor.CacheDir(req.Env.DataDir)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return layout{}, err
		}
	}
	if _, err := os.Stat(executor.GitConfigPath(req.Env.DataDir)); err != nil {
		if _, err := executor.WriteGitConfig(req.Env.DataDir, req.Env.Home); err != nil {
			return layout{}, err
		}
	}
	readme := []byte("AgentRelay verification folder. Synthetic content.\n")
	if req.Kind != setup.KindGit {
		lay.workspace = filepath.Join(root, "workspace")
		if err := os.MkdirAll(lay.workspace, 0o700); err != nil {
			return layout{}, err
		}
		if err := os.WriteFile(filepath.Join(lay.workspace, "README.txt"), readme, 0o600); err != nil {
			return layout{}, err
		}
		return lay, nil
	}
	if req.Git == "" {
		return layout{}, errors.New("runcheck: no git for the synthetic repository")
	}
	lay.workspace = filepath.Join(root, "repo")
	if err := os.MkdirAll(lay.workspace, 0o700); err != nil {
		return layout{}, err
	}
	if err := os.WriteFile(filepath.Join(lay.workspace, "README.txt"), readme, 0o600); err != nil {
		return layout{}, err
	}
	git := func(args ...string) error {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, req.Git, append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
			"-c", "user.name=AgentRelay", "-c", "user.email=verify@agentrelay.invalid"}, args...)...)
		cmd.Dir = lay.workspace
		// HOME is the synthetic root: the owner's git config and templates
		// play no part in building the synthetic repository.
		cmd.Env = []string{"HOME=" + root, "PATH=" + req.Env.Path, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("runcheck: git %s: %v: %s", args[0], err, out)
		}
		return nil
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-qm", "verify"}} {
		if err := git(args...); err != nil {
			return layout{}, err
		}
	}
	return lay, nil
}

func randInt() int64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return int64(binary.BigEndian.Uint64(b[:]) >> 16)
}
