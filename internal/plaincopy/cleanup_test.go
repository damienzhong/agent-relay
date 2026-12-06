package plaincopy

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

const day = 24 * time.Hour

var cleanupNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// newCandidate makes a clean copy and an inbox with one attachment for task
// number n.
func newCandidate(t *testing.T, ws, root string, n int, last time.Time) Candidate {
	t.Helper()
	dir := Path(filepath.Join(root, "copies"), n)
	mustCreate(t, ws, dir, Options{})
	inbox := Path(filepath.Join(root, "inbox"), n)
	write(t, inbox+"/photo.jpg", "image")
	return Candidate{Dir: dir, Inbox: inbox, LastActivityAt: last}
}

// TestCleanupRemovesOnlyCleanCopies is the data model guard for plain copy
// cleanup: of two copies idle for 8 days, the one with changes not put back
// stays, the clean one goes with its inbox.
func TestCleanupRemovesOnlyCleanCopies(t *testing.T) {
	ws := newWorkspace(t)
	before := snapshot(t, ws, true)
	root := tempDir(t)
	dirty := newCandidate(t, ws, root, 1, cleanupNow.Add(-8*day))
	clean := newCandidate(t, ws, root, 2, cleanupNow.Add(-8*day))
	write(t, FilesDir(dirty.Dir)+"/a.txt", "not put back\n")

	res, err := Cleanup([]Candidate{dirty, clean}, cleanupNow)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Removed, []Candidate{clean}) {
		t.Errorf("Removed = %v, want the clean copy", res.Removed)
	}
	if want := []Kept{{dirty, KeepChanges}}; !slices.Equal(res.Kept, want) {
		t.Errorf("Kept = %v, want %v", res.Kept, want)
	}
	if exists(clean.Dir) || exists(clean.Inbox) {
		t.Error("the clean copy or its inbox is still there")
	}
	if read(t, FilesDir(dirty.Dir)+"/a.txt") != "not put back\n" || !exists(dirty.Inbox+"/photo.jpg") {
		t.Error("the copy with changes, or its inbox, was touched")
	}
	sameTree(t, "workspace", snapshot(t, ws, true), before)
}

func TestCleanupKeepsRecentBusyAndUndoableCopies(t *testing.T) {
	ws := newWorkspace(t)
	root := tempDir(t)
	recent := newCandidate(t, ws, root, 1, cleanupNow.Add(-6*day))
	// The last round ended 8 days ago and the owner put back 2 days ago;
	// put-back updates task.last_activity_at.
	putBack := newCandidate(t, ws, root, 2, cleanupNow.Add(-2*day))
	boundary := newCandidate(t, ws, root, 3, cleanupNow.Add(-RetentionPeriod))
	rounds := newCandidate(t, ws, root, 4, cleanupNow.Add(-8*day))
	rounds.RoundsPending = true
	undo := newCandidate(t, ws, root, 5, cleanupNow.Add(-8*day))
	undo.UndoOpen = true

	res, err := Cleanup([]Candidate{recent, putBack, boundary, rounds, undo}, cleanupNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 0 {
		t.Errorf("Removed = %v, want none", res.Removed)
	}
	want := []Kept{
		{recent, KeepRecent},
		{putBack, KeepRecent},
		{boundary, KeepRecent},
		{rounds, KeepRounds},
		{undo, KeepUndo},
	}
	if !slices.Equal(res.Kept, want) {
		t.Errorf("Kept = %v, want %v", res.Kept, want)
	}
	for _, c := range []Candidate{recent, putBack, boundary, rounds, undo} {
		if !exists(c.Dir) || !exists(c.Inbox) {
			t.Errorf("%s or its inbox was removed", c.Dir)
		}
	}
}

func TestCleanupMissingCopyRemovesInbox(t *testing.T) {
	root := tempDir(t)
	inbox := Path(filepath.Join(root, "inbox"), 1)
	write(t, inbox+"/photo.jpg", "image")
	c := Candidate{Dir: Path(filepath.Join(root, "copies"), 1), Inbox: inbox, LastActivityAt: cleanupNow.Add(-8 * day)}

	res, err := Cleanup([]Candidate{c}, cleanupNow)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Removed, []Candidate{c}) || exists(inbox) {
		t.Errorf("Removed = %v, inbox exists = %v; want the inbox removed", res.Removed, exists(inbox))
	}
}

func TestCleanupReportsErrors(t *testing.T) {
	ws := newWorkspace(t)
	root := tempDir(t)
	broken := newCandidate(t, ws, root, 1, cleanupNow.Add(-8*day))
	rmPath(t, BaseDir(broken.Dir))
	relative := Candidate{Dir: "copies/2", LastActivityAt: cleanupNow.Add(-8 * day)}
	clean := newCandidate(t, ws, root, 3, cleanupNow.Add(-8*day))

	res, err := Cleanup([]Candidate{broken, relative, clean}, cleanupNow)
	if err == nil || !errors.Is(err, ErrBadPath) {
		t.Errorf("err = %v, want the joined errors including ErrBadPath", err)
	}
	if want := []Kept{{broken, KeepError}, {relative, KeepError}}; !slices.Equal(res.Kept, want) {
		t.Errorf("Kept = %v, want %v", res.Kept, want)
	}
	if !slices.Equal(res.Removed, []Candidate{clean}) {
		t.Errorf("Removed = %v, want the clean copy despite the other errors", res.Removed)
	}
	if !exists(FilesDir(broken.Dir)) {
		t.Error("a copy that could not be checked was removed")
	}
}
