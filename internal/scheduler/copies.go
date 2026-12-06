package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"agentrelay/internal/executor"
	"agentrelay/internal/plaincopy"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
	"agentrelay/internal/worktree"
)

// ideHookFile is the IDE completion hook a plain copy leaves out (R9.3).
const ideHookFile = ".kiro/hooks/agentrelay-ide-done.json"

// prepared is a run's copy, ready for the executor.
type prepared struct {
	workDir   string // the executor's working directory: worktrees/<n> or copies/<n>/files
	inbox     string // inbox/<n>
	objectDir string // git: objects/<n>
	plainDir  string // plain: copies/<n>
	git       *worktree.Copy
	notes     []string
}

func (s *Scheduler) dataPath(parts ...string) string {
	return filepath.Join(append([]string{s.cfg.AppData}, parts...)...)
}

// gitCopy describes a git task's copy from the database (never through
// the worktree's .git file).
func (s *Scheduler) gitCopy(t task.TaskInfo, w task.WorkspaceInfo) worktree.Copy {
	n := int(t.Number)
	return worktree.Copy{Repo: worktree.Repo{Dir: w.RealPath, Git: s.cfg.Git}, Number: n,
		Path: worktree.Path(s.dataPath("worktrees"), n), Branch: t.Branch, Base: t.BaseCommit,
		ObjectDir: s.dataPath("objects", strconv.Itoa(n))}
}

func (s *Scheduler) plainDir(number int64) string {
	return plaincopy.Path(s.dataPath("copies"), int(number))
}

// prepare makes the task's copy before its first run (git: worktree and
// branch from the default branch's commit plus the task object directory;
// plain: clone and base) and restores it otherwise (rebuilt when it was
// cleaned). It returns an error code for the card when it fails.
func (s *Scheduler) prepare(ctx context.Context, info task.RunInfo) (prepared, string, error) {
	// The daily cleanup may be removing this copy: wait for it, then read
	// the copy's state again (cleaned means rebuild).
	unlock := s.lockCopy(info.Task.ID)
	defer unlock()
	t, w := info.Task, info.Workspace
	if fresh, err := s.store.Task(ctx, t.ID); err == nil {
		t.CopyState, t.CopyPath = fresh.CopyState, fresh.CopyPath
	}
	p := prepared{inbox: s.dataPath("inbox", strconv.FormatInt(t.Number, 10))}
	if err := os.MkdirAll(p.inbox, 0o700); err != nil {
		return p, ErrCopyFailed, err
	}
	switch w.Kind {
	case task.KindGit:
		c := s.gitCopy(t, w)
		if t.CopyState == "none" {
			base, err := c.Repo.DefaultBranchCommit(ctx, w.DefaultBranch)
			if err != nil {
				return p, ErrCopyFailed, err
			}
			c.Base = base
			if err := c.Create(ctx); err != nil {
				return p, ErrCopyFailed, err
			}
			if err := s.store.SetCopy(ctx, t.ID, c.Path, base); err != nil {
				return p, ErrCopyFailed, err
			}
		} else {
			if err := c.Restore(ctx); err != nil {
				if errors.Is(err, worktree.ErrBranchGone) {
					return p, ErrBranchGone, err
				}
				return p, ErrCopyFailed, err
			}
			if t.CopyState != "ready" {
				if err := s.store.SetCopy(ctx, t.ID, c.Path, ""); err != nil {
					return p, ErrCopyFailed, err
				}
			}
		}
		p.git, p.workDir, p.objectDir = &c, c.Path, c.ObjectDir
	case task.KindPlain:
		dir := s.plainDir(t.Number)
		var opt plaincopy.Options
		if w.IDEHookWritten {
			opt.Skip = []string{ideHookFile}
		}
		var res plaincopy.Result
		var err error
		if t.CopyState == "none" {
			res, err = plaincopy.Create(w.RealPath, dir, opt)
		}
		if t.CopyState != "none" || errors.Is(err, plaincopy.ErrExists) {
			// ErrExists: made before a restart cut the run short; Create
			// renames a complete copy into place, so it can be used.
			res, err = plaincopy.Restore(w.RealPath, dir, opt)
		}
		if err != nil {
			if errors.Is(err, plaincopy.ErrNoSpace) {
				return p, ErrNoSpace, err
			}
			return p, ErrCopyFailed, err
		}
		made := t.CopyState == "none" || res.Rebuilt
		if res.Rebuilt {
			p.notes = append(p.notes, NoteCopyRebuilt)
		}
		if made && !res.Cloned {
			p.notes = append(p.notes, NoteCopyNotCloned)
		}
		p.plainDir, p.workDir = dir, plaincopy.FilesDir(dir)
		if t.CopyState != "ready" {
			if err := s.store.SetCopy(ctx, t.ID, p.workDir, ""); err != nil {
				return p, ErrCopyFailed, err
			}
		}
	default:
		return p, ErrKindUnsupported, fmt.Errorf("scheduler: workspace kind %q", w.Kind)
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
		env.WorkspaceKind, env.Objects = policy.WorkspaceGit, p.objectDir
	} else {
		env.WorkspaceKind, env.Base = policy.WorkspacePlain, plaincopy.BaseDir(p.plainDir)
	}
	return policy.New(env)
}

