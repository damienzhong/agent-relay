package task

import (
	"errors"
	"fmt"
	"testing"
)

func TestBranchName(t *testing.T) {
	if got := BranchName(7, "fix-login"); got != "ar/7-fix-login" {
		t.Fatal(got)
	}
	if got := BranchName(7, ""); got != "ar/7" {
		t.Fatal(got)
	}
}

func TestNewTaskInsertsTaskRoundAndPendingRun(t *testing.T) {
	e := newEnv(t)
	in := e.newTask(t, Kiro)
	if in.Number != 1 || in.Branch != "ar/1-fix-login" || in.Duplicate {
		t.Fatalf("%+v", in)
	}
	if s := e.str(t, `SELECT state FROM round WHERE id=?`, in.RoundID); s != RoundAccepted {
		t.Fatalf("round state %s", s)
	}
	if s := e.str(t, `SELECT state || '/' || kind FROM run WHERE id=?`, in.RunID); s != "pending/start" {
		t.Fatalf("run %s", s)
	}
	if s := e.str(t, `SELECT executor FROM task WHERE id=?`, in.TaskID); s != "kiro" {
		t.Fatalf("executor %s", s)
	}
}

// Guard: two claims of the same run, only one succeeds.
func TestClaimConcurrentOnlyOneSucceeds(t *testing.T) {
	e := newEnv(t)
	in := e.newTask(t, Codex)
	errs := parallel(8, func(i int) error { return e.s.Claim(e.ctx, in.RunID, 1000+i, e.clock.Now()) })
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrConflict):
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d claims succeeded, want 1", ok)
	}
	if s := e.str(t, `SELECT state FROM round WHERE id=?`, in.RoundID); s != RoundRunning {
		t.Fatalf("round state %s", s)
	}
}

// Guard: a running task cannot get a second pending run.
func TestSecondPendingRunRejectedWhileRunning(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	_, err := e.db.Exec(`INSERT INTO run (round_id, task_id, kind, state, created_at) VALUES (?, ?, 'resume', 'pending', 0)`, in.RoundID, in.TaskID)
	if err == nil {
		t.Fatal("second pending run inserted beside a running run")
	}
}

// Guard: a follow-up on a running task returns "still in progress" and the
// round count does not change; redelivery gives the same answer.
func TestFollowUpWhileRunningIsRefused(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	key := newKey()
	for i := 0; i < 2; i++ {
		out, err := e.s.FollowUp(e.ctx, FollowUpInput{DedupKey: key, TaskID: in.TaskID, Prompt: "more"})
		if !errors.Is(err, ErrRoundInProgress) {
			t.Fatalf("attempt %d: err=%v", i, err)
		}
		if out.Duplicate != (i == 1) {
			t.Fatalf("attempt %d: duplicate=%v", i, out.Duplicate)
		}
	}
	// Concurrent follow-ups with distinct keys also add nothing.
	errs := parallel(10, func(int) error {
		_, err := e.s.FollowUp(e.ctx, FollowUpInput{DedupKey: newKey(), TaskID: in.TaskID, Prompt: "more"})
		return err
	})
	for _, err := range errs {
		if !errors.Is(err, ErrRoundInProgress) {
			t.Fatalf("err=%v", err)
		}
	}
	if n := e.count(t, `SELECT COUNT(*) FROM round WHERE task_id=?`, in.TaskID); n != 1 {
		t.Fatalf("rounds=%d, want 1", n)
	}
}

