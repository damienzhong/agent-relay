package scheduler

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/task"
)

// steady outputs once per value on out and acknowledges on ack, until the
// run is cancelled.
func steady(out <-chan struct{}, ack chan<- struct{}) play {
	return func(l *live) executor.Result {
		for {
			select {
			case <-out:
				l.cb.OnOutput()
				ack <- struct{}{}
			case <-l.ctx.Done():
				return executor.Result{Outcome: executor.Cancelled}
			}
		}
	}
}

// TestTimeLimitsEndRoundByStopPath: 30 minutes without output, or over 6
// hours in total, end the round by the stop path as timed_out; the task's
// queued round then runs (a timeout cancels only its own round).
func TestTimeLimitsEndRoundByStopPath(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.exec[task.Codex].then(hold(nil))
	f.send(f.text(chatA, "长任务"))
	stuck := f.started(task.Codex)
	r1 := f.lastRound(chatA)
	f.send(f.text(chatA, "然后改一下"))
	r2 := f.lastRound(chatA)
	f.clock.Advance(29 * time.Minute)
	f.s.Tick(f.ctx)
	if got := f.roundState(r1); got != task.RoundRunning {
		t.Fatalf("after 29 minutes: %s", got)
	}
	f.clock.Advance(time.Minute)
	f.s.Tick(f.ctx)
	f.waitRound(r1, task.RoundNotDone+"/"+task.ReasonTimedOut)
	if got := f.str(`SELECT state FROM run WHERE id=?`, stuck.req.Run); got != string(task.RunTimedOut) {
		t.Errorf("stuck run %s", got)
	}
	f.started(task.Codex)
	f.waitRound(r2, task.RoundDone)
	if c := f.endCard(r1); c.State != CardNotDone || c.Reason != task.ReasonTimedOut {
		t.Errorf("timed out card %+v", c)
	}

	out, ack := make(chan struct{}), make(chan struct{})
	f.exec[task.Codex].then(steady(out, ack))
	f.send(f.text(chatA, "跑六个小时"))
	f.started(task.Codex)
	r3 := f.lastRound(chatA)
	for i := 0; i < 18; i++ { // 6 hours, output every 20 minutes
		f.clock.Advance(20 * time.Minute)
		out <- struct{}{}
		<-ack
		f.s.Tick(f.ctx)
		if got := f.roundState(r3); got != task.RoundRunning {
			t.Fatalf("after %d minutes with output: %s", (i+1)*20, got)
		}
	}
	f.clock.Advance(2 * time.Minute)
	out <- struct{}{}
	<-ack
	f.s.Tick(f.ctx)
	f.waitRound(r3, task.RoundNotDone+"/"+task.ReasonTimedOut)
}

// TestResumeFailureStartsFreshSession: when the session to resume is gone
// the round starts a new session on the same copy, once, and the card says
// so.
func TestResumeFailureStartsFreshSession(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Codex)
	f.send(f.text(chatA, "第一轮"))
	first := f.started(task.Codex)
	t1 := f.taskOf(f.lastRound(chatA))
	f.waitRound(t1.LatestRoundID, task.RoundDone)
	f.exec[task.Codex].then(func(l *live) executor.Result {
		return executor.Result{Outcome: executor.Failed, ErrorCode: codexapp.CodeResume}
	})
	r := f.followUp(t1, "第二轮", true)
	resumed := f.started(task.Codex)
	fresh := f.started(task.Codex)
	if resumed.req.SessionID == "" || fresh.req.SessionID != "" || fresh.req.Prompt != "第二轮" || fresh.req.Workspace != first.req.Workspace {
		t.Errorf("resumed %+v, fresh %+v", resumed.req, fresh.req)
	}
	f.waitRound(r, task.RoundDone)
	if got := f.str(`SELECT state || '/' || error_code FROM run WHERE id=?`, resumed.req.Run); got != "failed/"+codexapp.CodeResume {
		t.Errorf("resumed run %s", got)
	}
	end := f.endCard(r)
	if len(end.Notes) != 1 || end.Notes[0] != NoteResumeLost {
		t.Errorf("notes %v", end.Notes)
	}
}

