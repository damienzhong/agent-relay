package scheduler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/pushproxy"
	"agentrelay/internal/task"
)

// startHeld opens a task in chat whose run holds until cancelled and
// returns it once running.
func (f *fixture) startHeld(chat int64, e task.Executor, text string) task.TaskInfo {
	f.t.Helper()
	f.exec[e].then(hold(nil))
	f.send(f.text(chat, "/new "+text))
	f.started(e)
	return f.taskOf(f.lastRound(chat))
}

// TestStopTargets: a lone 停止 stops the chat's current task, or, when it
// has nothing to stop, the chat's latest task that has; a quoted card, a
// stop button and "停止 #n" stop that task. Another chat's task is never
// stopped from here.
func TestStopTargets(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	t1 := f.startHeld(chatA, task.Kiro, "一")
	t2 := f.startHeld(chatA, task.Kiro, "二") // the current task
	other := f.startHeld(chatB, task.Codex, "别的对话")

	stopped := func(what string, want task.TaskInfo, running []int64) {
		t.Helper()
		r := f.lastReply()
		if r.Kind != ReplyStopped || r.Number != want.Number || !slices.Equal(r.Running, running) {
			t.Errorf("%s: reply %+v, want #%d stopped, running %v", what, r, want.Number, running)
		}
		f.waitRound(want.LatestRoundID, task.RoundNotDone+"/"+task.ReasonCancelled)
	}
	f.send(f.text(chatA, "停止"))
	stopped("lone 停止", t2, []int64{t1.Number})
	f.send(f.text(chatA, "停止")) // the current task is idle now: the latest one with work
	stopped("lone 停止 again", t1, nil)
	f.send(f.text(chatA, "停止"))
	if r := f.lastReply(); r.Kind != ReplyNothingToStop {
		t.Errorf("nothing to stop: %+v", r)
	}

	t3 := f.startHeld(chatA, task.Kiro, "三")
	t4 := f.startHeld(chatA, task.Kiro, "四")
	f.send(f.quoting(chatA, f.cardOf(t3.LatestRoundID), "停止"))
	stopped("quoted card", t3, []int64{t4.Number})
	t5 := f.startHeld(chatA, task.Kiro, "五")
	f.send(f.text(chatA, fmt.Sprintf("停止 #%d", t4.Number)))
	stopped("停止 #n", t4, []int64{t5.Number})
	before := len(f.rec.replies())
	f.send(f.button(chatA, im.Callback{Object: im.CallbackTask, ID: fmt.Sprint(t5.ID), Option: im.OptionStop}))
	f.waitRound(t5.LatestRoundID, task.RoundNotDone+"/"+task.ReasonCancelled)
	if n := len(f.rec.replies()) - before; n != 0 {
		t.Errorf("stop button: %d reply(ies), want none: its card shows the stop", n)
	}

	// The other chat's task: by number, by button and by quoting its card.
	f.send(f.text(chatA, fmt.Sprintf("停止 #%d", other.Number)))
	if r := f.lastReply(); r.Kind != ReplyNotFound {
		t.Errorf("停止 #n of another chat: %+v", r)
	}
	f.send(f.button(chatA, im.Callback{Object: im.CallbackTask, ID: fmt.Sprint(other.ID), Option: im.OptionStop}))
	if r := f.lastReply(); r.Kind != ReplyNotFound {
		t.Errorf("stop button of another chat's task: %+v", r)
	}
	f.send(f.quoting(chatA, f.cardOf(other.LatestRoundID), "停止"))
	if r := f.lastReply(); r.Kind != ReplyNothingToStop {
		t.Errorf("quoting another chat's card: %+v", r)
	}
	if got := f.roundState(other.LatestRoundID); got != task.RoundRunning {
		t.Errorf("other chat's round = %s", got)
	}
}

// blockingProxy is a PushProxy that holds the push until its context ends.
type blockingProxy struct{ pushing chan context.Context }

func (b blockingProxy) Run(ctx context.Context, _ pushproxy.Request) (pushproxy.Result, error) {
	b.pushing <- ctx
	<-ctx.Done()
	return pushproxy.Result{Code: pushproxy.CodeTimeout, Message: "推送被中止"}, nil
}

// TestStopCancelsAContinuationStillPushing: after the owner approves a
// Kiro push, the continuation run pushes before it starts; a stop then
// cancels the push and the continuation never starts.
func TestStopCancelsAContinuationStillPushing(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.git(f.repo, "checkout", "-q", "-b", "feature")
	pushing := make(chan context.Context, 1)
	f.s.cfg.PushProxy = blockingProxy{pushing: pushing}
	f.exec[task.Kiro].then(ask(command("git push origin HEAD:other")))
	f.send(f.text(chatA, "push it"))
	l := f.started(task.Kiro)
	round := f.lastRound(chatA)
	a := f.pendingApproval(f.taskOf(round).ID)
	f.settled(combo{"lark", task.Kiro}, l)
	f.approve(chatA, a, true)
	var pushCtx context.Context
	select {
	case pushCtx = <-pushing:
	case <-time.After(20 * time.Second):
		t.Fatal("the continuation did not push")
	}
	f.send(f.text(chatA, "停止"))
	select {
	case <-pushCtx.Done():
	case <-time.After(20 * time.Second):
		t.Fatal("the stop did not cancel the push")
	}
	f.waitRound(round, task.RoundNotDone+"/"+task.ReasonCancelled)
	f.idle()
	if n := len(f.exec[task.Kiro].starts); n != 0 {
		t.Errorf("the continuation started after the stop (%d runs)", n)
	}
}

