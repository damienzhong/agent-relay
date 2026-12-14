package scheduler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"agentrelay/internal/executor"
	"agentrelay/internal/gitrepo"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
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
	if len(w.Folders) == 0 {
		return p, ErrWorkspaceMissing, fmt.Errorf("scheduler: workspace %d has no folder", w.ID)
	}
	for _, f := range w.Folders {
		if f.Kind != task.KindGit && f.Kind != task.KindPlain {
			return p, ErrKindUnsupported, fmt.Errorf("scheduler: workspace kind %q", f.Kind)
		}
		if fi, err := os.Stat(f.RealPath); err != nil || !fi.IsDir() {
			if err == nil {
				err = fmt.Errorf("scheduler: %s is not a directory", f.RealPath)
			}
			return p, ErrWorkspaceMissing, err
		}
	}
	if err := os.MkdirAll(p.inbox, 0o700); err != nil {
		return p, ErrStartFailed, err
	}
	return p, "", nil
}

// policyFor builds the run's Policy from its own task and workspace
// (R5.11: never the chat's current workspace): every folder of the
// workspace is the task's own; the folders of the other workspaces, of
// both executors, are other workspaces.
func (s *Scheduler) policyFor(ctx context.Context, info task.RunInfo, p prepared) (*policy.Policy, error) {
	live, err := s.store.Workspaces(ctx, "")
	if err != nil {
		return nil, err
	}
	var others []string
	for _, w := range live {
		if w.ID != info.Workspace.ID {
			for _, f := range w.Folders {
				others = append(others, f.RealPath)
			}
		}
	}
	env := policy.Env{
		Home: s.cfg.Home, AppDataDir: s.cfg.AppData, AppBundle: s.cfg.AppBundle, TempDir: s.cfg.TmpDir,
		CacheDir: executor.CacheDir(s.cfg.AppData), Workspace: info.Workspace.RealPath,
		DefaultBranch: info.Workspace.DefaultBranch, WorkspaceKind: policyKind(info.Workspace.Kind),
		OtherWorkspaces: others, Inbox: p.inbox,
		// Kiro runs without the sandbox unless the owner chose 严格模式;
		// Codex always runs in its own.
		Loose: info.Task.Executor == task.Kiro && s.options().Loose,
	}
	if s.cfg.WorkSites != nil {
		env.WorkSites = s.cfg.WorkSites()
	}
	if env.Loose {
		env.LooseAllow = s.options().LooseAllow
	}
	for _, f := range info.Workspace.Folders[1:] {
		env.MoreFolders = append(env.MoreFolders, policy.Folder{Path: f.RealPath, Kind: policyKind(f.Kind), DefaultBranch: f.DefaultBranch})
	}
	return policy.New(env)
}

func policyKind(kind string) policy.WorkspaceKind {
	if kind == task.KindGit {
		return policy.WorkspaceGit
	}
	return policy.WorkspacePlain
}

// moreFolders are the real paths of the workspace's folders after the
// primary one.
func moreFolders(w task.WorkspaceInfo) []string {
	var out []string
	for i, f := range w.Folders {
		if i > 0 {
			out = append(out, f.RealPath)
		}
	}
	return out
}

// repo is a git folder for AgentRelay's own hardened git calls: the
// folder path from the database (design「工作区」).
func (s *Scheduler) repo(f task.FolderInfo) gitrepo.Repo {
	return gitrepo.Repo{Dir: f.RealPath, Git: s.cfg.Git}
}

// currentBranch reads the branch checked out in a git folder of workspace
// w; "" for a detached HEAD or a plain folder.
func (s *Scheduler) currentBranch(ctx context.Context, w task.WorkspaceInfo, f task.FolderInfo) (string, error) {
	if f.Kind != task.KindGit {
		return "", nil
	}
	b, err := s.repo(f).CurrentBranch(ctx)
	if err != nil {
		return "", fmt.Errorf("scheduler: current branch of %s: %w", w.Name, err)
	}
	return b, nil
}

// recordFiles puts the file changes of an allowed action on the round's
// file list (design「工作区」文件清单), relative to the task's workspace:
// to its folder, after the folder's name when the workspace has several.
// Paths outside the workspace are left out: the sandbox does not let them
// be written anyway.
func (s *Scheduler) recordFiles(ctx context.Context, rs *runState, req executor.ActionRequest) {
	cwd := req.Action.Cwd
	if cwd == "" {
		cwd = rs.work.workDir
	}
	folders := rs.info.Workspace.Folders
	var changes []task.FileChange
	for _, c := range req.Changes {
		for _, f := range folders {
			if rel, ok := inWorkspace(f.RealPath, cwd, c.Path); ok {
				if len(folders) > 1 {
					rel = filepath.Base(f.RealPath) + "/" + rel
				}
				changes = append(changes, task.FileChange{Path: rel, Change: c.Change})
				break
			}
		}
	}
	if err := s.store.AddRoundFiles(ctx, rs.info.RoundID, changes); err != nil {
		s.logf("scheduler: file list of #%d: %v", rs.info.Task.Number, err)
	}
}

// inWorkspace returns p relative to the workspace ws (slash separated),
// resolving p's directory when the lexical form is not inside (macOS
// /var and /private/var).
func inWorkspace(ws, cwd, p string) (string, bool) {
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	p = filepath.Clean(p)
	rel := func(p string) (string, bool) {
		r, err := filepath.Rel(ws, p)
		if err != nil || r == "." || r == ".." || strings.HasPrefix(r, "../") {
			return "", false
		}
		return filepath.ToSlash(r), true
	}
	if r, ok := rel(p); ok {
		return r, true
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return rel(filepath.Join(dir, filepath.Base(p)))
	}
	return "", false
}
