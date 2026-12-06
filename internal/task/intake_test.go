package task

import (
	"errors"
	"fmt"
	"testing"

	"agentrelay/internal/worktree"
)

func TestNewTaskRecordsWorkspaceSourceAndBranch(t *testing.T) {
	e := newEnv(t)
	in := e.submit(t, MessageInput{BindingID: larkKiro, Slug: "fix-login"})
	if !in.NewTask || in.Number != 1 || in.Result != ResultCreated || in.RoundState != RoundAccepted || in.RunID == 0 {
		t.Fatalf("%+v", in)
	}
	if want := worktree.BranchName(1, "fix-login"); in.Branch != want {
		t.Fatalf("branch %q, want %q", in.Branch, want)
	}
	row := e.str(t, `SELECT workspace_id || '/' || source || '/' || executor || '/' || branch FROM task WHERE id=?`, in.TaskID)
	if row != fmt.Sprintf("%d/message/kiro/%s", wsGit, in.Branch) {
		t.Fatalf("task row %s", row)
	}
	if s := e.str(t, `SELECT state || '/' || kind FROM run WHERE id=?`, in.RunID); s != "pending/start" {
		t.Fatalf("run %s", s)
	}
	if n := e.count(t, `SELECT current_task_id FROM chat_state WHERE binding_id=?`, larkKiro); int64(n) != in.TaskID {
		t.Fatalf("current task %d", n)
	}
	// A plain workspace gets no branch.
	if _, err := e.s.SwitchWorkspace(e.ctx, CommandInput{DedupKey: newKey(), BindingID: larkKiro}, wsPlain); err != nil {
		t.Fatal(err)
	}
	plain := e.submit(t, MessageInput{BindingID: larkKiro, Slug: "notes"})
	if !plain.NewTask || plain.Branch != "" || plain.WorkspaceID != wsPlain {
		t.Fatalf("plain task %+v", plain)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM task WHERE id=? AND branch IS NULL AND base_commit IS NULL`, plain.TaskID); n != 1 {
		t.Fatal("plain task has a branch")
	}
	if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type='task_created'`); n != 2 {
		t.Fatalf("task_created audits=%d", n)
	}
}

// Guard: two claims of the same run, only one succeeds.
func TestClaimConcurrentOnlyOneSucceeds(t *testing.T) {
	e := newEnv(t)
	in := e.newTask(t, Codex)
	errs := parallel(8, func(i int) error { return e.s.Claim(e.ctx, in.RunID, 1000+i, e.clock.Now()) })
	if ok := onlyConflicts(t, errs); ok != 1 {
		t.Fatalf("%d claims succeeded, want 1", ok)
	}
	if s := e.roundState(t, in.RoundID); s != RoundRunning {
		t.Fatalf("round state %s", s)
	}
	// A second live run on the task cannot be inserted beside it.
	if _, err := e.db.Exec(`INSERT INTO run (round_id, task_id, kind, state, created_at) VALUES (?, ?, 'resume', 'pending', 0)`,
		in.RoundID, in.TaskID); err == nil {
		t.Fatal("second pending run inserted beside a running run")
	}
}

// Guard: the same message delivered twice (also concurrently) creates one
// task and consumes one number.
func TestDuplicateMessageCreatesOneTask(t *testing.T) {
	e := newEnv(t)
	key := newKey()
	results := make([]Intake, 10)
	errs := parallel(10, func(i int) error {
		var err error
		results[i], err = e.s.Submit(e.ctx, MessageInput{DedupKey: key, BindingID: larkKiro, Prompt: "p", Slug: "x"})
		return err
	})
	dups := 0
	for i, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
		r := results[i]
		if r.TaskID != results[0].TaskID || r.RoundID != results[0].RoundID || r.Branch != results[0].Branch {
			t.Fatalf("different outcome: %+v vs %+v", r, results[0])
		}
		if r.Duplicate {
			dups++
		}
	}
	if dups != 9 {
		t.Fatalf("duplicates=%d, want 9", dups)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM task`); n != 1 {
		t.Fatalf("tasks=%d", n)
	}
	if n := e.count(t, `SELECT next_number FROM task_counter`); n != 2 {
		t.Fatalf("next_number=%d, a duplicate consumed a number", n)
	}
	// A redelivered follow-up does not add a second round either.
	fkey := newKey()
	for i := 0; i < 2; i++ {
		out := e.submit(t, MessageInput{DedupKey: fkey, BindingID: larkKiro, Prompt: "more"})
		if out.Duplicate != (i == 1) || out.TaskID != results[0].TaskID {
			t.Fatalf("follow-up delivery %d: %+v", i, out)
		}
	}
	if n := e.count(t, `SELECT COUNT(*) FROM round`); n != 2 {
		t.Fatalf("rounds=%d, want 2", n)
	}
}

// Guard: 50 concurrent new tasks get consecutive numbers and unique branches.
func TestConcurrentNewTasksNumbersAndBranches(t *testing.T) {
	e := newEnv(t)
	const n = 50
	results := make([]Intake, n)
	slugs := make([]string, n)
	errs := parallel(n, func(i int) error {
		if i%2 == 1 {
			slugs[i] = "fix-login"
		}
		var err error
		results[i], err = e.s.Submit(e.ctx, MessageInput{DedupKey: fmt.Sprintf("im:synthetic:concurrent-%d", i),
			BindingID: larkKiro, ForceNew: true, Prompt: "p", Slug: slugs[i]})
		return err
	})
	numbers := map[int64]bool{}
	branches := map[string]bool{}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("task %d: %v", i, err)
		}
		r := results[i]
		if numbers[r.Number] || branches[r.Branch] {
			t.Fatalf("duplicate number or branch: %+v", r)
		}
		numbers[r.Number], branches[r.Branch] = true, true
		if want := worktree.BranchName(int(r.Number), slugs[i]); r.Branch != want {
			t.Fatalf("branch %s, want %s", r.Branch, want)
		}
	}
	for k := int64(1); k <= n; k++ {
		if !numbers[k] {
			t.Fatalf("number %d missing", k)
		}
	}
	if c := e.count(t, `SELECT COUNT(DISTINCT branch) FROM task`); c != n {
		t.Fatalf("distinct branches=%d", c)
	}
}

// Guard: no concurrency cap; 10 new tasks run at the same time.
func TestTenNewTasksRunConcurrently(t *testing.T) {
	e := newEnv(t)
	const n = 10
	runs := make([]int64, n)
	errs := parallel(n, func(i int) error {
		in, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: bindingFor([]Executor{Kiro, Codex}[i%2]),
			ForceNew: true, Prompt: "p"})
		if err != nil {
			return err
		}
		runs[i] = in.RunID
		return e.s.Claim(e.ctx, in.RunID, 100+i, e.clock.Now())
	})
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if c := e.count(t, `SELECT COUNT(*) FROM run WHERE state='running'`); c != n {
		t.Fatalf("running runs=%d, want %d", c, n)
	}
	if c := e.count(t, `SELECT COUNT(*) FROM round WHERE state='queued'`); c != 0 {
		t.Fatalf("new tasks queued behind each other: %d", c)
	}
}

func TestSubmitRejectsOtherChatsTask(t *testing.T) {
	e := newEnv(t)
	kiro := e.newTask(t, Kiro)
	out, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: dingCodex, TaskID: kiro.TaskID, Prompt: "p"})
	if !errors.Is(err, ErrNotFound) || out.Result != ResultRejected {
		t.Fatalf("%+v err=%v", out, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM round WHERE task_id=?`, kiro.TaskID); n != 1 {
		t.Fatalf("rounds=%d", n)
	}
}
