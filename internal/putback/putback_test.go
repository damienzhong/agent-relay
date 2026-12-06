package putback

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentrelay/internal/task"
)

// Guard (design「数据模型」, put-back decision): two button callbacks and a
// "放回" reply at once make one put_back record, and each file is written
// into the workspace once.
func TestConcurrentDecisionsWriteOnce(t *testing.T) {
	for iter := 0; iter < 5; iter++ {
		f := newFixture(t)
		ref := f.open(ws1ID)
		write(t, ref.files+"/a.txt", "alpha by AI\n")
		write(t, ref.files+"/new.txt", "new\n")
		remove(t, ref.files+"/b.txt")
		if st := f.done(ref); st != task.PutBackOffered {
			t.Fatalf("offer %s", st)
		}
		var mu sync.Mutex
		writes := map[string]int{}
		f.svc.hook = func(stage, path string) {
			if stage == "renamed" {
				mu.Lock()
				writes[path]++
				mu.Unlock()
			}
		}
		sources := []string{"button", "button", "reply"}
		outs := make([]Outcome, len(sources))
		var applied atomic.Int32
		errs := parallel(len(sources), func(i int) error {
			round := ref.round
			if sources[i] == "reply" {
				round = 0
			}
			r, err := f.request(ref, sources[i], round)
			if err != nil || !r.Applied {
				return err
			}
			applied.Add(1)
			outs[i], err = f.svc.Run(f.ctx, r.PutBackID)
			return err
		})
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		if applied.Load() != 1 {
			t.Fatalf("applied %d times", applied.Load())
		}
		if n := f.count(`SELECT COUNT(*) FROM put_back`); n != 1 {
			t.Fatalf("put_back rows=%d", n)
		}
		want := map[string]int{"a.txt": 1, "b.txt": 1, "new.txt": 1}
		if !mapsEqual(writes, want) {
			t.Fatalf("writes %v, want %v", writes, want)
		}
		if read(t, f.ws+"/a.txt") != "alpha by AI\n" || read(t, f.ws+"/new.txt") != "new\n" || exists(f.ws+"/b.txt") {
			t.Fatal("workspace not as put back")
		}
		if st := f.str(`SELECT put_back_state FROM task WHERE id=?`, ref.id); st != task.PutBackDone {
			t.Fatalf("task state %s", st)
		}
	}
}

func mapsEqual(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// Guard (per-workspace lock): two tasks change the same file and are put
// back at once. The first writes it; the second finds the workspace no
// longer as its base/ and gets a conflict (and a conflict card) on that
// file, while its other file is written. The hook holds the first one with
// its new a.txt ready to be renamed into place, long enough for the second
// to get that far too if the lock did not keep it out: the check just
// before each write cannot see a rename that has not happened yet.
func TestTwoTasksSameFileLaterOneConflicts(t *testing.T) {
	f := newFixture(t)
	t1, t2 := f.open(ws1ID), f.open(ws1ID)
	write(t, t1.files+"/a.txt", "alpha by task 1\n")
	write(t, t1.files+"/one.txt", "one\n")
	write(t, t2.files+"/a.txt", "alpha by task 2\n")
	write(t, t2.files+"/two.txt", "two\n")
	f.done(t1)
	f.done(t2)
	var placed atomic.Int32
	f.svc.hook = func(stage, path string) {
		if stage != "placed" || path != "a.txt" {
			return
		}
		placed.Add(1)
		for deadline := time.Now().Add(300 * time.Millisecond); placed.Load() < 2 && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
		}
	}
	refs := []taskRef{t1, t2}
	outs := make([]Outcome, 2)
	errs := parallel(2, func(i int) error {
		var err error
		outs[i], err = f.putBack(refs[i])
		return err
	})
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	first, second := 0, 1
	if outs[0].State != task.RecordDone {
		first, second = 1, 0
	}
	if outs[first].State != task.RecordDone || outs[second].State != task.RecordWaitingChoice {
		t.Fatalf("states %s and %s, want one done and one waiting for a choice", outs[0].State, outs[1].State)
	}
	if c := outs[second].Conflicts; len(c) != 1 || c[0].Path != "a.txt" || !c[0].Exists || c[0].ModTime.IsZero() {
		t.Fatalf("conflict card %+v", c)
	}
	if got, want := read(t, f.ws+"/a.txt"), []string{"alpha by task 1\n", "alpha by task 2\n"}[first]; got != want {
		t.Fatalf("a.txt %q, want the first put-back's %q", got, want)
	}
	if read(t, f.ws+"/one.txt") != "one\n" || read(t, f.ws+"/two.txt") != "two\n" {
		t.Fatal("the other files were not written")
	}
	if got := f.fileStates(outs[second].ID); !slices.Contains([]string{"a.txt=conflict one.txt=written", "a.txt=conflict two.txt=written"}, got) {
		t.Fatalf("files %s", got)
	}
}

