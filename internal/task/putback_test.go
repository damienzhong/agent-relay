package task

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// plainTaskDone runs one round of a task in the plain workspace to the end
// and offers its changes (task 6 sets offered after computing the diff).
func (e *env) plainTaskDone(t *testing.T) Intake {
	t.Helper()
	if _, err := e.s.SwitchWorkspace(e.ctx, CommandInput{DedupKey: newKey(), BindingID: larkKiro}, wsPlain); err != nil {
		t.Fatal(err)
	}
	in := e.submit(t, MessageInput{BindingID: larkKiro})
	e.claim(t, in.RunID)
	e.finish(t, in.RunID, RunSucceeded)
	e.exec(t, `UPDATE task SET put_back_state='offered' WHERE id=?`, in.TaskID)
	return in
}

func putBack(key string, in Intake, source string, round int64) PutBackInput {
	return PutBackInput{DedupKey: key, BindingID: larkKiro, TaskID: in.TaskID, Source: source, RoundID: round}
}

// Guard: two button callbacks and a reply arriving together decide the put
// back once: one put_back row, task state requested.
func TestPutBackConcurrentDecisionsApplyOnce(t *testing.T) {
	for iter := 0; iter < 5; iter++ {
		e := newEnv(t)
		in := e.plainTaskDone(t)
		inputs := []PutBackInput{
			putBack(newKey(), in, "button", in.RoundID),
			putBack(newKey(), in, "button", in.RoundID),
			putBack(newKey(), in, "reply", 0),
		}
		results := make([]PutBackResult, len(inputs))
		errs := parallel(len(inputs), func(i int) error {
			var err error
			results[i], err = e.s.RequestPutBack(e.ctx, inputs[i])
			return err
		})
		applied := 0
		for i, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
			if results[i].Applied {
				applied++
			}
			if results[i].State != PutBackRequested {
				t.Fatalf("state %s", results[i].State)
			}
		}
		if applied != 1 {
			t.Fatalf("applied %d times", applied)
		}
		if n := e.count(t, `SELECT COUNT(*) FROM put_back WHERE task_id=? AND state='writing'`, in.TaskID); n != 1 {
			t.Fatalf("put_back rows=%d", n)
		}
		// A redelivered callback changes nothing.
		again, err := e.s.RequestPutBack(e.ctx, inputs[0])
		if err != nil || !again.Duplicate || again.Applied {
			t.Fatalf("redelivery %+v %v", again, err)
		}
	}
}

