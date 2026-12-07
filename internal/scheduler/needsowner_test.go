package scheduler

import (
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/task"
)

// TestChecksBeforeTheStartNeedTheOwner: both real executors report a
// failed check before the start (login expired, version not verified,
// hook self-check failed, CLI missing) as a Result without starting a
// process. The round must end needs_owner with the line paused for that
// reason and the 「需要你回到电脑前」 card, the next message is refused with
// the reason (R4.3), and a queued round waits for the line instead of
// running. Before task 20 such a run stayed pending: FinishRun only ends
// running runs.
func TestChecksBeforeTheStartNeedTheOwner(t *testing.T) {
	for _, c := range []struct {
		exec   task.Executor
		reason executor.OwnerReason
		code   string
	}{
		{task.Kiro, executor.LoginExpired, "login_expired"},
		{task.Kiro, executor.GuardSelfcheckFailed, "guard_selfcheck_failed"},
		{task.Codex, executor.VersionUnverified, "version_unverified"},
		{task.Codex, executor.DependencyMissing, "codex_missing"},
	} {
		t.Run(string(c.reason), func(t *testing.T) {
			f := newFixture(t, "lark", c.exec)
			ex := f.exec[c.exec]
			ex.mu.Lock()
			ex.refuse = []executor.Result{{Outcome: executor.Failed, NeedsOwner: c.reason, ErrorCode: c.code}}
			ex.mu.Unlock()
			f.send(f.text(chatA, "/new 做点事"))
			round := f.lastRound(chatA)
			f.waitRound(round, task.RoundNeedsOwner)
			if got := f.str(`SELECT error_code FROM run WHERE round_id=?`, round); got != c.code {
				t.Errorf("run error code %q, want %q", got, c.code)
			}
			if got := f.str(`SELECT line_state || '/' || COALESCE(pause_reason, '') FROM setup_profile WHERE id=1`); got != "paused/"+string(c.reason) {
				t.Errorf("line %s, want paused/%s", got, c.reason)
			}
			if last := f.endCard(round); last.State != CardNeedsOwner || last.Reason != string(c.reason) || last.ErrorCode != c.code {
				t.Errorf("last card %s/%s/%s, want needs_owner/%s/%s", last.State, last.Reason, last.ErrorCode, c.reason, c.code)
			}
			tasks := f.count(`SELECT COUNT(*) FROM task`)
			f.send(f.text(chatA, "/new 再来一个"))
			if got := f.count(`SELECT COUNT(*) FROM task`); got != tasks {
				t.Errorf("a paused line took a new task (%d tasks, want %d)", got, tasks)
			}
			reps := f.rec.replies()
			if last := reps[len(reps)-1]; last.Kind != ReplyLinePaused || last.Reason != string(c.reason) {
				t.Errorf("reply %s (%s), want %s (%s)", last.Kind, last.Reason, ReplyLinePaused, c.reason)
			}
		})
	}
}
