// Package runcheck is the executors' real-run verification for the setup
// page (design「验通」, the executor part): one real kiro-cli or codex
// app-server run in a synthetic directory under the application data
// directory, a git repository with a worktree or a plain folder, where the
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
	"sync/atomic"
	"time"

	"agentrelay/internal/executor"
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
	NewKiro  func(bin, kiroHome string, srv *guard.Server, repoGitDir string) KiroRunner
	NewCodex func(bin, codexHome, repoGitDir string) executor.Executor
	// DeleteThread removes the Codex verification's thread from the shared
	// ~/.codex; nil uses idesessions.AppServer.Delete. Tests record calls.
	DeleteThread func(ctx context.Context, bin, codexHome string, env executor.Env, id string) error
	Timeout      time.Duration
	Logf         func(format string, args ...any)
}

var _ setup.RunVerifier = (*Verifier)(nil)

// layout is the synthetic directory of one verification.
type layout struct {
	repo, workspace, copy, objects, inbox, tmp, kiroHome string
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
	env.ObjectDir = lay.objects
	ereq := executor.Request{Task: 1, Run: runBase + randInt(), CopyPath: lay.copy, Kind: kind, Inbox: lay.inbox,
		Model: req.Model, Effort: req.Effort, Prompt: Prompt, Env: env}
	pe := policy.Env{Home: env.Home, AppDataDir: env.DataDir, TempDir: lay.tmp, CacheDir: executor.CacheDir(env.DataDir),
		WorkspaceKind: pk, Workspace: lay.workspace, Copy: lay.copy, Inbox: lay.inbox, Objects: lay.objects}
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
	judge := func(ctx context.Context, ar executor.ActionRequest) executor.Judgement {
		calls.Add(1)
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
	gitDir := ""
	if lay.repo != "" {
		gitDir = filepath.Join(lay.repo, ".git")
	}
	switch req.Executor {
	case setup.Kiro:
		run := v.kiro(req.CLIPath, lay.kiroHome, gitDir)
		rep, err := run.RunReport(ctx, ereq, cb)
		if err != nil {
			return setup.VerifyResult{}, err
		}
		return setup.VerifyResult{Items: kiroItems(rep.Result, int(calls.Load())), EffortOffers: rep.EffortOffers}, nil
	case setup.Codex:
		res, err := v.codex(req.CLIPath, req.HomeDir, gitDir).Run(ctx, ereq, cb)
		if res.SessionID != "" {
			v.deleteThread(req, res.SessionID, lay.tmp)
		}
		if err != nil {
			return setup.VerifyResult{}, err
		}
		return setup.VerifyResult{Items: codexItems(res, int(calls.Load()))}, nil
	}
	return setup.VerifyResult{}, fmt.Errorf("runcheck: unknown executor %q", req.Executor)
}

func (v *Verifier) kiro(bin, home, gitDir string) KiroRunner {
	if v.NewKiro != nil {
		return v.NewKiro(bin, home, v.Guard, gitDir)
	}
	// Steering and skills come from the owner's ~/.kiro as in a real run.
	return &kiro.Executor{Bin: bin, KiroHome: home, Guard: v.Guard,
		RepoGitDir: func(int64) (string, error) { return gitDir, nil }}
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

func (v *Verifier) codex(bin, home, gitDir string) executor.Executor {
	if v.NewCodex != nil {
		return v.NewCodex(bin, home, gitDir)
	}
	return &codexapp.Executor{Bin: bin, CodexHome: home, Effort: "low", Logf: v.Logf,
		GitDir: func(executor.Request) (string, error) { return gitDir, nil },
		// The synthetic copy has no .codex/ and neither has its baseline.
		CheckCodexDir: func(context.Context, executor.Request) error { return nil }}
}

// prepare builds the synthetic directory: a git repository on main with a
// task worktree on ar/1/verify and the task's object directory, or a plain
// folder; an inbox, a private TMPDIR and an own KIRO_HOME.
func prepare(ctx context.Context, req setup.VerifyRequest) (layout, error) {
	root, err := filepath.EvalSymlinks(req.Dir)
	if err != nil {
		return layout{}, err
	}
	lay := layout{copy: filepath.Join(root, "copy"), inbox: filepath.Join(root, "inbox"), tmp: filepath.Join(root, "tmp"),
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
		for _, d := range []string{lay.workspace, lay.copy} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				return layout{}, err
			}
			if err := os.WriteFile(filepath.Join(d, "README.txt"), readme, 0o600); err != nil {
				return layout{}, err
			}
		}
		return lay, nil
	}
	if req.Git == "" {
		return layout{}, errors.New("runcheck: no git for the synthetic repository")
	}
	lay.repo, lay.workspace = filepath.Join(root, "repo"), filepath.Join(root, "repo")
	lay.objects = filepath.Join(root, "objects")
	if err := os.MkdirAll(lay.repo, 0o700); err != nil {
		return layout{}, err
	}
	if err := os.WriteFile(filepath.Join(lay.repo, "README.txt"), readme, 0o600); err != nil {
		return layout{}, err
	}
	git := func(args ...string) error {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, req.Git, append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
			"-c", "user.name=AgentRelay", "-c", "user.email=verify@agentrelay.invalid"}, args...)...)
		cmd.Dir = lay.repo
		// HOME is the synthetic root: the owner's git config and templates
		// play no part in building the synthetic repository.
		cmd.Env = []string{"HOME=" + root, "PATH=" + req.Env.Path, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("runcheck: git %s: %v: %s", args[0], err, out)
		}
		return nil
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-qm", "verify"},
		{"worktree", "add", "-q", "-b", "ar/1/verify", lay.copy}} {
		if err := git(args...); err != nil {
			return layout{}, err
		}
	}
	if err := os.MkdirAll(filepath.Join(lay.objects, "info"), 0o700); err != nil {
		return layout{}, err
	}
	alt := filepath.Join(lay.repo, ".git", "objects") + "\n"
	if err := os.WriteFile(filepath.Join(lay.objects, "info", "alternates"), []byte(alt), 0o600); err != nil {
		return layout{}, err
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