// Guard (hash before writing): a file changed on the computer after the
// copy is not overwritten; it is a conflict and the other files are
// written. "都保留我的" keeps it, the AI version leaves the pending list
// and the task is partly done.
func TestWorkspaceEditBecomesConflict(t *testing.T) {
	f := newFixture(t)
	ref := f.open(ws1ID)
	write(t, f.ws+"/a.txt", "alpha edited on the computer\n")
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	write(t, ref.files+"/docs/c.md", "charlie by AI\n")
	remove(t, ref.files+"/old/e.txt")
	f.done(ref)
	out := f.mustPutBack(ref)
	if out.State != task.RecordWaitingChoice || len(out.Conflicts) != 1 || out.Conflicts[0].Path != "a.txt" ||
		out.Conflicts[0].Change != "modified" || !slices.Equal(out.Written, []string{"docs/c.md", "old/e.txt"}) {
		t.Fatalf("outcome %+v", out)
	}
	if read(t, f.ws+"/a.txt") != "alpha edited on the computer\n" || read(t, f.ws+"/docs/c.md") != "charlie by AI\n" || exists(f.ws+"/old/e.txt") {
		t.Fatal("workspace")
	}
	if got := f.fileStates(out.ID); got != "a.txt=conflict docs/c.md=written old/e.txt=written" {
		t.Fatalf("files %s", got)
	}
	// While the conflict waits, the record is reported as it is and a second
	// put-back is refused.
	if again, err := f.svc.Run(f.ctx, out.ID); err != nil || again.State != task.RecordWaitingChoice || len(again.Conflicts) != 1 {
		t.Fatalf("report %+v %v", again, err)
	}
	if _, err := f.putBack(ref); !errors.Is(err, task.ErrChoicePending) {
		t.Fatalf("second put back: %v", err)
	}
	done := f.choose(out.ID, task.ChoiceMine)
	if done.State != task.RecordDone || done.TaskState != task.PutBackPartlyDone || !slices.Equal(done.Kept, []string{"a.txt"}) {
		t.Fatalf("after the choice %+v", done)
	}
	if read(t, f.ws+"/a.txt") != "alpha edited on the computer\n" || read(t, ref.files+"/a.txt") != "alpha by AI\n" {
		t.Fatal("kept file or the copy changed")
	}
	if p := f.pending(ref); len(p) != 0 {
		t.Fatalf("pending %v", p)
	}
}

// A safe file the owner changes after the comparison, before it is
// written, is not overwritten: it becomes a conflict.
func TestSafeFileChangedBeforeWriteBecomesConflict(t *testing.T) {
	f := newFixture(t)
	ref := f.open(ws1ID)
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	write(t, ref.files+"/b.txt", "bravo by AI\n")
	f.done(ref)
	f.svc.hook = func(stage, _ string) {
		if stage == "planned" {
			write(t, f.ws+"/b.txt", "bravo edited during the put-back\n")
		}
	}
	out := f.mustPutBack(ref)
	if out.State != task.RecordWaitingChoice || len(out.Conflicts) != 1 || out.Conflicts[0].Path != "b.txt" ||
		!slices.Equal(out.Written, []string{"a.txt"}) {
		t.Fatalf("outcome %+v", out)
	}
	if read(t, f.ws+"/b.txt") != "bravo edited during the put-back\n" || read(t, f.ws+"/a.txt") != "alpha by AI\n" {
		t.Fatal("workspace")
	}
	if got := f.fileStates(out.ID); got != "a.txt=written b.txt=conflict" {
		t.Fatalf("files %s", got)
	}
}

