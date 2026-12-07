package scheduler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
	"agentrelay/internal/worktree"
)

// prepared is where a run works (design「工作区」: directly in the
// workspace, no copy).
type prepared struct {
	workDir string // the task's own workspace, the executor's working directory
	inbox   string // inbox/<n>
}

func (s *Scheduler) dataPath(parts ...string) string {
	return filepath.Join(append([]string{s.cfg.AppData}, parts...)...)
}

func (s *Scheduler) inboxDir(number int64) string {
	return s.dataPath("inbox", strconv.FormatInt(number, 10))
}

// prepare gives the run its task's workspace (R5.11: never the chat's
// current one) and makes the task's inbox. It returns an error code for
// the card when it fails.
func (s *Scheduler) prepare(ctx context.Context, info task.RunInfo) (prepared, string, error) {
	// The daily cleanup may be removing this inbox: wait for it.
	unlock := s.lockInbox(info.Task.ID)
	defer unlock()
	w := info.Workspace
	p := prepared{workDir: w.RealPath, inbox: s.inboxDir(info.Task.Number)}
	if w.Kind != task.KindGit && w.Kind != task.KindPlain {
		return p, ErrKindUnsupported, fmt.Errorf("scheduler: workspace kind %q", w.Kind)
	}
	if fi, err := os.Stat(w.RealPath); err != nil || !fi.IsDir() {
		if err == nil {
			err = fmt.Errorf("scheduler: %s is not a directory", w.RealPath)
		}
		return p, ErrWorkspaceMissing, err
	}
	if err := os.MkdirAll(p.inbox, 0o700); err != nil {
		return p, ErrStartFailed, err
	}
	return p, "", nil
}

// policyFor builds the run's Policy from its own task and workspace
// (R5.11: never the chat's current workspace).
func (s *Scheduler) policyFor(ctx context.Context, info task.RunInfo, p prepared) (*policy.Policy, error) {
	live, err := s.store.Workspaces(ctx)
	if err != nil {
		return nil, err
	}
	var others []string
	for _, w := range live {
		if w.ID != info.Workspace.ID {
			others = append(others, w.RealPath)
		}
	}
	env := policy.Env{
		Home: s.cfg.Home, AppDataDir: s.cfg.AppData, AppBundle: s.cfg.AppBundle, TempDir: s.cfg.TmpDir,
		CacheDir: executor.CacheDir(s.cfg.AppData), Workspace: info.Workspace.RealPath,
		DefaultBranch: info.Workspace.DefaultBranch, OtherWorkspaces: others, Copy: p.workDir, Inbox: p.inbox,
		PutBacks: s.dataPath("putbacks"),
	}
	if info.Workspace.Kind == task.KindGit {
		env.WorkspaceKind = policy.WorkspaceGit
	} else {
		env.WorkspaceKind = policy.WorkspacePlain
	}
	return policy.New(env)
}

// repo is a git workspace for AgentRelay's own hardened git calls: GIT_DIR
// is <workspace>/.git from the database (design「工作区」).
func (s *Scheduler) repo(w task.WorkspaceInfo) worktree.Repo {
	return worktree.Repo{Dir: w.RealPath, Git: s.cfg.Git}
}

// currentBranch reads the branch checked out in a git workspace; "" for
// a detached HEAD.
func (s *Scheduler) currentBranch(ctx context.Context, w task.WorkspaceInfo) (string, error) {
	out, err := s.repo(w).Command(ctx, false, []string{"GIT_INDEX_FILE=/dev/null"}, "symbolic-ref", "-q", "HEAD").Output()
	ref := strings.TrimSpace(string(out))
	if err != nil {
		if ee, ok := err.(interface{ ExitCode() int }); ok && ee.ExitCode() == 1 {
			return "", nil // detached
		}
		return "", fmt.Errorf("scheduler: current branch of %s: %w", w.Name, err)
	}
	return strings.TrimPrefix(ref, "refs/heads/"), nil
}
