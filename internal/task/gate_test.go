package task

import (
	"errors"
	"testing"
)

func (e *env) setIntake(t *testing.T, paused bool) {
	t.Helper()
	if _, err := e.s.SetIntake(e.ctx, IntakeInput{DedupKey: newKey(), BindingID: larkKiro, Paused: paused, Source: IntakeFromCommand}); err != nil {
		t.Fatal(err)
	}
}

// Guard: a message refused while intake is paused stays refused when the
// platform redelivers it after /resume; running rounds are not affected.
func TestIntakePausedRefusalSurvivesResume(t *testing.T) {
	e := newEnv(t)
	busy := e.running(t, Kiro)
	e.setIntake(t, true)
	key, fkey := newKey(), newKey()
	if out, err := e.s.Submit(e.ctx, MessageInput{DedupKey: key, BindingID: dingCodex, Prompt: "p"}); !errors.Is(err, ErrIntakePaused) || out.Result != ResultRefused {
		t.Fatalf("paused new task: %+v %v", out, err)
	}
	if out, err := e.s.Submit(e.ctx, MessageInput{DedupKey: fkey, BindingID: larkKiro, Prompt: "p"}); !errors.Is(err, ErrIntakePaused) || out.RoundID != 0 {
		t.Fatalf("paused follow-up: %+v %v", out, err)
	}
	if _, err := e.s.ImportSession(e.ctx, ImportInput{DedupKey: newKey(), BindingID: larkKiro, WorkspaceID: wsGit, SourceSessionID: "s"}); !errors.Is(err, ErrIntakePaused) {
		t.Fatalf("paused /use: %v", err)
	}
	if f := e.finish(t, busy.RunID, RunSucceeded); f.RoundState != RoundDone {
		t.Fatalf("running round while paused: %+v", f)
	}
	if s := e.str(t, `SELECT result FROM inbound_event WHERE dedup_key=?`, key); s != ResultRefused {
		t.Fatalf("event result %s", s)
	}
	e.setIntake(t, false)
	for _, k := range []string{key, fkey} {
		out, err := e.s.Submit(e.ctx, MessageInput{DedupKey: k, BindingID: larkKiro, Prompt: "p"})
		if err != nil || !out.Duplicate || out.Result != ResultRefused || out.TaskID != 0 || out.RoundID != 0 {
			t.Fatalf("redelivered refused message: %+v err=%v", out, err)
		}
	}
	if n := e.count(t, `SELECT COUNT(*) FROM task`); n != 1 {
		t.Fatalf("tasks=%d", n)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM round`); n != 1 {
		t.Fatalf("rounds=%d", n)
	}
	if out := e.submit(t, MessageInput{BindingID: dingCodex}); !out.NewTask {
		t.Fatalf("new message after resume: %+v", out)
	}
	if s := e.str(t, `SELECT state || '/' || source FROM intake_state`); s != "open/command" {
		t.Fatalf("intake_state %s", s)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type IN ('intake_paused', 'intake_resumed') AND channel='lark'`); n != 2 {
		t.Fatalf("intake audits=%d", n)
	}
	// A redelivered /pause after /resume does not pause again.
	var pauseKey = newKey()
	if changed, err := e.s.SetIntake(e.ctx, IntakeInput{DedupKey: pauseKey, BindingID: larkKiro, Paused: true, Source: IntakeFromCommand}); err != nil || !changed {
		t.Fatalf("pause: %v %v", changed, err)
	}
	e.setIntake(t, false)
	if changed, err := e.s.SetIntake(e.ctx, IntakeInput{DedupKey: pauseKey, BindingID: larkKiro, Paused: true, Source: IntakeFromCommand}); err != nil || changed {
		t.Fatalf("redelivered /pause: %v %v", changed, err)
	}
	if s := e.str(t, `SELECT state FROM intake_state`); s != "open" {
		t.Fatalf("intake %s after redelivered /pause", s)
	}
}

