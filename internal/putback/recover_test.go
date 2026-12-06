package putback

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"

	"agentrelay/internal/task"
)

var errCrash = errors.New("simulated crash")

// crashTask makes a task whose put-back writes, in path order: a.txt
// (modified), b.txt (deleted), docs/c.md (modified), new/dir/n.txt (added,
// in directories the workspace lacks) and z.txt (added).
func crashTask(f *fixture) taskRef {
	t := f.t
	ref := f.open(ws1ID)
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	remove(t, ref.files+"/b.txt")
	write(t, ref.files+"/docs/c.md", "charlie by AI\n")
	write(t, ref.files+"/new/dir/n.txt", "new\n")
	write(t, ref.files+"/z.txt", "zulu\n")
	f.done(ref)
	return ref
}

// runUntilCrash runs record id with a hook that panics the k-th time stage
// is reached, as a process killed at that point.
func runUntilCrash(t *testing.T, s *Service, f *fixture, id int64, stage string, k int) {
	t.Helper()
	n := 0
	s.hook = func(st, _ string) {
		if st == stage {
			if n++; n == k {
				panic(errCrash)
			}
		}
	}
	defer func() {
		if v := recover(); v != errCrash {
			t.Fatalf("run ended with %v, want the simulated crash", v)
		}
		s.hook = nil
	}()
	s.Run(f.ctx, id)
}

