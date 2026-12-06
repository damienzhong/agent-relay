package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// RetentionPeriod is how long a copy is kept after the task's last activity.
const RetentionPeriod = 7 * 24 * time.Hour

// Candidate is a task copy considered for cleanup, filled from the task row.
type Candidate struct {
	Copy
	InboxDir     string    // <app data>/inbox/<n>, removed with the copy
	LastActivity time.Time // task.last_activity_at: round end, put back or undo
	Busy         bool      // a round is accepted, running, waiting for approval or queued
	UndoWindow   bool      // a put back of the task can still be undone
}

// Reasons an expired copy is kept.
const (
	KeepBusy       = "busy"        // a round is in progress or queued
	KeepUndoWindow = "undo_window" // a put back can still be undone
	KeepDirty      = "dirty"       // uncommitted changes or untracked files against the branch
	KeepError      = "error"       // checking, merging or removing failed; see Err
)

// Kept is an expired copy Cleanup left in place, for doctor.
type Kept struct {
	Candidate
	Reason string
	Err    error // for KeepError
}

// CleanupResult lists the copies Cleanup removed and the expired ones it
// kept. Copies within RetentionPeriod are in neither list.
type CleanupResult struct {
	Removed []Candidate
	Kept    []Kept
}

// Cleanup removes the copies whose last activity is more than
// RetentionPeriod before now, with no round in progress or queued, outside
// the undo window and without uncommitted changes (judged with the
// temporary index). For each it first merges the task objects into the
// shared store, then deletes the worktree directory and the task's
// .git/worktrees entry, then the inbox and object directories. Branches are
// always kept. A copy whose worktree directory is already gone is cleaned
// the same way. The returned error joins the KeepError errors.
//
// The caller must keep new rounds of these tasks from starting until
// Cleanup returns: it removes what it was told is idle.
func Cleanup(ctx context.Context, cs []Candidate, now time.Time) (CleanupResult, error) {
	var res CleanupResult
	var errs []error
	for _, c := range cs {
		if now.Sub(c.LastActivity) <= RetentionPeriod {
			continue
		}
		reason, err := c.clean(ctx)
		switch {
		case err != nil:
			err = fmt.Errorf("worktree: cleanup #%d: %w", c.Number, err)
			errs = append(errs, err)
			res.Kept = append(res.Kept, Kept{Candidate: c, Reason: KeepError, Err: err})
		case reason != "":
			res.Kept = append(res.Kept, Kept{Candidate: c, Reason: reason})
		default:
			res.Removed = append(res.Removed, c)
		}
	}
	return res, errors.Join(errs...)
}

// clean removes one expired copy, or returns why it stays.
func (c Candidate) clean(ctx context.Context) (keep string, err error) {
	switch {
	case c.Busy:
		return KeepBusy, nil
	case c.UndoWindow:
		return KeepUndoWindow, nil
	}
	if err := c.check(); err != nil {
		return "", err
	}
	if c.InboxDir != "" {
		if err := c.checkTaskDir(c.InboxDir); err != nil {
			return "", err
		}
	}
	if err := c.checkPaths(); err != nil {
		return "", err
	}

	_, statErr := os.Lstat(c.Path)
	worktree := statErr == nil
	if !worktree && !errors.Is(statErr, fs.ErrNotExist) {
		return "", statErr
	}
	if worktree {
		tip, idx, done, err := c.begin(ctx)
		if err != nil {
			return "", err
		}
		d, err := c.dirty(ctx, idx, tip)
		done()
		if err != nil {
			return "", err
		}
		if d {
			return KeepDirty, nil
		}
	}
	// The branch may need objects that are only in the object directory.
	if _, err := os.Lstat(c.ObjectDir); err == nil {
		if err := c.MergeObjects(ctx); err != nil && (worktree || !errors.Is(err, ErrBranchGone)) {
			return "", err
		}
	}
	// Only the removal is serialised with other adds and removals: a merge
	// verifies and copies every task object, which takes a while for a
	// large pack.
	unlock, err := lockRepo(c.Dir)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := os.RemoveAll(c.Path); err != nil {
		return "", err
	}
	if err := c.dropAdminDir(); err != nil {
		return "", err
	}
	for _, dir := range []string{c.InboxDir, c.ObjectDir} {
		if dir == "" {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			return "", err
		}
	}
	return "", nil
}
