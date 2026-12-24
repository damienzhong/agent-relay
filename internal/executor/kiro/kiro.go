// Package kiro is the Kiro executor (design「Kiro 执行器」): each run is one
// non-interactive `kiro-cli chat` in the task's workspace, with a dedicated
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
	"strconv"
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

// Accepts reports whether AgentRelay runs kiro-cli version v: the verified
// versions and every newer one (dotted numbers, compared part by part). A
// newer version is not blocked up front: each run still has its self-check
// (hooks, sandbox, engine) before any task starts.
func Accepts(v string) bool {
	for _, ok := range VerifiedVersions {
		if atLeast(v, ok) {
			return true
		}
	}
	return false
}

// atLeast compares dotted versions; anything that is not numbers is not at
// least any version.
func atLeast(v, min string) bool {
	a, okA := versionParts(v)
	b, okB := versionParts(min)
	if !okA || !okB {
		return false
	}
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return true
}

func versionParts(v string) ([]int, bool) {
	if v == "" {
		return nil, false
	}
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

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
	// IDEHome is the KIRO_HOME of the runs without the sandbox (「和 IDE
	// 一样」, 完全权限): its sessions are the owner's ~/.kiro ones and its
	// mcp.json the owner's (shared.go). Empty runs them in KiroHome too.
	IDEHome string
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
	if e.Versions == nil {
		return Accepts(v)
	}
	for _, ok := range e.Versions {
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
	for name, p := range map[string]string{"Workspace": req.Workspace, "Inbox": req.Inbox, "Env.Home": req.Env.Home,
		"Env.DataDir": req.Env.DataDir, "Env.TmpDir": req.Env.TmpDir} {
		if p == "" || !filepath.IsAbs(p) {
			return fmt.Errorf("kiro: %s must be an absolute path", name)
		}
	}
	if fi, err := os.Stat(req.Workspace); err != nil || !fi.IsDir() {
		return errors.New("kiro: the workspace is not a directory")
	}
	for _, p := range req.MoreFolders {
		if p == "" || !filepath.IsAbs(p) {
			return errors.New("kiro: MoreFolders must be absolute paths")
		}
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
	s := scope{task: req.Task, hookCommand: HookCommand(hookExec), skills: projectSkills(req.Skills)}
	if e.testHookCommand != nil {
		s.hookCommand = e.testHookCommand(hookExec)
	}
	var err error
	for _, f := range []struct {
		dst *string
		src string
	}{
		{&s.home, req.Env.Home}, {&s.appData, req.Env.DataDir}, {&s.workspace, req.Workspace}, {&s.inbox, req.Inbox},
		{&s.tmp, req.Env.TmpDir}, {&s.cache, executor.CacheDirOf(req.Env)},
		{&s.gitconf, executor.GitConfigOf(req.Env)},
	} {
		if *f.dst, err = real(f.src); err != nil {
			return s, err
		}
	}
	for _, p := range req.MoreFolders {
		r, err := real(p)
		if err != nil {
			return s, err
		}
		s.more = append(s.more, r)
	}
	return s, nil
}
