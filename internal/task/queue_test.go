package task

import (
	"errors"
	"testing"
)

// Guard: three follow-ups arriving concurrently while the task runs are all
// queued in arrival (commit) order, nobody is told "still in progress", and
// they run one by one: each round end promotes only the earliest queued one.
func TestConcurrentFollowUpsQueueAndRunInOrder(t *testing.T) {
	e := newEnv(t)
	first := e.running(t, Kiro)
	outs := make([]Intake, 3)
	errs := parallel(3, func(i int) error {
		var err error
		outs[i], err = e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, Prompt: "follow-up"})
		return err
	})
	for i, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
		if outs[i].RoundState != RoundQueued || outs[i].Result != ResultQueued || outs[i].RunID != 0 || outs[i].TaskID != first.TaskID {
			t.Fatalf("follow-up %d: %+v", i, outs[i])
		}
	}
	queued, err := queryIDsDB(e, `SELECT id FROM round WHERE task_id=? AND state='queued' ORDER BY id`, first.TaskID)
	if err != nil || len(queued) != 3 {
		t.Fatalf("queued=%v err=%v", queued, err)
	}
	runID := first.RunID
	for i, roundID := range queued {
		f := e.finish(t, runID, RunSucceeded)
		if f.Next.RoundID != roundID {
			t.Fatalf("step %d: promoted %+v, want round %d", i, f.Next, roundID)
		}
		if n := e.count(t, `SELECT COUNT(*) FROM round WHERE task_id=? AND state='accepted'`, first.TaskID); n != 1 {
			t.Fatalf("step %d: accepted rounds=%d", i, n)
		}
		if n := e.count(t, `SELECT COUNT(*) FROM round WHERE task_id=? AND state='queued'`, first.TaskID); n != len(queued)-i-1 {
			t.Fatalf("step %d: queued=%d", i, n)
		}
		if k := e.str(t, `SELECT kind FROM run WHERE id=?`, f.Next.RunID); k != RunKindResume {
			t.Fatalf("promoted run kind %s", k)
		}
		e.claim(t, f.Next.RunID)
		runID = f.Next.RunID
	}
	if f := e.finish(t, runID, RunSucceeded); f.Next.RoundID != 0 {
		t.Fatalf("nothing left to promote: %+v", f.Next)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM round WHERE task_id=? AND state='done'`, first.TaskID); n != 4 {
		t.Fatalf("done rounds=%d", n)
	}
}

// Arrival order with sequential messages: the promotion order is the order
// the messages came in, whatever their end state.
func TestQueuedRoundsPromotedOnAnyFinalState(t *testing.T) {
	e := newEnv(t)
	first := e.running(t, Codex)
	a, b := e.followUp(t, first.TaskID), e.followUp(t, first.TaskID)
	f := e.finish(t, first.RunID, RunFailed)
	if f.RoundState != RoundNotDone || f.RoundReason != ReasonFailed || f.Next.RoundID != a.RoundID {
		t.Fatalf("%+v", f)
	}
	e.claim(t, f.Next.RunID)
	f, err := e.s.FinishRun(e.ctx, f.Next.RunID, FinishInput{State: RunFailed, NeedsOwner: true})
	if err != nil || f.RoundState != RoundNeedsOwner || f.Next.RoundID != b.RoundID {
		t.Fatalf("%+v err=%v", f, err)
	}
}

// Guard: after /new, two messages arriving together open one new task; the
// other becomes that task's queued round.
func TestNewFlagConcurrentMessagesOpenOneTask(t *testing.T) {
	for iter := 0; iter < 5; iter++ {
		e := newEnv(t)
		old := e.running(t, Kiro)
		if _, err := e.s.MarkNewTask(e.ctx, CommandInput{DedupKey: newKey(), BindingID: larkKiro}); err != nil {
			t.Fatal(err)
		}
		outs := make([]Intake, 2)
		errs := parallel(2, func(i int) error {
			var err error
			outs[i], err = e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, Prompt: "p"})
			return err
		})
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		created, queued := outs[0], outs[1]
		if !created.NewTask {
			created, queued = queued, created
		}
		if !created.NewTask || queued.NewTask || created.TaskID == old.TaskID {
			t.Fatalf("outcomes %+v %+v", outs[0], outs[1])
		}
		if queued.TaskID != created.TaskID || queued.RoundState != RoundQueued {
			t.Fatalf("second message: %+v, want a queued round of task %d", queued, created.TaskID)
		}
		if n := e.count(t, `SELECT COUNT(*) FROM task`); n != 2 {
			t.Fatalf("tasks=%d", n)
		}
		if n := e.count(t, `SELECT new_task_next FROM chat_state WHERE binding_id=?`, larkKiro); n != 0 {
			t.Fatal("flag not consumed")
		}
	}
}

// Guard: two chats switch workspaces independently; new tasks bind the
// chat's own current workspace; earlier tasks keep theirs.
func TestTwoChatsSwitchWorkspaceIndependently(t *testing.T) {
	e := newEnv(t)
	oldLark := e.newTask(t, Kiro)
	if _, err := e.s.SwitchWorkspace(e.ctx, CommandInput{DedupKey: newKey(), BindingID: larkKiro}, wsGit2); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.SwitchWorkspace(e.ctx, CommandInput{DedupKey: newKey(), BindingID: dingCodex}, cwsPlain); err != nil {
		t.Fatal(err)
	}
	lark := e.submit(t, MessageInput{BindingID: larkKiro, Prompt: "p"})
	ding := e.submit(t, MessageInput{BindingID: dingCodex, Prompt: "p"})
	if !lark.NewTask || lark.WorkspaceID != wsGit2 {
		t.Fatalf("lark %+v", lark)
	}
	if !ding.NewTask || ding.WorkspaceID != cwsPlain {
		t.Fatalf("dingtalk %+v", ding)
	}
	if n := e.count(t, `SELECT workspace_id FROM task WHERE id=?`, oldLark.TaskID); int64(n) != wsGit {
		t.Fatalf("old task moved to workspace %d", n)
	}
	// The flag from /ws was consumed by the first message only.
	next := e.submit(t, MessageInput{BindingID: larkKiro, Prompt: "p"})
	if next.NewTask || next.TaskID != lark.TaskID {
		t.Fatalf("second message after /ws: %+v", next)
	}
	// Switching to a removed or unknown workspace is refused.
	if err := e.s.RemoveWorkspace(e.ctx, wsPlain); err != nil {
		t.Fatal(err)
	}
	if out, err := e.s.SwitchWorkspace(e.ctx, CommandInput{DedupKey: newKey(), BindingID: larkKiro}, wsPlain); !errors.Is(err, ErrWorkspaceRemoved) || out.Result != ResultRejected {
		t.Fatalf("switch to removed: %+v %v", out, err)
	}
	if _, err := e.s.SwitchWorkspace(e.ctx, CommandInput{DedupKey: newKey(), BindingID: larkKiro}, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("switch to unknown: %v", err)
	}
	// The DingTalk chat's workspace is removed: it moves to the first
	// remaining one of Codex and opens a new task with the next message.
	if err := e.s.RemoveWorkspace(e.ctx, cwsPlain); err != nil {
		t.Fatal(err)
	}
	row := e.str(t, `SELECT current_workspace_id || '/' || new_task_next FROM chat_state WHERE binding_id=?`, dingCodex)
	if row != "4/1" {
		t.Fatalf("dingtalk chat after removal: %s", row)
	}
}

func queryIDsDB(e *env, query string, args ...any) ([]int64, error) {
	rows, err := e.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
