// Package kiro is the Kiro executor (design「Kiro 执行器」): each run is one
// non-interactive `kiro-cli chat` in the task's copy, with a dedicated
// agent whose PreToolUse hook asks AgentRelay (`agentrelay guard` over
// guard.sock) before every tool call, Kiro's own command sandbox, and a
// dedicated KIRO_HOME.
package kiro

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
)

// ID is the executor ID.
const ID executor.ID = "kiro"

// VerifiedVersions are the kiro-cli versions whose hooks, sandbox and
// stream-json passed the contract tests.
var VerifiedVersions = []string{"3.8.2"}

// Executor runs kiro-cli. One Executor serves every task; it must not be
// copied after first use.
type Executor struct {
	// Bin is kiro-cli as configured; it is resolved to its real path every
	// round, and that path is what runs.
	Bin string
	// KiroHome is the dedicated KIRO_HOME, in the application data
	// directory.
	KiroHome string
	// Guard is the guard.sock service. Its Executable, the app's
	// agentrelay at its actual location, is the hook command.
	Guard *guard.Server
	// RepoGitDir returns the .git directory of a git workspace task's
	// repository, from the database (not from the worktree's .git file,
	// which the AI can rewrite).
	RepoGitDir func(task int64) (string, error)
	// SteeringDir and SkillsDir are synced into KiroHome every round.
	// Empty means ~/.kiro/steering and ~/.kiro/skills of Request.Env.Home.
	SteeringDir, SkillsDir string
	// AuthSync, when set (the owner chose to reuse the IDE login), runs
	// before the login check every round. Its error only goes to the
	// report: the login check decides.
	AuthSync func(ctx context.Context) error
	// Versions are the accepted versions; nil means VerifiedVersions.
	Versions []string

	syncMu sync.Mutex
	// testHookCommand replaces the hook command in tests of the
	// self-check.
	testHookCommand func(exe string) string
}

// Report is a run's Result plus what only the Kiro executor reports.
type Report struct {
	executor.Result
	// EffortOffers is set when kiro-cli warned that the model did not take
	// Request.Effort: the effort values the model offers. The run went on
	// without it (P4); setup stops passing the setting.
	EffortOffers []string
	// SyncNote says why steering and skills were not synced this round.
	SyncNote string
	// AuthSyncErr is the IDE login sync's error, if it failed.
	AuthSyncErr error
	// Check says which pre-start check failed, for doctor; it never holds
	// tokens or hook input.
	Check string
}

func (e *Executor) ID() executor.ID { return ID }

// Run implements executor.Executor.
func (e *Executor) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	r, err := e.RunReport(ctx, req, cb)
	return r.Result, err
}

var (
	plainValue = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	effortRE   = regexp.MustCompile(`^[a-z]{1,16}$`)
	versionRE  = regexp.MustCompile(`^kiro-cli ([0-9][0-9A-Za-z.+-]*)$`)
)

// Resolve returns kiro-cli's real path and the version it reports when run
// with env.
func Resolve(ctx context.Context, bin string, env []string) (path, version string, err error) {
	path, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return path, "", fmt.Errorf("kiro: %s --version: %w", filepath.Base(path), err)
	}
	m := versionRE.FindStringSubmatch(strings.TrimSpace(string(out)))
	if m == nil {
		return path, "", errors.New("kiro: unexpected --version output")
	}
	return path, m[1], nil
}

func (e *Executor) verified(v string) bool {
	vs := e.Versions
	if vs == nil {
		vs = VerifiedVersions
	}
	for _, ok := range vs {
		if v == ok {
			return true
		}
	}
	return false
}

// fail is a Result for a check that failed before kiro-cli started.
func fail(code string, owner executor.OwnerReason) executor.Result {
	return executor.Result{Outcome: executor.Failed, ErrorCode: code, NeedsOwner: owner}
}