// TestStopCancelsQueuedAndStartsNothing: a stop ends the running round and
// the rounds queued behind it; none of them runs afterwards.
func TestStopCancelsQueuedAndStartsNothing(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Codex)
	t1 := f.startHeld(chatA, task.Codex, "长任务")
	f.send(f.text(chatA, "然后改一下"))
	f.send(f.text(chatA, "再跑一遍测试"))
	rounds := []int64{t1.LatestRoundID, f.lastRound(chatA) - 1, f.lastRound(chatA)}
	f.send(f.text(chatA, "停止"))
	if r := f.lastReply(); r.Kind != ReplyStopped || r.CancelledQueued != 2 {
		t.Errorf("reply %+v", r)
	}
	for _, id := range rounds {
		f.waitRound(id, task.RoundNotDone+"/"+task.ReasonCancelled)
	}
	f.idle()
	f.s.Tick(f.ctx)
	f.idle()
	if n := len(f.exec[task.Codex].requests()); n != 1 {
		t.Errorf("runs = %d, want 1", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM run WHERE state IN ('pending', 'running')`); n != 0 {
		t.Errorf("live runs = %d", n)
	}
	for _, id := range rounds[1:] {
		cards := f.rec.taskCards(id)
		if len(cards) == 0 || cards[len(cards)-1].State != CardNotDone || cards[len(cards)-1].Reason != task.ReasonCancelled {
			t.Errorf("queued round %d cards: %+v", id, cards)
		}
	}
}

// TestStopKeepsChangesAndPushesNothing (design「数据模型」: 停止只结束进程，不动
// 工作区，不推送): a task writes an uncommitted file, then the owner stops
// it; the file is still in the workspace, there is no new commit and the
// bare remote's refs are unchanged.
func TestStopKeepsChangesAndPushesNothing(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			head := f.git(f.repo, "rev-parse", "HEAD")
			before := remoteRefs(f)
			f.exec[ex].then(writeFile("wip.txt", "半成品\n", hold(nil)))
			f.send(f.text(chatA, "写到一半"))
			f.started(ex)
			r := f.lastRound(chatA)
			f.eventually("wip.txt written", func() bool { _, err := os.Stat(filepath.Join(f.repo, "wip.txt")); return err == nil })
			f.send(f.text(chatA, "停止"))
			f.waitRound(r, task.RoundNotDone+"/"+task.ReasonCancelled)
			f.readIs(filepath.Join(f.repo, "wip.txt"), "半成品\n")
			if got := f.git(f.repo, "rev-parse", "HEAD"); got != head {
				t.Errorf("HEAD moved: %s -> %s", head, got)
			}
			if st := f.git(f.repo, "status", "--porcelain"); st != "?? wip.txt" {
				t.Errorf("status %q", st)
			}
			if after := remoteRefs(f); fmt.Sprint(after) != fmt.Sprint(before) {
				t.Errorf("remote refs %v, want %v", after, before)
			}
			if rep := f.lastReply(); rep.Kind != ReplyStopped {
				t.Errorf("reply %+v", rep)
			}
		})
	}
}

// TestStopButtonAnswersInPlace: a stop button changes its task card and
// sends no reply. A callback has no message to reply under, so a reply
// would arrive as a new message; kiro-bridge only patches the card.
func TestStopButtonAnswersInPlace(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	t1 := f.startHeld(chatA, task.Kiro, "长任务")
	round := f.lastRound(chatA)
	before := len(f.rec.replies())
	f.stopTask(combo{"lark", task.Kiro}, t1)
	f.waitRound(round, task.RoundNotDone+"/"+task.ReasonCancelled)
	f.idle()
	if n := len(f.rec.replies()) - before; n != 0 {
		t.Errorf("a stop button sent %d reply(ies), want none:\n%s", n, f.rec.dump())
	}
}

// TestStopAllStopsTheChatsTasks: /stop stops every running and queued task
// of this chat with one reply, and no other chat's task.
func TestStopAllStopsTheChatsTasks(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	t1 := f.startHeld(chatA, task.Kiro, "一")
	t2 := f.startHeld(chatA, task.Kiro, "二")
	other := f.startHeld(chatB, task.Codex, "别的对话")
	f.send(f.text(chatA, "/stop"))
	if r := f.lastReply(); r.Kind != ReplyStopAll || r.Count != 2 {
		t.Fatalf("/stop reply %+v, want 2 tasks stopped", r)
	}
	f.waitRound(t1.LatestRoundID, task.RoundNotDone+"/"+task.ReasonCancelled)
	f.waitRound(t2.LatestRoundID, task.RoundNotDone+"/"+task.ReasonCancelled)
	if s := f.roundState(other.LatestRoundID); s != task.RoundRunning {
		t.Errorf("another chat's task is %s after /stop", s)
	}
	f.send(f.text(chatA, "/stop"))
	if r := f.lastReply(); r.Kind != ReplyStopAll || r.Count != 0 {
		t.Errorf("/stop with nothing to stop: %+v", r)
	}
}

// TestApprovalCardAnswersTheOwnersMessage: the 确认 card is a reply under
// the message that started the round (R1.1), so the phone rings for it.
func TestApprovalCardAnswersTheOwnersMessage(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.git(f.repo, "checkout", "-q", "-b", "feature")
	f.exec[task.Kiro].then(ask(command("git push origin HEAD:other")))
	ev := f.send(f.text(chatA, "push it"))
	f.started(task.Kiro)
	a := f.pendingApproval(f.taskOf(f.lastRound(chatA)).ID)
	if ev.MessageID == "" {
		t.Fatal("the owner's message has no ID")
	}
	if c := f.approvalCardOf(a.ID); c.ReplyTo != ev.MessageID {
		t.Errorf("approval card replies to %q, want the owner's message %q", c.ReplyTo, ev.MessageID)
	}
}
