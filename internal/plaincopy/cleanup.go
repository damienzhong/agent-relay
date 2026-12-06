package plaincopy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Candidate is a task's plain copy considered for cleanup; the caller fills
// it from the task.
type Candidate struct {
	Dir            string    // copies/<number>
	Inbox          string    // inbox/<number>, removed with the copy; "" when none
	LastActivityAt time.Time // task.last_activity_at: last round end, put-back or undo
	RoundsPending  bool      // a round is in progress or queued
	UndoOpen       bool      // a put-back of the task can still be undone
}

// KeepReason says why Cleanup kept a copy.
type KeepReason string

const (
	KeepRecent  KeepReason = "recent"  // last activity within RetentionPeriod
	KeepRounds  KeepReason = "rounds"  // a round is in progress or queued
	KeepUndo    KeepReason = "undo"    // a put-back can still be undone
	KeepChanges KeepReason = "changes" // changes not put back (Dirty)
	KeepError   KeepReason = "error"   // checking or removing failed; see the returned error
)

// Kept is a candidate Cleanup did not remove.
type Kept struct {
	Candidate
	Reason KeepReason
}

// CleanupResult lists what Cleanup removed and what it kept, with the
// reason; doctor reports the kept copies the caller picks (at least
// KeepChanges and KeepError).
type CleanupResult struct {
	Removed []Candidate
	Kept    []Kept
}

// Cleanup removes the copy, and the task's inbox with it, when the task's
// last activity is more than RetentionPeriod before now, no round is in
// progress or queued, no put-back can still be undone, and the copy has no
// changes put-back would write (Dirty is false); differences put-back never
// writes go with the copy. A missing copy counts as clean, so an inbox left
// behind by an interrupted cleanup goes on the next run. Errors are joined;
// the other candidates proceed.
//
// The caller must keep a round from starting on a candidate while Cleanup
// runs, for example by marking the copy as being cleaned in the same
// transaction that reads the candidate.
func Cleanup(candidates []Candidate, now time.Time) (CleanupResult, error) {
	var res CleanupResult
	var errs []error
	for _, c := range candidates {
		reason, err := keepReason(c, now)
		if err == nil && reason == "" {
			if err = remove(c); err == nil {
				res.Removed = append(res.Removed, c)
				continue
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("plaincopy: cleanup %s: %w", c.Dir, err))
			reason = KeepError
		}
		res.Kept = append(res.Kept, Kept{Candidate: c, Reason: reason})
	}
	return res, errors.Join(errs...)
}

// keepReason returns why c must stay, or "" when it can go.
func keepReason(c Candidate, now time.Time) (KeepReason, error) {
	switch {
	case !filepath.IsAbs(c.Dir) || c.Inbox != "" && !filepath.IsAbs(c.Inbox):
		return "", ErrBadPath
	case now.Sub(c.LastActivityAt) <= RetentionPeriod:
		return KeepRecent, nil
	case c.RoundsPending:
		return KeepRounds, nil
	case c.UndoOpen:
		return KeepUndo, nil
	}
	if _, err := os.Lstat(c.Dir); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	dirty, err := Dirty(c.Dir)
	if err != nil {
		return "", err
	}
	if dirty {
		return KeepChanges, nil
	}
	return "", nil
}

func remove(c Candidate) error {
	if err := os.RemoveAll(c.Dir); err != nil {
		return err
	}
	if c.Inbox == "" {
		return nil
	}
	return os.RemoveAll(c.Inbox)
}
