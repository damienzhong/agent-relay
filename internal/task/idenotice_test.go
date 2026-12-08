package task

import (
	"testing"
)

// Guard: the same IDE event delivered three times at once is recorded once;
// a different reply in the same session is recorded again.
func TestIDENoticeDedup(t *testing.T) {
	e := newEnv(t)
	firsts := make([]bool, 3)
	ids := make([]int64, 3)
	errs := parallel(3, func(i int) error {
		var err error
		ids[i], firsts[i], err = e.s.NoteIDEReply(e.ctx, IDEReply{SessionID: "ide-session-1", Reply: "synthetic reply", WorkspaceID: wsGit})
		return err
	})
	n := 0
	for i, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
		if firsts[i] {
			n++
		}
		if ids[i] != ids[0] {
			t.Fatalf("ids %v", ids)
		}
	}
	if n != 1 {
		t.Fatalf("first=%d, want 1", n)
	}
	if _, first, err := e.s.NoteIDEReply(e.ctx, IDEReply{SessionID: "ide-session-1", Reply: "another reply"}); err != nil || !first {
		t.Fatalf("changed reply: %v %v", first, err)
	}
	if c := e.count(t, `SELECT COUNT(*) FROM ide_notice`); c != 2 {
		t.Fatalf("notices=%d", c)
	}
	if c := e.count(t, `SELECT COUNT(*) FROM ide_notice WHERE dedup_key LIKE '%synthetic%'`); c != 0 {
		t.Fatal("reply text stored in the dedup key")
	}
}