// whoami checks the login kiro-cli shares with the owner (R2.2).
func whoami(ctx context.Context, path, dir string, env []string) bool {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "whoami")
	cmd.Dir, cmd.Env = dir, env
	return cmd.Run() == nil
}

func validate(req executor.Request) error {
	if req.Task <= 0 || req.Run <= 0 {
		return errors.New("kiro: task and run are required")
	}
	if req.Kind != executor.WorkspaceGit && req.Kind != executor.WorkspacePlain {
		return fmt.Errorf("kiro: unknown workspace kind %q", req.Kind)
	}
	for name, p := range map[string]string{"CopyPath": req.CopyPath, "Inbox": req.Inbox, "Env.Home": req.Env.Home,
		"Env.DataDir": req.Env.DataDir, "Env.TmpDir": req.Env.TmpDir} {
		if p == "" || !filepath.IsAbs(p) {
			return fmt.Errorf("kiro: %s must be an absolute path", name)
		}
	}
	if req.Kind == executor.WorkspaceGit && (req.Env.ObjectDir == "" || !filepath.IsAbs(req.Env.ObjectDir)) {
		return errors.New("kiro: Env.ObjectDir must be an absolute path for a git workspace")
	}
	if fi, err := os.Stat(req.CopyPath); err != nil || !fi.IsDir() {
		return errors.New("kiro: the copy is not a directory")
	}
	return nil
}

// args are kiro-cli's arguments for one run; the prompt goes to stdin.
func args(req executor.Request) []string {
	a := []string{"chat", "--no-interactive", "--agent", AgentName(req.Task), "--trust-all-tools",
		"--output-format", "stream-json", "--wrap", "never"}
	if req.Model != "" {
		a = append(a, "--model", req.Model)
	}
	if req.Effort != "" {
		a = append(a, "--effort", req.Effort)
	}
	if req.SessionID != "" {
		a = append(a, "--resume-id", req.SessionID)
	}
	return a
}

// plainArgs reports whether the values that go into argv are plain words,
// so none can be read as a flag.
func plainArgs(req executor.Request) bool {
	return (req.Model == "" || plainValue.MatchString(req.Model)) &&
		(req.Effort == "" || effortRE.MatchString(req.Effort)) &&
		(req.SessionID == "" || plainValue.MatchString(req.SessionID))
}

// realScope resolves the task's directories for the configuration.
func (e *Executor) realScope(req executor.Request, hookExec string) (scope, error) {
	real := func(p string) (string, error) {
		if p == "" {
			return "", nil
		}
		r, err := filepath.EvalSymlinks(p)
		if errors.Is(err, os.ErrNotExist) {
			return filepath.Clean(p), nil // not created yet; no symlink to resolve
		}
		return r, err
	}
	s := scope{task: req.Task, hookCommand: HookCommand(hookExec)}
	if e.testHookCommand != nil {
		s.hookCommand = e.testHookCommand(hookExec)
	}
	var err error
	for _, f := range []struct {
		dst *string
		src string
	}{
		{&s.home, req.Env.Home}, {&s.appData, req.Env.DataDir}, {&s.copy, req.CopyPath}, {&s.inbox, req.Inbox},
		{&s.tmp, req.Env.TmpDir}, {&s.cache, executor.CacheDir(req.Env.DataDir)},
		{&s.gitconf, executor.GitConfigPath(req.Env.DataDir)},
	} {
		if *f.dst, err = real(f.src); err != nil {
			return s, err
		}
	}
	if req.Kind == executor.WorkspaceGit {
		if s.objects, err = real(req.Env.ObjectDir); err != nil {
			return s, err
		}
		if e.RepoGitDir == nil {
			return s, errors.New("kiro: RepoGitDir is required for git workspaces")
		}
		g, err := e.RepoGitDir(req.Task)
		if err != nil {
			return s, err
		}
		if !filepath.IsAbs(g) {
			return s, errors.New("kiro: repository .git must be absolute")
		}
		if s.gitDir, err = real(g); err != nil {
			return s, err
		}
	}
	return s, nil
}