// The same with "都用 AI 改的": the workspace file is backed up again as it
// is when the owner chooses (edited a second time meanwhile), so an undo
// gives back that version.
func TestChooseAIBacksUpAgain(t *testing.T) {
	f := newFixture(t)
	ref := f.open(ws1ID)
	write(t, f.ws+"/a.txt", "alpha edited once\n")
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	write(t, ref.files+"/b.txt", "bravo by AI\n")
	f.done(ref)
	out := f.mustPutBack(ref)
	if out.State != task.RecordWaitingChoice {
		t.Fatalf("outcome %+v", out)
	}
	write(t, f.ws+"/a.txt", "alpha edited twice\n")
	done := f.choose(out.ID, task.ChoiceAI)
	if done.State != task.RecordDone || done.TaskState != task.PutBackDone || !slices.Equal(done.Written, []string{"a.txt", "b.txt"}) {
		t.Fatalf("after the choice %+v", done)
	}
	if read(t, f.ws+"/a.txt") != "alpha by AI\n" {
		t.Fatal("a.txt not written")
	}
	undo := f.mustUndo(ref)
	if undo.State != task.RecordDone || read(t, f.ws+"/a.txt") != "alpha edited twice\n" || read(t, f.ws+"/b.txt") != "bravo\n" {
		t.Fatalf("undo %+v", undo)
	}
	if n := f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type='put_back_choice' AND decision='ai'
		AND target='put_back files=2 conflicts=1'`); n != 1 {
		t.Fatalf("choice audit rows=%d", n)
	}
}

// Guard (/ws then put back): put-back writes the task's own workspace, not
// the chat's current one.
func TestPutBackWritesTheTasksWorkspace(t *testing.T) {
	f := newFixture(t)
	ref := f.open(ws1ID)
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	f.done(ref)
	other := tree(t, f.ws2)
	if _, err := f.store.SwitchWorkspace(f.ctx, task.CommandInput{DedupKey: newKey(), BindingID: bindingID}, ws2ID); err != nil {
		t.Fatal(err)
	}
	if out := f.mustPutBack(ref); out.State != task.RecordDone {
		t.Fatalf("outcome %+v", out)
	}
	if read(t, f.ws+"/a.txt") != "alpha by AI\n" {
		t.Fatal("the task's workspace was not written")
	}
	sameTree(t, "the other workspace", tree(t, f.ws2), other)
}

// Guard: no put-back while a round is running or only queued (end to end,
// with the files): nothing is recorded or written.
func TestPutBackRefusedWhileRoundsPending(t *testing.T) {
	f := newFixture(t)
	ref := f.open(ws1ID)
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	f.done(ref)
	before := tree(t, f.ws)
	f.followUp(&ref)
	if _, err := f.putBack(ref); !errors.Is(err, task.ErrRoundInProgress) {
		t.Fatalf("running round: %v", err)
	}
	queued, err := f.store.Submit(f.ctx, task.MessageInput{DedupKey: newKey(), BindingID: bindingID, TaskID: ref.id, Prompt: "queued"})
	if err != nil || queued.RoundState != task.RoundQueued {
		t.Fatalf("queued: %+v %v", queued, err)
	}
	if _, err := f.store.PauseLine(f.ctx, 1, task.PauseLoginExpired); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.FinishRun(f.ctx, ref.run, task.FinishInput{State: task.RunSucceeded}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.putBack(ref); !errors.Is(err, task.ErrRoundInProgress) {
		t.Fatalf("queued round only: %v", err)
	}
	if n := f.count(`SELECT COUNT(*) FROM put_back`); n != 0 {
		t.Fatalf("put_back rows=%d", n)
	}
	sameTree(t, "workspace", tree(t, f.ws), before)
}

// Guard: once the workspace is removed its tasks neither put back nor undo.
func TestRemovedWorkspaceRefusesPutBackAndUndo(t *testing.T) {
	f := newFixture(t)
	ref := f.open(ws1ID)
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	f.done(ref)
	f.mustPutBack(ref)
	write(t, ref.files+"/b.txt", "bravo by AI\n")
	if _, err := f.store.SetPutBackOffer(f.ctx, ref.id, f.diff(ref)); err != nil {
		t.Fatal(err)
	}
	before := tree(t, f.ws)
	if err := f.store.RemoveWorkspace(f.ctx, ws1ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.putBack(ref); !errors.Is(err, task.ErrWorkspaceRemoved) {
		t.Fatalf("put back: %v", err)
	}
	if _, err := f.undo(ref); !errors.Is(err, task.ErrWorkspaceRemoved) {
		t.Fatalf("undo: %v", err)
	}
	if n := f.count(`SELECT COUNT(*) FROM put_back`); n != 1 {
		t.Fatalf("put_back rows=%d", n)
	}
	sameTree(t, "workspace", tree(t, f.ws), before)
}

// Workspaces nested in each other share the lock; others do not.
func TestLocksOverlap(t *testing.T) {
	var l locks
	unlock := l.lock("/Users/x/Notes")
	for _, c := range []struct {
		path    string
		blocked bool
	}{
		{"/Users/x/Notes", true},
		{"/users/x/notes/work", true},
		{"/Users/x", true},
		{"/Users/x/Notes2", false},
		{"/Users/y", false},
	} {
		got := make(chan struct{})
		go func() {
			l.lock(c.path)()
			close(got)
		}()
		select {
		case <-got:
			if c.blocked {
				t.Errorf("%s was not blocked", c.path)
			}
		case <-time.After(100 * time.Millisecond):
			if !c.blocked {
				t.Errorf("%s was blocked", c.path)
			}
		}
	}
	unlock()
	unlock() // a second call does nothing
	if u := l.lock("/Users/x/Notes/work"); u != nil {
		u()
	}
}