// Guard: a paused line refuses new tasks and follow-ups, keeps queued rounds
// queued when the running round ends, and promotes them when it resumes.
func TestLinePausedQueuedRoundsWaitForResume(t *testing.T) {
	e := newEnv(t)
	first := e.running(t, Kiro)
	queued := e.followUp(t, first.TaskID)
	other := e.running(t, Codex) // another line keeps working
	if ok, err := e.s.PauseLine(e.ctx, lineKiro, PauseLoginExpired); err != nil || !ok {
		t.Fatalf("pause: %v %v", ok, err)
	}
	if ok, _ := e.s.PauseLine(e.ctx, lineKiro, PauseDependencyMissing); ok {
		t.Fatal("pausing a paused line changed it")
	}
	if f := e.finish(t, first.RunID, RunSucceeded); f.Next.RoundID != 0 {
		t.Fatalf("queued round promoted on a paused line: %+v", f.Next)
	}
	if s := e.roundState(t, queued.RoundID); s != RoundQueued {
		t.Fatalf("queued round %s", s)
	}
	for _, in := range []MessageInput{
		{DedupKey: newKey(), BindingID: larkKiro, Prompt: "p"},
		{DedupKey: newKey(), BindingID: larkKiro, Prompt: "p", ForceNew: true},
	} {
		out, err := e.s.Submit(e.ctx, in)
		if !errors.Is(err, ErrLinePaused) || out.Result != ResultRefused || out.PauseReason != PauseLoginExpired {
			t.Fatalf("message on paused line: %+v %v", out, err)
		}
	}
	if out := e.followUp(t, other.TaskID); out.RoundState != RoundQueued {
		t.Fatalf("other line refused: %+v", out)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM run WHERE task_id=? AND state='pending'`, first.TaskID); n != 0 {
		t.Fatal("run started on a paused line")
	}
	// The pause survives a restart: it is only in the database.
	s2 := New(e.db, e.clock.Now)
	res, err := s2.ResumeLine(e.ctx, lineKiro)
	if err != nil || !res.Changed || len(res.Runs) != 1 {
		t.Fatalf("resume: %+v %v", res, err)
	}
	if s := e.roundState(t, queued.RoundID); s != RoundAccepted {
		t.Fatalf("after resume: %s", s)
	}
	if again, _ := s2.ResumeLine(e.ctx, lineKiro); again.Changed {
		t.Fatal("second resume changed the line")
	}
	if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type IN ('line_paused', 'line_resumed') AND target='login_expired'`); n != 2 {
		t.Fatalf("line audits=%d", n)
	}
}

// Guard: a workspace kind the executor never passed a real run on takes no
// tasks until it is verified.
func TestUnverifiedKindTakesNoTask(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `UPDATE executor_profile SET plain_run_check='unverified' WHERE id=?`, profileKiro)
	if _, err := e.s.SwitchWorkspace(e.ctx, CommandInput{DedupKey: newKey(), BindingID: larkKiro}, wsPlain); err != nil {
		t.Fatal(err)
	}
	key := newKey()
	out, err := e.s.Submit(e.ctx, MessageInput{DedupKey: key, BindingID: larkKiro, Prompt: "p"})
	if !errors.Is(err, ErrKindUnverified) || out.Result != ResultRefused || out.WorkspaceID != wsPlain {
		t.Fatalf("%+v %v", out, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM task`); n != 0 {
		t.Fatalf("tasks=%d", n)
	}
	if n := e.count(t, `SELECT new_task_next FROM chat_state WHERE binding_id=?`, larkKiro); n != 1 {
		t.Fatal("refused message consumed the /ws flag")
	}
	if err := e.s.SetRunCheck(e.ctx, profileKiro, KindPlain, true); err != nil {
		t.Fatal(err)
	}
	if out := e.submit(t, MessageInput{BindingID: larkKiro}); !out.NewTask || out.WorkspaceID != wsPlain {
		t.Fatalf("after verification: %+v", out)
	}
	// A git workspace verification failure does not affect plain.
	if err := e.s.SetRunCheck(e.ctx, profileKiro, KindGit, false); err != nil {
		t.Fatal(err)
	}
	if out := e.submit(t, MessageInput{BindingID: larkKiro, ForceNew: true}); !out.NewTask {
		t.Fatalf("plain after git failed: %+v", out)
	}
}

// Guard (follow-up part): a task whose workspace was removed takes no
// follow-up; the chat moves to the first remaining workspace and its next
// message opens a new task there.
func TestRemovedWorkspaceRefusesFollowUp(t *testing.T) {
	e := newEnv(t)
	old := e.running(t, Kiro)
	e.finish(t, old.RunID, RunSucceeded)
	if err := e.s.RemoveWorkspace(e.ctx, wsGit); err != nil {
		t.Fatal(err)
	}
	if err := e.s.RemoveWorkspace(e.ctx, wsGit); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second removal: %v", err)
	}
	out, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, TaskID: old.TaskID, Prompt: "p"})
	if !errors.Is(err, ErrWorkspaceRemoved) || out.Result != ResultRejected || out.RoundID != 0 || out.Number != old.Number {
		t.Fatalf("follow-up on removed workspace: %+v %v", out, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM round WHERE task_id=?`, old.TaskID); n != 1 {
		t.Fatalf("rounds=%d", n)
	}
	next := e.submit(t, MessageInput{BindingID: larkKiro})
	if !next.NewTask || next.WorkspaceID != wsPlain {
		t.Fatalf("next message: %+v", next)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM workspace WHERE id=? AND removed_at IS NOT NULL`, wsGit); n != 1 {
		t.Fatal("removed_at not set")
	}
}
