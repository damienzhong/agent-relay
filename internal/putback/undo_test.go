package putback

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"agentrelay/internal/task"
)

// Guard (undo by put_back_file and the after hash): after a put-back the
// owner changes one of its files and an unrelated one. The undo restores
// the put-back's other files (a new file and the directories made for it
// go), asks about the changed one, and leaves the unrelated one alone;
// "都保留现在的" keeps it.
func TestUndoRestoresOnlyItsFiles(t *testing.T) {
	f := newFixture(t)
	ref := f.open(ws1ID)
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	remove(t, ref.files+"/b.txt")
	write(t, ref.files+"/new/dir/n.txt", "new\n")
	write(t, ref.files+"/docs/c.md", "charlie by AI\n")
	f.done(ref)
	before := tree(t, f.ws)
	if out := f.mustPutBack(ref); out.State != task.RecordDone || len(out.Written) != 4 {
		t.Fatalf("put back %+v", out)
	}
	write(t, f.ws+"/docs/c.md", "charlie edited after the put-back\n")
	write(t, f.ws+"/docs/deep/d.md", "delta edited, not put back\n")
	want := tree(t, f.ws)
	for _, p := range []string{"a.txt", "b.txt", "new", "new/dir", "new/dir/n.txt"} {
		delete(want, p)
		if v, ok := before[p]; ok {
			want[p] = v
		}
	}

	out := f.mustUndo(ref)
	if out.Kind != task.RecordUndo || out.State != task.RecordWaitingChoice || len(out.Conflicts) != 1 || out.Conflicts[0].Path != "docs/c.md" ||
		!slices.Equal(out.Written, []string{"a.txt", "b.txt", "new/dir/n.txt"}) {
		t.Fatalf("undo %+v", out)
	}
	sameTree(t, "workspace while the undo waits", tree(t, f.ws), want)
	done := f.choose(out.ID, task.ChoiceMine)
	if done.State != task.RecordDone || done.TaskState != task.PutBackOffered || !slices.Equal(done.Kept, []string{"docs/c.md"}) {
		t.Fatalf("after the choice %+v", done)
	}
	sameTree(t, "workspace after the undo", tree(t, f.ws), want)
	if n := f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type='undo_done' AND target='undo files=4 conflicts=1'`); n != 1 {
		t.Fatalf("undo audit rows=%d", n)
	}
}

// "都恢复" restores the changed file too.
func TestUndoChoiceRestoresChangedFile(t *testing.T) {
	f := newFixture(t)
	ref := f.open(ws1ID)
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	f.done(ref)
	before := tree(t, f.ws)
	f.mustPutBack(ref)
	write(t, f.ws+"/a.txt", "alpha edited after the put-back\n")
	out := f.mustUndo(ref)
	if out.State != task.RecordWaitingChoice {
		t.Fatalf("undo %+v", out)
	}
	if done := f.choose(out.ID, task.ChoiceAI); done.State != task.RecordDone || !slices.Equal(done.Written, []string{"a.txt"}) {
		t.Fatalf("after the choice %+v", done)
	}
	sameTree(t, "workspace", tree(t, f.ws), before)
}

// Guard (base/ moves on put-back and back on undo): after a put-back the
// pending list is empty; after the undo it is what it was; after another
// put-back the agent changes the same file again and it is pending again.
// The owner's "都保留我的" files come back on undo too.
func TestPendingListFollowsPutBackAndUndo(t *testing.T) {
	f := newFixture(t)
	ref := f.open(ws1ID)
	write(t, f.ws+"/docs/c.md", "charlie edited on the computer\n")
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	remove(t, ref.files+"/b.txt")
	write(t, ref.files+"/new.txt", "new\n")
	write(t, ref.files+"/docs/c.md", "charlie by AI\n")
	if err := os.Symlink("a.txt", ref.files+"/link"); err != nil {
		t.Fatal(err)
	}
	f.done(ref)
	pending := f.pending(ref)
	if !slices.Equal(pending, []string{"modified a.txt", "deleted b.txt", "modified docs/c.md", "added new.txt"}) {
		t.Fatalf("pending %v", pending)
	}
	out := f.mustPutBack(ref)
	if out.State != task.RecordWaitingChoice {
		t.Fatalf("put back %+v", out)
	}
	if done := f.choose(out.ID, task.ChoiceMine); done.TaskState != task.PutBackPartlyDone {
		t.Fatalf("choice %+v", done)
	}
	if p := f.pending(ref); len(p) != 0 {
		t.Fatalf("pending after the put-back %v", p)
	}
	if undo := f.mustUndo(ref); undo.State != task.RecordDone || undo.TaskState != task.PutBackOffered {
		t.Fatalf("undo %+v", undo)
	}
	if p := f.pending(ref); !slices.Equal(p, pending) {
		t.Fatalf("pending after the undo %v, want %v", p, pending)
	}
	write(t, f.ws+"/docs/c.md", "charlie\n") // the owner gives up the edit
	if out := f.mustPutBack(ref); out.State != task.RecordDone {
		t.Fatalf("second put back %+v", out)
	}
	if p := f.pending(ref); len(p) != 0 {
		t.Fatalf("pending after the second put-back %v", p)
	}
	f.followUp(&ref)
	write(t, ref.files+"/a.txt", "alpha by AI, again\n")
	if st := f.done(ref); st != task.PutBackOffered {
		t.Fatalf("offer %s", st)
	}
	if p := f.pending(ref); !slices.Equal(p, []string{"modified a.txt"}) {
		t.Fatalf("pending after the agent changed it again %v", p)
	}
}

// An undo is refused with the reason once it is too late or a later
// put-back came after it; backups go 7 days after their record ended.
func TestUndoWindowAndBackupCleanup(t *testing.T) {
	f := newFixture(t)
	ref := f.open(ws1ID)
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	f.done(ref)
	first := f.mustPutBack(ref)
	f.followUp(&ref)
	write(t, ref.files+"/b.txt", "bravo by AI\n")
	f.done(ref)
	second := f.mustPutBack(ref)
	if _, err := f.store.RequestUndo(f.ctx, task.UndoInput{DedupKey: newKey(), BindingID: bindingID, TaskID: ref.id, Source: "reply",
		RoundID: ref.round - 1}); !errors.Is(err, task.ErrUndoSuperseded) {
		t.Fatalf("undo from the first card: %v", err)
	}
	orphan, junk := f.cfg.PutBacks+"/999", f.cfg.PutBacks+"/notes"
	write(t, orphan+"/before/x", "x")
	write(t, junk+"/x", "x")
	dir := func(o Outcome) string { return f.cfg.PutBacks + "/" + strconv.FormatInt(o.ID, 10) }

	f.clock.Advance(task.UndoWindow)
	if removed, err := f.svc.Cleanup(f.ctx); err != nil || len(removed) != 0 || !exists(dir(first)) || !exists(dir(second)) {
		t.Fatalf("cleanup at exactly 7 days: %v %v", removed, err)
	}
	f.clock.Advance(time.Millisecond)
	if _, err := f.undo(ref); !errors.Is(err, task.ErrUndoExpired) {
		t.Fatalf("undo after 7 days: %v", err)
	}
	removed, err := f.svc.Cleanup(f.ctx)
	if err != nil || !slices.Equal(removed, []int64{first.ID, second.ID}) || exists(dir(first)) || exists(dir(second)) {
		t.Fatalf("cleanup after 7 days: %v %v", removed, err)
	}
	if !exists(orphan) || !exists(junk) {
		t.Fatal("cleanup removed a directory of no known record")
	}
}