// changes reads what a task's copy has changed, for the card at the end of
// a round: git, the stats since the base commit; plain, the entries not
// put back yet, which also set the task's put-back state. A copy that does
// not exist yet has no changes.
func (s *Scheduler) changes(ctx context.Context, t task.TaskInfo) ([]FileChange, *GitStats, string) {
	if t.CopyState != "ready" {
		return nil, nil, t.PutBackState
	}
	w, err := s.store.Workspace(ctx, t.WorkspaceID)
	if err != nil {
		s.logf("scheduler: workspace of #%d: %v", t.Number, err)
		return nil, nil, t.PutBackState
	}
	if w.Kind == task.KindGit {
		st, err := s.gitCopy(t, w).Stats(ctx)
		if err != nil {
			s.logf("scheduler: stats of #%d: %v", t.Number, err)
			return nil, nil, t.PutBackState
		}
		files := make([]FileChange, 0, len(st.Files))
		for _, f := range st.Files {
			files = append(files, FileChange{Path: f.Path, Change: gitChange(f.Status)})
		}
		return files, &GitStats{Branch: t.Branch, Commits: st.Commits, Insertions: st.Insertions, Deletions: st.Deletions,
			MergeCommand: st.MergeCommand}, t.PutBackState
	}
	entries, err := plaincopy.Diff(s.plainDir(t.Number))
	if err != nil {
		s.logf("scheduler: changes of #%d: %v", t.Number, err)
		return nil, nil, t.PutBackState
	}
	state, err := s.store.SetPutBackOffer(ctx, t.ID, entries)
	if err != nil {
		s.logf("scheduler: put-back offer of #%d: %v", t.Number, err)
		state = t.PutBackState
	}
	files := make([]FileChange, 0, len(entries))
	for _, e := range entries {
		files = append(files, FileChange{Path: e.Path, Change: string(e.Change)})
	}
	return files, nil, state
}

func gitChange(status string) string {
	switch status {
	case "A":
		return "added"
	case "D":
		return "deleted"
	}
	return "modified"
}

// RepoGitDir is kiro.Executor.RepoGitDir: the .git directory of task
// #number's repository, from the database.
func (s *Scheduler) RepoGitDir(number int64) (string, error) {
	ctx := context.Background()
	t, err := s.taskByNumber(ctx, number)
	if err != nil {
		return "", err
	}
	w, err := s.store.Workspace(ctx, t.WorkspaceID)
	if err != nil {
		return "", err
	}
	if w.Kind != task.KindGit {
		return "", fmt.Errorf("scheduler: #%d is not a git task", number)
	}
	return filepath.Join(w.RealPath, ".git"), nil
}

// CodexGitDir is codexapp.Executor.GitDir.
func (s *Scheduler) CodexGitDir(req executor.Request) (string, error) {
	return s.RepoGitDir(req.Task)
}

// CheckCodexDir is codexapp.Executor.CheckCodexDir: it fails when the
// copy's .codex/ differs from the task's baseline (git: base_commit, as
// worktree.Stats sees it; plain: base/), that is, when the AI created or
// changed it.
func (s *Scheduler) CheckCodexDir(ctx context.Context, req executor.Request) error {
	t, err := s.taskByNumber(ctx, req.Task)
	if err != nil {
		return err
	}
	w, err := s.store.Workspace(ctx, t.WorkspaceID)
	if err != nil {
		return err
	}
	var paths []string
	if w.Kind == task.KindGit {
		st, err := s.gitCopy(t, w).Stats(ctx)
		if err != nil {
			return err
		}
		for _, f := range st.Files {
			paths = append(paths, f.Path)
		}
	} else {
		entries, err := plaincopy.Diff(s.plainDir(t.Number))
		if err != nil {
			return err
		}
		for _, e := range entries {
			paths = append(paths, e.Path)
		}
	}
	for _, p := range paths {
		if strings.EqualFold(p, ".codex") || strings.HasPrefix(strings.ToLower(p), ".codex/") {
			return fmt.Errorf("scheduler: #%d: .codex/ differs from the task's baseline", t.Number)
		}
	}
	return nil
}

// taskByNumber finds a task by number whatever its chat (executor hooks).
func (s *Scheduler) taskByNumber(ctx context.Context, number int64) (task.TaskInfo, error) {
	id, err := s.store.TaskIDByNumber(ctx, number)
	if err != nil {
		return task.TaskInfo{}, err
	}
	return s.store.Task(ctx, id)
}
