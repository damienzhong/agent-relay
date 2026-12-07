package scheduler

import (
	"context"
	"errors"
	"strconv"
	"time"

	"agentrelay/internal/plaincopy"
	"agentrelay/internal/task"
	"agentrelay/internal/worktree"
)

// Why the daily cleanup kept a copy idle for more than 7 days
// (KeptCopy.Reason).
const (
	KeptBusy       = "busy"        // a round is in progress or queued
	KeptUndoWindow = "undo_window" // a put-back can still be undone
	KeptChanges    = "changes"     // git: uncommitted changes; plain: changes not put back
	KeptError      = "error"       // checking, merging or removing failed (Err)
)

// KeptCopy is a copy idle for more than 7 days that the daily cleanup did
// not remove, for doctor (design「两种副本共用的规则」: 不满足条件的从不自动删除，
// 列入 doctor).
type KeptCopy struct {
	TaskID       int64
	Number       int64
	Kind         string // git or plain
	Path         string // worktrees/<n> or copies/<n>
	LastActivity time.Time
	Reason       string // a Kept* code
	Err          string // with KeptError
}

// KeptCopies returns what the last daily cleanup kept, oldest activity
// first; nil before the first cleanup (Run does one at startup).
func (s *Scheduler) KeptCopies() []KeptCopy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]KeptCopy(nil), s.kept...)
}

// cleanCopies is the daily copy cleanup: every task whose copy exists and
// whose last activity is more than 7 days old is handed, one at a time
// under its copy lock and with its state read again, to worktree.Cleanup
// or plaincopy.Cleanup, which remove it with its inbox (and, for git, its
// object directory) unless a round is in progress or queued, a put-back
// can still be undone, or it has changes (git: uncommitted; plain: not put
// back). Removed copies are marked cleaned; the next round rebuilds them.
// A Sessions that is a CopyCleaner hears of each removed copy (task 18
// deletes the Codex fork of an imported thread).
func (s *Scheduler) cleanCopies(ctx context.Context) {
	now := s.now()
	cands, err := s.store.CopyCandidates(ctx, now.Add(-worktree.RetentionPeriod))
	if err != nil {
		s.logf("scheduler: copy cleanup: %v", err)
		return
	}
	var kept []KeptCopy
	for _, c := range cands {
		if k := s.cleanCopy(ctx, c.TaskID, now); k != nil {
			kept = append(kept, *k)
		}
	}
	s.mu.Lock()
	s.kept = kept
	s.mu.Unlock()
}

func (s *Scheduler) cleanCopy(ctx context.Context, taskID int64, now time.Time) *KeptCopy {
	unlock := s.lockCopy(taskID)
	defer unlock()
	c, err := s.store.CopyCandidateOf(ctx, taskID)
	if err != nil {
		if !errors.Is(err, task.ErrNotFound) {
			s.logf("scheduler: copy cleanup of task %d: %v", taskID, err)
		}
		return nil
	}
	if now.Sub(c.LastActivity) <= worktree.RetentionPeriod {
		return nil // active again since the list was read
	}
	n := strconv.FormatInt(c.Number, 10)
	inbox := s.dataPath("inbox", n)
	k := KeptCopy{TaskID: c.TaskID, Number: c.Number, Kind: c.Kind, LastActivity: c.LastActivity}
	removed := false
	var cleanErr error
	switch c.Kind {
	case task.KindGit:
		cp := worktree.Copy{Repo: worktree.Repo{Dir: c.WorkspacePath, Git: s.cfg.Git}, Number: int(c.Number),
			Path: worktree.Path(s.dataPath("worktrees"), int(c.Number)), Branch: c.Branch, Base: c.BaseCommit,
			ObjectDir: s.dataPath("objects", n)}
		k.Path = cp.Path
		res, err := worktree.Cleanup(ctx, []worktree.Candidate{{Copy: cp, InboxDir: inbox, LastActivity: c.LastActivity,
			Busy: c.Busy}}, now)
		cleanErr = err
		if removed = len(res.Removed) == 1; !removed && len(res.Kept) == 1 {
			k.Reason = map[string]string{worktree.KeepBusy: KeptBusy, worktree.KeepUndoWindow: KeptUndoWindow,
				worktree.KeepDirty: KeptChanges, worktree.KeepError: KeptError}[res.Kept[0].Reason]
		}
	case task.KindPlain:
		k.Path = s.plainDir(c.Number)
		res, err := plaincopy.Cleanup([]plaincopy.Candidate{{Dir: k.Path, Inbox: inbox, LastActivityAt: c.LastActivity,
			RoundsPending: c.Busy, UndoOpen: c.UndoOpen}}, now)
		cleanErr = err
		if removed = len(res.Removed) == 1; !removed && len(res.Kept) == 1 {
			k.Reason = map[plaincopy.KeepReason]string{plaincopy.KeepRounds: KeptBusy, plaincopy.KeepUndo: KeptUndoWindow,
				plaincopy.KeepChanges: KeptChanges, plaincopy.KeepError: KeptError}[res.Kept[0].Reason]
		}
	default:
		return nil
	}
	if removed {
		if err := s.store.MarkCopyCleaned(ctx, taskID); err != nil {
			s.logf("scheduler: copy of #%d removed, not recorded: %v", c.Number, err)
		}
		if cc, ok := s.cfg.Sessions.(CopyCleaner); ok {
			if err := cc.CopyCleaned(ctx, taskID); err != nil {
				s.logf("scheduler: after the copy of #%d: %v", c.Number, err)
			}
		}
		return nil
	}
	if k.Reason == "" {
		k.Reason = KeptError
	}
	if cleanErr != nil {
		k.Err = cleanErr.Error()
		s.logf("scheduler: copy cleanup of #%d: %v", c.Number, cleanErr)
	}
	return &k
}
