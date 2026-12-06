package task

import (
	"errors"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/plaincopy"
)

// requested puts back a plain task whose round has ended and returns the
// writing record.
func (e *env) requested(t *testing.T, in Intake) int64 {
	t.Helper()
	r, err := e.s.RequestPutBack(e.ctx, putBack(newKey(), in, "reply", 0))
	if err != nil || !r.Applied {
		t.Fatalf("put back: %+v %v", r, err)
	}
	return r.PutBackID
}

func (e *env) register(t *testing.T, id int64, files ...PutBackFile) {
	t.Helper()
	if err := e.s.RegisterPutBackFiles(e.ctx, id, "/synthetic/data/putbacks/x", files); err != nil {
		t.Fatal(err)
	}
}

func (e *env) finishPutBack(t *testing.T, id int64, state string) string {
	t.Helper()
	got, err := e.s.FinishPutBack(e.ctx, id, state)
	if err != nil {
		t.Fatalf("finish %d as %s: %v", id, state, err)
	}
	return got
}

var (
	safeFile     = PutBackFile{Path: "a.txt", Change: "modified", BaseHash: "b0", BeforeHash: "b0", AfterHash: "a1", State: FileSafe}
	conflictFile = PutBackFile{Path: "c.txt", Change: "modified", BaseHash: "b0", BeforeHash: "u1", AfterHash: "a1", State: FileConflict}
)

func TestSetPutBackOffer(t *testing.T) {
	e := newEnv(t)
	in := e.plainTaskDone(t)
	link := plaincopy.Entry{Path: "link", Change: plaincopy.Added, Kind: plaincopy.Symlink}
	hook := plaincopy.Entry{Path: ".kiro/hooks/x.json", Change: plaincopy.Added, Kind: plaincopy.Regular}
	file := plaincopy.Entry{Path: "a.txt", Change: plaincopy.Modified, Kind: plaincopy.Regular, BaseKind: plaincopy.Regular}
	for _, c := range []struct {
		changes []plaincopy.Entry
		want    string
	}{
		{nil, PutBackNone},
		{[]plaincopy.Entry{link, hook}, PutBackNone},
		{[]plaincopy.Entry{link, file}, PutBackOffered},
	} {
		if got, err := e.s.SetPutBackOffer(e.ctx, in.TaskID, c.changes); err != nil || got != c.want {
			t.Fatalf("SetPutBackOffer(%v) = %q, %v; want %q", c.changes, got, err, c.want)
		}
	}
	if _, err := e.s.NotNow(e.ctx, putBack(newKey(), in, "reply", 0)); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.SetPutBackOffer(e.ctx, in.TaskID, []plaincopy.Entry{file}); got != PutBackOffered {
		t.Fatalf("after not now: %q", got)
	}
	// A live record keeps the state; FinishPutBack settles it.
	id := e.requested(t, in)
	if got, err := e.s.SetPutBackOffer(e.ctx, in.TaskID, nil); err != nil || got != PutBackRequested {
		t.Fatalf("during put back: %q %v", got, err)
	}
	e.register(t, id, conflictFile)
	if err := e.s.WaitPutBackChoice(e.ctx, id); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.SetPutBackOffer(e.ctx, in.TaskID, []plaincopy.Entry{file}); got != PutBackRequested {
		t.Fatalf("waiting for a choice: %q", got)
	}
	gitTask := e.running(t, Codex) // the Codex chat is still on the git workspace
	e.finish(t, gitTask.RunID, RunSucceeded)
	if _, err := e.s.SetPutBackOffer(e.ctx, gitTask.TaskID, []plaincopy.Entry{file}); !errors.Is(err, ErrGitWorkspace) {
		t.Fatalf("git task: %v", err)
	}
}