// Guard (back up first, mark each written, restore by the marks): the
// process stops while writing the k-th file, with its temporary file in
// the workspace ("placed"), after renaming it but before marking it
// ("renamed"), or after marking it ("written"). After the restart the
// workspace is byte for byte as before, nothing is left in it, the record
// is rolled_back, the task offered, base/ as before and the task can be put
// back again.
func TestCrashMidWriteRollsBackOnRestart(t *testing.T) {
	for _, stage := range []string{"placed", "renamed", "written"} {
		for k := 1; k <= 4; k++ {
			t.Run(fmt.Sprintf("%s-%d", stage, k), func(t *testing.T) {
				f := newFixture(t)
				ref := crashTask(f)
				before, pending := tree(t, f.ws), f.pending(ref)
				r, err := f.request(ref, "button", ref.round)
				if err != nil {
					t.Fatal(err)
				}
				runUntilCrash(t, f.svc, f, r.PutBackID, stage, k)
				if st := f.str(`SELECT state FROM put_back WHERE id=?`, r.PutBackID); st != task.RecordWriting {
					t.Fatalf("after the crash %s", st)
				}

				restarted := f.newService()
				outs, err := restarted.Recover(f.ctx)
				if err != nil || len(outs) != 1 {
					t.Fatalf("recover %+v %v", outs, err)
				}
				if o := outs[0]; o.State != task.RecordRolledBack || o.TaskState != task.PutBackOffered || len(o.Unrestored) != 0 {
					t.Fatalf("recovered %+v", o)
				}
				sameTree(t, "workspace", tree(t, f.ws), before)
				if p := f.pending(ref); !slices.Equal(p, pending) {
					t.Fatalf("pending %v, want %v", p, pending)
				}
				if n := f.count(`SELECT COUNT(*) FROM put_back_file WHERE put_back_id=? AND state='written'`, r.PutBackID); n != 0 {
					t.Fatalf("%d files still written", n)
				}
				if n := f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type='put_back_rolled_back' AND decision='rolled_back'`); n != 1 {
					t.Fatalf("rolled back audits=%d", n)
				}
				f.svc = restarted
				if out := f.mustPutBack(ref); out.State != task.RecordDone || len(out.Written) != 5 {
					t.Fatalf("put back again %+v", out)
				}
			})
		}
	}
}

// The same when the process stops while writing the files the owner chose
// to overwrite: the safe files written before the conflict card are
// restored too.
func TestCrashDuringChosenWriteRollsBack(t *testing.T) {
	f := newFixture(t)
	ref := f.open(ws1ID)
	write(t, f.ws+"/docs/c.md", "charlie edited on the computer\n")
	write(t, f.ws+"/old/e.txt", "echo edited on the computer\n")
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	write(t, ref.files+"/docs/c.md", "charlie by AI\n")
	write(t, ref.files+"/old/e.txt", "echo by AI\n")
	f.done(ref)
	before := tree(t, f.ws)
	out := f.mustPutBack(ref)
	if out.State != task.RecordWaitingChoice || len(out.Conflicts) != 2 {
		t.Fatalf("outcome %+v", out)
	}
	// A restart while the card waits keeps it waiting.
	if outs, err := f.newService().Recover(f.ctx); err != nil || len(outs) != 0 {
		t.Fatalf("recover while waiting %+v %v", outs, err)
	}
	if r, err := f.store.ChoosePutBack(f.ctx, task.ChoiceInput{DedupKey: newKey(), BindingID: bindingID, PutBackID: out.ID,
		Choice: task.ChoiceAI, Source: "reply"}); err != nil || !r.Applied {
		t.Fatalf("choose %+v %v", r, err)
	}
	runUntilCrash(t, f.svc, f, out.ID, "written", 1)
	outs, err := f.newService().Recover(f.ctx)
	if err != nil || len(outs) != 1 || outs[0].State != task.RecordRolledBack {
		t.Fatalf("recover %+v %v", outs, err)
	}
	sameTree(t, "workspace", tree(t, f.ws), before)
}

// Guard (write error): a write that fails restores what the record wrote
// and ends it failed; the task is offered again.
func TestWriteErrorRestoresAndFails(t *testing.T) {
	f := newFixture(t)
	write(t, f.ws+"/zz/locked/f.txt", "locked\n")
	ageTree(t, f.ws)
	ref := f.open(ws1ID)
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	write(t, ref.files+"/docs/new.md", "new\n")
	write(t, ref.files+"/new/n.txt", "new\n")
	write(t, ref.files+"/zz/locked/f.txt", "unlocked by AI\n")
	f.done(ref)
	pending := f.pending(ref)
	if err := os.Chmod(f.ws+"/zz/locked", 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(f.ws+"/zz/locked", 0o755) })
	before := tree(t, f.ws)
	out, err := f.putBack(ref)
	if err != nil {
		t.Fatal(err)
	}
	if out.State != task.RecordFailed || out.TaskState != task.PutBackOffered || out.Cause == nil || len(out.Written) != 0 {
		t.Fatalf("outcome %+v", out)
	}
	sameTree(t, "workspace", tree(t, f.ws), before)
	if p := f.pending(ref); !slices.Equal(p, pending) {
		t.Fatalf("pending %v, want %v", p, pending)
	}
	if got := f.fileStates(out.ID); got != "a.txt=restored docs/new.md=restored new/n.txt=restored zz/locked/f.txt=safe" {
		t.Fatalf("files %s", got)
	}
	if n := f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type='put_back_rolled_back' AND decision='failed'
		AND target='put_back files=4 conflicts=0'`); n != 1 {
		t.Fatalf("failed audits=%d", n)
	}
}

// A file the owner changes again after the interrupted write is left as it
// is and reported.
func TestRecoverLeavesFilesChangedAfterTheWrite(t *testing.T) {
	f := newFixture(t)
	ref := crashTask(f)
	r, err := f.request(ref, "reply", 0)
	if err != nil {
		t.Fatal(err)
	}
	runUntilCrash(t, f.svc, f, r.PutBackID, "written", 3)
	write(t, f.ws+"/a.txt", "alpha edited after the crash\n")
	outs, err := f.newService().Recover(f.ctx)
	if err != nil || len(outs) != 1 || !slices.Equal(outs[0].Unrestored, []string{"a.txt"}) {
		t.Fatalf("recover %+v %v", outs, err)
	}
	if read(t, f.ws+"/a.txt") != "alpha edited after the crash\n" || read(t, f.ws+"/b.txt") != "bravo\n" || read(t, f.ws+"/docs/c.md") != "charlie\n" {
		t.Fatal("workspace")
	}
	if got := f.fileStates(r.PutBackID); got != "a.txt=written b.txt=restored docs/c.md=restored new/dir/n.txt=safe z.txt=safe" {
		t.Fatalf("files %s", got)
	}
	// base/ is back for every file, so the change is pending again.
	if p := f.pending(ref); !slices.Contains(p, "modified a.txt") {
		t.Fatalf("pending %v", p)
	}
}
