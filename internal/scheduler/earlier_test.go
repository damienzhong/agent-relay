package scheduler

import (
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/task"
)

// A Kiro run whose action waits for the owner goes on and often finishes
// the task without it: its answer is on the result card, before what the
// continuation said after the owner's decision.
func TestResultCardKeepsTheAnswerBeforeTheApproval(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	k := f.exec[task.Kiro]
	answered := func(l *live) executor.Result {
		l.cb.OnOutput()
		l.judge(askInstall)
		return executor.Result{Outcome: executor.PausedForApproval, Reply: "分析结论：核心账本做得深，新用户进不来。"}
	}
	k.then(answered, done("你放行的那条命令已经跑完。"))
	f.send(f.text(chatA, "从用户的角度分析这个 app"))
	first := f.started(task.Kiro)
	round := f.lastRound(chatA)
	a := f.pendingApproval(f.taskOf(round).ID)
	f.eventually("the run paused", func() bool {
		return f.str(`SELECT state FROM run WHERE id=?`, first.req.Run) == string(task.RunPausedForApproval)
	})
	f.approve(chatA, a, true)
	f.started(task.Kiro)
	f.waitRound(round, task.RoundDone)
	want := "分析结论：核心账本做得深，新用户进不来。\n\n---\n\n**你确认之后：**\n\n你放行的那条命令已经跑完。"
	if got := f.endCard(round).Reply; got != want {
		t.Fatalf("result card reply\n%q, want\n%q", got, want)
	}
	if got := withEarlier(nil, "只有一段"); got != "只有一段" {
		t.Fatalf("no earlier reply: %q", got)
	}
}