func TestFinishPutBackSettlesTaskState(t *testing.T) {
	e := newEnv(t)
	in := e.plainTaskDone(t)
	id := e.requested(t, in)
	e.register(t, id, safeFile)
	if err := e.s.UpdatePutBackFile(e.ctx, id, "a.txt", FileSafe, FileWritten, nil); err != nil {
		t.Fatal(err)
	}
	// Only a writing record can change files or end; it ends once.
	if err := e.s.WaitPutBackChoice(e.ctx, id); !errors.Is(err, ErrConflict) {
		t.Fatalf("wait without conflicts: %v", err)
	}
	if got := e.finishPutBack(t, id, RecordDone); got != PutBackDone {
		t.Fatalf("done: %q", got)
	}
	if _, err := e.s.FinishPutBack(e.ctx, id, RecordFailed); !errors.Is(err, ErrConflict) {
		t.Fatalf("second finish: %v", err)
	}
	if err := e.s.UpdatePutBackFile(e.ctx, id, "a.txt", FileWritten, FileRestored, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("file of a done record: %v", err)
	}
	rec, files, err := e.s.LoadPutBack(e.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != RecordDone || !rec.DoneAt.Equal(e.clock.Now()) || !rec.UndoDeadline.Equal(e.clock.Now().Add(UndoWindow)) ||
		len(files) != 1 || files[0].State != FileWritten {
		t.Fatalf("record %+v files %+v", rec, files)
	}

	// The owner keeps a file: partly_done. A failed or rolled back put-back
	// returns the task to offered.
	e.exec(t, `UPDATE task SET put_back_state='offered' WHERE id=?`, in.TaskID)
	id = e.requested(t, in)
	e.register(t, id, conflictFile)
	if err := e.s.WaitPutBackChoice(e.ctx, id); err != nil {
		t.Fatal(err)
	}
	if r, err := e.s.ChoosePutBack(e.ctx, ChoiceInput{DedupKey: newKey(), BindingID: larkKiro, PutBackID: id, Choice: ChoiceMine, Source: "button"}); err != nil || !r.Applied {
		t.Fatalf("choose: %+v %v", r, err)
	}
	if err := e.s.UpdatePutBackFile(e.ctx, id, "c.txt", FileConflict, FileKeptMine, nil); err != nil {
		t.Fatal(err)
	}
	if got := e.finishPutBack(t, id, RecordDone); got != PutBackPartlyDone {
		t.Fatalf("kept: %q", got)
	}
	for _, st := range []string{RecordFailed, RecordRolledBack} {
		e.exec(t, `UPDATE task SET put_back_state='offered' WHERE id=?`, in.TaskID)
		id = e.requested(t, in)
		e.register(t, id, safeFile)
		if got := e.finishPutBack(t, id, st); got != PutBackOffered {
			t.Fatalf("%s: %q", st, got)
		}
	}

	// A round that ended while the record was live: offered after it.
	e.exec(t, `UPDATE task SET put_back_state='offered' WHERE id=?`, in.TaskID)
	id = e.requested(t, in)
	next := e.followUp(t, in.TaskID)
	e.claim(t, next.RunID)
	e.finish(t, next.RunID, RunSucceeded)
	if got := e.finishPutBack(t, id, RecordDone); got != PutBackOffered {
		t.Fatalf("newer round: %q", got)
	}

	types := e.str(t, `SELECT group_concat(row, ' | ') FROM (SELECT event_type || ':' || decision || ':' || target AS row
		FROM audit_event WHERE event_type IN ('put_back_choice', 'put_back_done', 'put_back_rolled_back', 'undo_done') ORDER BY id)`)
	want := "put_back_done:done:put_back files=1 conflicts=0 | put_back_choice:mine:put_back files=1 conflicts=1 | " +
		"put_back_done:partly_done:put_back files=1 conflicts=1 | put_back_rolled_back:failed:put_back files=1 conflicts=0 | " +
		"put_back_rolled_back:rolled_back:put_back files=1 conflicts=0 | put_back_done:done:put_back files=0 conflicts=0"
	if types != want {
		t.Fatalf("audit\n%s\nwant\n%s", types, want)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE target LIKE '%.txt%'`); n != 0 {
		t.Fatal("file names in the audit")
	}
}

// Guard: two buttons and a reply choosing at once apply one choice.
func TestChoosePutBackAppliesOnce(t *testing.T) {
	for iter := 0; iter < 5; iter++ {
		e := newEnv(t)
		in := e.plainTaskDone(t)
		id := e.requested(t, in)
		e.register(t, id, safeFile, conflictFile)
		if err := e.s.WaitPutBackChoice(e.ctx, id); err != nil {
			t.Fatal(err)
		}
		inputs := []ChoiceInput{
			{DedupKey: newKey(), BindingID: larkKiro, PutBackID: id, Choice: ChoiceAI, Source: "button"},
			{DedupKey: newKey(), BindingID: larkKiro, PutBackID: id, Choice: ChoiceMine, Source: "button"},
			{DedupKey: newKey(), BindingID: larkKiro, PutBackID: id, Choice: ChoiceAI, Source: "reply"},
		}
		results := make([]ChoiceResult, len(inputs))
		errs := parallel(len(inputs), func(i int) error {
			var err error
			results[i], err = e.s.ChoosePutBack(e.ctx, inputs[i])
			return err
		})
		applied := -1
		for i, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
			if results[i].Applied {
				if applied >= 0 {
					t.Fatalf("applied twice: %+v", results)
				}
				applied = i
			}
		}
		if applied < 0 {
			t.Fatal("no choice applied")
		}
		if got := e.str(t, `SELECT choice FROM put_back WHERE id=?`, id); got != inputs[applied].Choice {
			t.Fatalf("choice %q, applied %+v", got, inputs[applied])
		}
		again, err := e.s.ChoosePutBack(e.ctx, inputs[applied])
		if err != nil || !again.Duplicate || again.Applied {
			t.Fatalf("redelivery %+v %v", again, err)
		}
		if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type='put_back_choice'`); n != 1 {
			t.Fatalf("choice audits=%d", n)
		}
		other := ChoiceInput{DedupKey: newKey(), BindingID: dingCodex, PutBackID: id, Choice: ChoiceAI, Source: "reply"}
		if _, err := e.s.ChoosePutBack(e.ctx, other); !errors.Is(err, ErrNotFound) {
			t.Fatalf("other chat: %v", err)
		}
	}
}