// TestKiroReplayResumeFailureStartsFresh: after a restart the interrupted
// Kiro round is replayed with --resume-id; when kiro-cli cannot load that
// session (kiro.ErrResumeFailed, recorded from the real kiro-cli) the
// round starts a new session on the same copy, keeps the replay prompt and
// says so on the card (design「重启恢复」).
func TestKiroReplayResumeFailureStartsFresh(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.send(f.text(chatA, "第一轮"))
	first := f.started(task.Kiro)
	t1 := f.taskOf(f.lastRound(chatA))
	f.waitRound(t1.LatestRoundID, task.RoundDone)
	f.exec[task.Kiro].then(hold(nil))
	r := f.followUp(t1, "第二轮", false)
	f.started(task.Kiro)
	f.exec[task.Kiro].then(func(l *live) executor.Result {
		return executor.Result{Outcome: executor.Failed, ErrorCode: kiro.ErrResumeFailed}
	})
	f.restart()
	replay := f.started(task.Kiro)
	fresh := f.started(task.Kiro)
	if replay.req.SessionID == "" || !strings.HasPrefix(replay.req.Prompt, task.ReplayNote) {
		t.Errorf("replay %+v", replay.req)
	}
	if fresh.req.SessionID != "" || fresh.req.Prompt != replay.req.Prompt || fresh.req.Workspace != first.req.Workspace {
		t.Errorf("fresh %+v after replay %+v", fresh.req, replay.req)
	}
	f.waitRound(r, task.RoundDone)
	if got := f.str(`SELECT state || '/' || error_code FROM run WHERE id=?`, replay.req.Run); got != "failed/"+kiro.ErrResumeFailed {
		t.Errorf("replayed run %s", got)
	}
	end := f.endCard(r)
	found := false
	for _, n := range end.Notes {
		found = found || n == NoteResumeLost
	}
	if !found {
		t.Errorf("notes %v lack %s", end.Notes, NoteResumeLost)
	}
}

// TestNeedsOwnerPausesLine: an executor problem only the owner can fix at
// the Mac ends the round as needs owner and pauses the line, which
// refuses new work with the reason until it resumes.
func TestNeedsOwnerPausesLine(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	release := make(chan struct{})
	f.exec[task.Kiro].then(func(l *live) executor.Result {
		<-release
		return executor.Result{Outcome: executor.Failed, NeedsOwner: executor.LoginExpired, ErrorCode: "login_expired"}
	})
	f.send(f.text(chatA, "整理会议纪要"))
	f.started(task.Kiro)
	r := f.lastRound(chatA)
	f.send(f.text(chatA, "顺便列个待办"))
	queued := f.lastRound(chatA)
	close(release)
	f.waitRound(r, task.RoundNeedsOwner)
	f.idle()
	if got := f.roundState(queued); got != task.RoundQueued {
		t.Errorf("the queued round on the paused line is %s", got)
	}
	if c := f.endCard(r); c.State != CardNeedsOwner || c.Reason != task.PauseLoginExpired {
		t.Errorf("card %+v", c)
	}
	f.eventually("line paused", func() bool { return f.str(`SELECT line_state FROM setup_profile WHERE id=1`) == task.LinePaused })
	f.send(f.text(chatA, "再发一次"))
	if r := f.lastReply(); r.Kind != ReplyLinePaused || r.Reason != task.PauseLoginExpired {
		t.Errorf("reply %+v", r)
	}
	if _, err := f.s.ResumeLine(f.ctx, 1); err != nil {
		t.Fatal(err)
	}
	if l := f.started(task.Kiro); l.req.Prompt != "顺便列个待办" {
		t.Errorf("resumed with %q", l.req.Prompt)
	}
	f.waitRound(queued, task.RoundDone)
	f.send(f.text(chatA, "再发一次"))
	f.started(task.Kiro)
}

// TestRemovedWorkspaceRefusals: a task whose workspace was removed can
// neither continue nor put back.
func TestRemovedWorkspaceRefusals(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.send(f.text(chatA, "/ws 2"))
	f.exec[task.Codex].then(writeFile("新.md", "x\n", done("好了")))
	f.send(f.text(chatA, "写一页"))
	f.started(task.Codex)
	t1 := f.taskOf(f.lastRound(chatA))
	f.waitRound(t1.LatestRoundID, task.RoundDone)
	if err := f.store.RemoveWorkspace(f.ctx, 2); err != nil {
		t.Fatal(err)
	}
	rounds := f.rounds()
	f.send(f.text(chatA, fmt.Sprintf("#%d 再改", t1.Number)))
	if r := f.lastReply(); r.Kind != ReplyWorkspaceRemoved || r.Number != t1.Number {
		t.Errorf("follow-up: %+v", r)
	}
	f.send(f.text(chatA, fmt.Sprintf("#%d 放回", t1.Number)))
	if r := f.lastReply(); r.Kind != ReplyPutBackRefused || r.Reason != RefuseWorkspaceRemoved {
		t.Errorf("put back: %+v", r)
	}
	if f.rounds() != rounds || f.count(`SELECT COUNT(*) FROM put_back`) != 0 {
		t.Errorf("rounds %d -> %d, put backs %d", rounds, f.rounds(), f.count(`SELECT COUNT(*) FROM put_back`))
	}
}