func TestPutBackRefusals(t *testing.T) {
	e := newEnv(t)
	gitTask := e.running(t, Kiro)
	e.finish(t, gitTask.RunID, RunSucceeded)
	if _, err := e.s.RequestPutBack(e.ctx, putBack(newKey(), gitTask, "reply", 0)); !errors.Is(err, ErrGitWorkspace) {
		t.Fatalf("git workspace: %v", err)
	}
	in := e.plainTaskDone(t)
	if _, err := e.s.RequestPutBack(e.ctx, PutBackInput{DedupKey: newKey(), BindingID: dingCodex, TaskID: in.TaskID, Source: "reply"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other chat: %v", err)
	}
	// Running and then queued-only rounds: "还在做".
	next := e.followUp(t, in.TaskID)
	if _, err := e.s.RequestPutBack(e.ctx, putBack(newKey(), in, "reply", 0)); !errors.Is(err, ErrRoundInProgress) {
		t.Fatalf("accepted round: %v", err)
	}
	e.claim(t, next.RunID)
	queued := e.followUp(t, in.TaskID)
	if _, err := e.s.PauseLine(e.ctx, lineKiro, PauseLoginExpired); err != nil {
		t.Fatal(err)
	}
	e.finish(t, next.RunID, RunSucceeded)
	if s := e.roundState(t, queued.RoundID); s != RoundQueued {
		t.Fatalf("queued %s", s)
	}
	// The line pause does not block put back decisions, only the queue does.
	if _, err := e.s.RequestPutBack(e.ctx, putBack(newKey(), in, "reply", 0)); !errors.Is(err, ErrRoundInProgress) {
		t.Fatalf("queued round: %v", err)
	}
	if _, err := e.s.Stop(e.ctx, StopInput{BindingID: larkKiro, TaskID: in.TaskID}); err != nil {
		t.Fatal(err)
	}
	// Only the latest round's card has a working button.
	if _, err := e.s.RequestPutBack(e.ctx, putBack(newKey(), in, "button", in.RoundID)); !errors.Is(err, ErrNotLatestRound) {
		t.Fatalf("older card: %v", err)
	}
	// "先不放", then a reply still puts back.
	if r, err := e.s.NotNow(e.ctx, putBack(newKey(), in, "button", queued.RoundID)); err != nil || !r.Applied || r.State != PutBackNotNow {
		t.Fatalf("not now: %+v %v", r, err)
	}
	r, err := e.s.RequestPutBack(e.ctx, putBack(newKey(), in, "reply", 0))
	if err != nil || !r.Applied || r.PutBackID == 0 {
		t.Fatalf("put back after not now: %+v %v", r, err)
	}
	// A conflict waiting for a choice blocks the next decision.
	e.exec(t, `UPDATE put_back SET state='waiting_choice' WHERE id=?`, r.PutBackID)
	e.exec(t, `UPDATE task SET put_back_state='offered' WHERE id=?`, in.TaskID)
	if _, err := e.s.RequestPutBack(e.ctx, putBack(newKey(), in, "reply", 0)); !errors.Is(err, ErrChoicePending) {
		t.Fatalf("pending choice: %v", err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type='put_back_requested'`); n != 1 {
		t.Fatalf("put_back_requested audits=%d", n)
	}
}

// Guard: once the workspace is removed, its tasks can neither put back nor
// continue.
func TestRemovedWorkspaceRefusesPutBackAndFollowUp(t *testing.T) {
	e := newEnv(t)
	in := e.plainTaskDone(t)
	if err := e.s.RemoveWorkspace(e.ctx, wsPlain); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.RequestPutBack(e.ctx, putBack(newKey(), in, "button", in.RoundID)); !errors.Is(err, ErrWorkspaceRemoved) {
		t.Fatalf("put back: %v", err)
	}
	if _, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, TaskID: in.TaskID, Prompt: "p"}); !errors.Is(err, ErrWorkspaceRemoved) {
		t.Fatalf("follow-up: %v", err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM put_back`); n != 0 {
		t.Fatalf("put_back rows=%d", n)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM round WHERE task_id=?`, in.TaskID); n != 1 {
		t.Fatalf("rounds=%d", n)
	}
	if s := e.str(t, `SELECT put_back_state FROM task WHERE id=?`, in.TaskID); s != PutBackOffered {
		t.Fatalf("put back state %s", s)
	}
}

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

// Guard: audit rows cannot be updated; the purge deletes whole rows older
// than 90 days and leaves newer rows untouched.
func TestAuditAppendOnlyAndPurge(t *testing.T) {
	e := newEnv(t)
	now := e.clock.Now()
	for _, age := range []time.Duration{91 * 24 * time.Hour, 90*24*time.Hour + time.Millisecond, 90 * 24 * time.Hour, 89 * 24 * time.Hour, 0} {
		if err := e.s.AppendAudit(e.ctx, AuditEvent{At: now.Add(-age), Type: "action_judged", Channel: "lark", BindingID: larkKiro,
			TaskNumber: 7, Level: "ask", RuleID: "deps.add", Target: "go get", Decision: "approved", DecisionSource: "button"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.Exec(`UPDATE audit_event SET decision='declined'`); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("update: %v", err)
	}
	n, err := e.s.PurgeAudit(e.ctx)
	if err != nil || n != 2 {
		t.Fatalf("purged %d err=%v", n, err)
	}
	cutoff := now.Add(-AuditRetention).UnixMilli()
	if c := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE at < ?`, cutoff); c != 0 {
		t.Fatalf("old rows left: %d", c)
	}
	// The kept rows are whole: every column still has its value.
	row := e.str(t, `SELECT group_concat(channel || binding_id || task_number || level || rule_id || target || decision || decision_source, '|')
		FROM audit_event`)
	want := strings.Repeat("lark17askdeps.addgo getapprovedbutton|", 3)
	if row != strings.TrimSuffix(want, "|") {
		t.Fatalf("kept rows %q", row)
	}
}

// The audit rows written by the transitions carry no message text.
func TestAuditHasNoMessageText(t *testing.T) {
	e := newEnv(t)
	marker := fmt.Sprintf("SYNTHETIC-MARKER-%d", time.Now().UnixNano())
	in := e.submit(t, MessageInput{BindingID: larkKiro, Prompt: "do " + marker, Slug: "do"})
	e.claim(t, in.RunID)
	id := e.askNew(t, in.RunID)
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	e.submit(t, MessageInput{BindingID: larkKiro, Prompt: "more " + marker})
	e.stop(t, in)
	if c := e.count(t, `SELECT COUNT(*) FROM audit_event`); c < 5 {
		t.Fatalf("audit rows=%d", c)
	}
	if c := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE COALESCE(target, '') || COALESCE(rule_id, '') || COALESCE(decision, '') LIKE ?`,
		"%"+marker+"%"); c != 0 {
		t.Fatal("message text in audit")
	}
}