func TestRequestUndo(t *testing.T) {
	e := newEnv(t)
	in := e.plainTaskDone(t)
	undo := func(round int64) (UndoResult, error) {
		return e.s.RequestUndo(e.ctx, UndoInput{DedupKey: newKey(), BindingID: larkKiro, TaskID: in.TaskID, Source: "reply", RoundID: round})
	}
	if _, err := undo(0); !errors.Is(err, ErrNothingToUndo) {
		t.Fatalf("nothing put back: %v", err)
	}
	id := e.requested(t, in)
	e.register(t, id, safeFile)
	if _, err := undo(0); !errors.Is(err, ErrPutBackBusy) {
		t.Fatalf("put back being written: %v", err)
	}
	e.finishPutBack(t, id, RecordDone)
	if _, err := e.s.RequestUndo(e.ctx, UndoInput{DedupKey: newKey(), BindingID: dingCodex, TaskID: in.TaskID, Source: "reply"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other chat: %v", err)
	}

	// A later round and its card: the undo still targets this put-back,
	// and a put-back request waits until the undo ends.
	next := e.followUp(t, in.TaskID)
	e.claim(t, next.RunID)
	e.finish(t, next.RunID, RunSucceeded)
	e.exec(t, `UPDATE task SET put_back_state='offered' WHERE id=?`, in.TaskID)
	r, err := undo(next.RoundID)
	if err != nil || !r.Applied || r.UndoOf != id {
		t.Fatalf("undo: %+v %v", r, err)
	}
	if _, err := e.s.RequestPutBack(e.ctx, putBack(newKey(), in, "reply", 0)); !errors.Is(err, ErrPutBackBusy) {
		t.Fatalf("put back during the undo: %v", err)
	}
	if _, err := undo(0); !errors.Is(err, ErrPutBackBusy) {
		t.Fatalf("second undo: %v", err)
	}
	e.register(t, r.PutBackID, PutBackFile{Path: "a.txt", Change: "modified", BaseHash: "a1", BeforeHash: "a1", AfterHash: "b0", State: FileSafe})
	if err := e.s.UpdatePutBackFile(e.ctx, r.PutBackID, "a.txt", FileSafe, FileWritten, nil); err != nil {
		t.Fatal(err)
	}
	if got := e.finishPutBack(t, r.PutBackID, RecordDone); got != PutBackOffered {
		t.Fatalf("after the undo: %q", got)
	}
	if _, err := undo(0); !errors.Is(err, ErrAlreadyUndone) {
		t.Fatalf("undone twice: %v", err)
	}

	// A new put-back from the newest card; "撤回" on the first card is too
	// old, "#n 撤回" works until the deadline.
	second := e.requested(t, in)
	e.finishPutBack(t, second, RecordDone)
	if _, err := undo(in.RoundID); !errors.Is(err, ErrUndoSuperseded) {
		t.Fatalf("older card: %v", err)
	}
	e.clock.Advance(UndoWindow + time.Millisecond)
	if _, err := undo(0); !errors.Is(err, ErrUndoExpired) {
		t.Fatalf("after 7 days: %v", err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM put_back WHERE kind='undo'`); n != 1 {
		t.Fatalf("undo records=%d", n)
	}
	if got := e.str(t, `SELECT group_concat(event_type, ' ') FROM audit_event WHERE event_type LIKE 'undo%'`); !strings.Contains(got, "undo_done") {
		t.Fatalf("undo audit %q", got)
	}
}

// Backups stay while a record is live, for UndoWindow after it ends, and
// while an undo reads them.
func TestPutBackBackupsInUse(t *testing.T) {
	e := newEnv(t)
	in := e.plainTaskDone(t)
	id := e.requested(t, in)
	e.register(t, id, safeFile)
	e.finishPutBack(t, id, RecordDone)
	e.clock.Advance(UndoWindow - time.Hour)
	r, err := e.s.RequestUndo(e.ctx, UndoInput{DedupKey: newKey(), BindingID: larkKiro, TaskID: in.TaskID, Source: "reply"})
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(2 * time.Hour)
	keep, maxID, err := e.s.PutBackBackupsInUse(e.ctx)
	if err != nil || !keep[id] || !keep[r.PutBackID] || maxID != r.PutBackID {
		t.Fatalf("live undo: %v %d %v", keep, maxID, err)
	}
	e.register(t, r.PutBackID)
	e.finishPutBack(t, r.PutBackID, RecordDone)
	keep, _, _ = e.s.PutBackBackupsInUse(e.ctx)
	if keep[id] || !keep[r.PutBackID] {
		t.Fatalf("after the undo: %v", keep)
	}
	e.clock.Advance(UndoWindow)
	if keep, _, _ = e.s.PutBackBackupsInUse(e.ctx); !keep[r.PutBackID] {
		t.Fatalf("exactly %v after the undo: %v", UndoWindow, keep)
	}
	e.clock.Advance(time.Millisecond)
	if keep, _, _ = e.s.PutBackBackupsInUse(e.ctx); len(keep) != 0 {
		t.Fatalf("later: %v", keep)
	}
}
