package scheduler

import (
	"testing"

	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/task"
)

// kiro-bridge's replies to a confirmation (as wide as there): while the
// current task waits for one, 好的 alone approves it and nothing else
// goes to the task; a refusing word declines it, and the rest of the
// message follows as the task's next round; 同意 alone approves too. When
// nothing waits, the same words are ordinary messages.
func TestLooseDecisionWords(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Kiro)
	k := f.exec[task.Kiro]
	k.then(ask(askInstall))
	f.send(f.text(chatA, "装依赖"))
	first := f.started(task.Kiro)
	round := f.lastRound(chatA)
	tk := f.taskOf(round)
	a := f.pendingApproval(tk.ID)
	f.eventually("the run paused", func() bool {
		return f.str(`SELECT state FROM run WHERE id=?`, first.req.Run) == string(task.RunPausedForApproval)
	})
	f.send(f.text(chatA, "好的"))
	cont := f.started(task.Kiro)
	checkf(t, cont.req.Prompt == kiro.ApprovedPrompt(a.Summary), "approved continuation %q", cont.req.Prompt)
	f.waitRound(round, task.RoundDone)
	decided, _ := f.store.Approval(f.ctx, a.ID)
	checkf(t, decided.State == task.Approved && decided.Source == task.SourceReply, "approval %+v", decided)
	checkf(t, f.count(`SELECT COUNT(*) FROM round WHERE task_id=?`, tk.ID) == 1, "好的 alone made a round")

	// A refusal with more to say: declined, then the message is the next round.
	k.then(ask(askInstall))
	f.send(f.text(chatA, "再装一次"))
	paused := f.started(task.Kiro)
	r2 := f.lastRound(chatA)
	a2 := f.pendingApproval(tk.ID)
	f.eventually("the run paused", func() bool {
		return f.str(`SELECT state FROM run WHERE id=?`, paused.req.Run) == string(task.RunPausedForApproval)
	})
	f.send(f.text(chatA, "不要装了，改成用标准库"))
	cont = f.started(task.Kiro)
	checkf(t, cont.req.Prompt == kiro.DeclinedPrompt(a2.Summary), "declined continuation %q", cont.req.Prompt)
	f.waitRound(r2, task.RoundDone)
	next := f.started(task.Kiro)
	checkf(t, next.req.Prompt == "不要装了，改成用标准库" && next.req.SessionID != "", "follow-up %+v", next.req)
	f.waitRound(f.lastRoundOf(tk.ID), task.RoundDone)

	// 同意 alone, no #n and no quote: the current task's confirmation.
	k.then(ask(askInstall))
	f.send(f.text(chatA, "第三次"))
	paused = f.started(task.Kiro)
	r3 := f.lastRound(chatA)
	a3 := f.pendingApproval(tk.ID)
	f.eventually("the run paused", func() bool {
		return f.str(`SELECT state FROM run WHERE id=?`, paused.req.Run) == string(task.RunPausedForApproval)
	})
	f.send(f.text(chatA, "同意"))
	cont = f.started(task.Kiro)
	checkf(t, cont.req.Prompt == kiro.ApprovedPrompt(a3.Summary), "同意 alone %q", cont.req.Prompt)
	f.waitRound(r3, task.RoundDone)

	// Nothing waits: 好的 is a message.
	rounds := f.count(`SELECT COUNT(*) FROM round WHERE task_id=?`, tk.ID)
	f.send(f.text(chatA, "好的"))
	l := f.started(task.Kiro)
	checkf(t, l.req.Prompt == "好的" && f.count(`SELECT COUNT(*) FROM round WHERE task_id=?`, tk.ID) == rounds+1, "好的 with nothing waiting %+v", l.req)
	f.waitRound(f.lastRoundOf(tk.ID), task.RoundDone)
}