func TestFollowUpAfterRoundEndsStartsNewRound(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	if _, err := e.s.FinishRun(e.ctx, in.RunID, FinishInput{State: RunSucceeded}); err != nil {
		t.Fatal(err)
	}
	key := newKey()
	out, err := e.s.FollowUp(e.ctx, FollowUpInput{DedupKey: key, TaskID: in.TaskID, Prompt: "next"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Number != in.Number || out.Branch != in.Branch || out.RoundID == in.RoundID {
		t.Fatalf("%+v vs %+v", out, in)
	}
	if s := e.str(t, `SELECT kind || '/' || state FROM run WHERE id=?`, out.RunID); s != "resume/pending" {
		t.Fatalf("run %s", s)
	}
	again, err := e.s.FollowUp(e.ctx, FollowUpInput{DedupKey: key, TaskID: in.TaskID, Prompt: "next"})
	if err != nil || !again.Duplicate || again.RoundID != out.RoundID || again.RunID != out.RunID {
		t.Fatalf("redelivery: %+v err=%v", again, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM round WHERE task_id=?`, in.TaskID); n != 2 {
		t.Fatalf("rounds=%d, want 2", n)
	}
}

// Guard: 50 concurrent new tasks get consecutive numbers and unique branches.
func TestConcurrentNewTasksNumbersAndBranches(t *testing.T) {
	e := newEnv(t)
	const n = 50
	results := make([]Intake, n)
	errs := parallel(n, func(i int) error {
		in := taskInput(fmt.Sprintf("lark:cli_test:concurrent-%d", i), Kiro)
		if i%2 == 0 {
			in.Slug = ""
		}
		var err error
		results[i], err = e.s.NewTask(e.ctx, in)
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
		if want := BranchName(r.Number, map[bool]string{true: "", false: "fix-login"}[i%2 == 0]); r.Branch != want {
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

// Guard: the same message delivered twice (also concurrently) creates one task.
func TestDuplicateMessageCreatesOneTask(t *testing.T) {
	e := newEnv(t)
	key := newKey()
	results := make([]Intake, 10)
	errs := parallel(10, func(i int) error {
		var err error
		results[i], err = e.s.NewTask(e.ctx, taskInput(key, Codex))
		return err
	})
	dups := 0
	for i, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
		if results[i].TaskID != results[0].TaskID || results[i].RunID != results[0].RunID || results[i].Branch != results[0].Branch {
			t.Fatalf("different outcome: %+v vs %+v", results[i], results[0])
		}
		if results[i].Duplicate {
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
}

func TestIntakePausedRefusalSurvivesResume(t *testing.T) {
	e := newEnv(t)
	busy := e.running(t, Kiro)
	if err := e.s.SetIntakePaused(e.ctx, true); err != nil {
		t.Fatal(err)
	}
	key := newKey()
	if _, err := e.s.NewTask(e.ctx, taskInput(key, Kiro)); !errors.Is(err, ErrIntakePaused) {
		t.Fatalf("paused new task: %v", err)
	}
	if _, err := e.s.FinishRun(e.ctx, busy.RunID, FinishInput{State: RunSucceeded}); err != nil {
		t.Fatal(err)
	}
	fkey := newKey()
	if _, err := e.s.FollowUp(e.ctx, FollowUpInput{DedupKey: fkey, TaskID: busy.TaskID, Prompt: "x"}); !errors.Is(err, ErrIntakePaused) {
		t.Fatalf("paused follow-up: %v", err)
	}
	if err := e.s.SetIntakePaused(e.ctx, false); err != nil {
		t.Fatal(err)
	}
	if out, err := e.s.NewTask(e.ctx, taskInput(key, Kiro)); !errors.Is(err, ErrIntakePaused) || !out.Duplicate {
		t.Fatalf("redelivered refused message: %+v err=%v", out, err)
	}
	if out, err := e.s.FollowUp(e.ctx, FollowUpInput{DedupKey: fkey, TaskID: busy.TaskID, Prompt: "x"}); !errors.Is(err, ErrIntakePaused) || !out.Duplicate {
		t.Fatalf("redelivered refused follow-up: %+v err=%v", out, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM task`); n != 1 {
		t.Fatalf("tasks=%d", n)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM round`); n != 1 {
		t.Fatalf("rounds=%d", n)
	}
	if _, err := e.s.NewTask(e.ctx, taskInput(newKey(), Kiro)); err != nil {
		t.Fatalf("new message after resume: %v", err)
	}
}

func TestFinishRunRoundOutcome(t *testing.T) {
	cases := []struct {
		in     FinishInput
		state  string
		reason string
	}{
		{FinishInput{State: RunSucceeded}, RoundDone, ""},
		{FinishInput{State: RunFailed, ErrorCode: "exit_1"}, RoundNotDone, ReasonFailed},
		{FinishInput{State: RunTimedOut}, RoundNotDone, ReasonTimedOut},
		{FinishInput{State: RunCancelled}, RoundNotDone, ReasonCancelled},
		{FinishInput{State: RunInterrupted}, RoundNotDone, ReasonInterrupted},
		{FinishInput{State: RunFailed, NeedsOwner: true}, RoundNeedsOwner, ""},
	}
	e := newEnv(t)
	for _, c := range cases {
		in := e.running(t, Kiro)
		got, err := e.s.FinishRun(e.ctx, in.RunID, c.in)
		if err != nil {
			t.Fatal(err)
		}
		if got.RoundState != c.state || got.RoundReason != c.reason {
			t.Fatalf("%+v: got %+v", c.in, got)
		}
		row := e.str(t, `SELECT state || '/' || COALESCE(reason, '') || '/' || COALESCE(prompt, '<nil>') FROM round WHERE id=?`, in.RoundID)
		if row != c.state+"/"+c.reason+"/<nil>" {
			t.Fatalf("%+v: round row %s", c.in, row)
		}
		if s := e.str(t, `SELECT state FROM run WHERE id=?`, in.RunID); s != string(c.in.State) {
			t.Fatalf("run state %s", s)
		}
		if _, err := e.s.FinishRun(e.ctx, in.RunID, c.in); !errors.Is(err, ErrConflict) {
			t.Fatalf("second finish: %v", err)
		}
	}
	if _, err := e.s.FinishRun(e.ctx, 1, FinishInput{State: "running"}); err == nil {
		t.Fatal("non-final state accepted")
	}
}
