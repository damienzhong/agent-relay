package scheduler

import (
	"testing"

	"agentrelay/internal/task"
)

// TestLoneCommandWords: when the current task waits for no confirmation, a
// lone 同意 or 不同意 is what the owner says to it and goes on as a
// follow-up (the owner's choice, 2026-12-17), quoting the task's card or
// not; a redelivery adds nothing. A lone #1 still gets its usage, and a
// lone 停止 with nothing running says so. With no current task a lone
// 同意 gets its usage and opens nothing.
func TestLoneCommandWords(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Codex)
	f.send(f.text(chatA, "同意"))
	if r := f.lastReply(); r.Kind != ReplyUsage || f.tasks() != 0 {
		t.Fatalf("同意 with no task: reply %+v, tasks %d", r, f.tasks())
	}
	f.send(f.text(chatA, "整理一下 a.txt"))
	f.started(task.Codex)
	first := f.lastRound(chatA)
	f.waitRound(first, task.RoundDone)
	t1 := f.taskOf(first)
	tasks := f.tasks()

	f.exec[task.Codex].then(done("好的"))
	ev := f.send(f.text(chatA, "同意"))
	l := f.started(task.Codex)
	r := f.lastRound(chatA)
	checkf(t, f.taskOf(r).ID == t1.ID && l.req.Prompt == "同意", "lone 同意: task %+v prompt %q", f.taskOf(r), l.req.Prompt)
	f.waitRound(r, task.RoundDone)
	rounds := f.rounds()
	if err := f.s.Handle(f.ctx, ev); err != nil {
		t.Fatal(err)
	}
	checkf(t, f.rounds() == rounds, "redelivered 同意 added a round: %d -> %d", rounds, f.rounds())

	// On the task's card: 不同意 goes to that task too.
	f.exec[task.Codex].then(done("那就不改"))
	f.send(f.quoting(chatA, f.cardOf(r), "不同意"))
	l = f.started(task.Codex)
	r2 := f.lastRound(chatA)
	checkf(t, f.taskOf(r2).ID == t1.ID && l.req.Prompt == "不同意", "quoted 不同意: task %+v prompt %q", f.taskOf(r2), l.req.Prompt)
	f.waitRound(r2, task.RoundDone)

	f.send(f.text(chatA, "#1"))
	if r := f.lastReply(); r.Kind != ReplyUsage || r.Word == "" {
		t.Errorf("#1: reply %+v", r)
	}
	f.send(f.text(chatA, "停止"))
	if r := f.lastReply(); r.Kind != ReplyNothingToStop {
		t.Errorf("停止: reply %+v", r)
	}
	checkf(t, f.tasks() == tasks, "tasks %d -> %d", tasks, f.tasks())
}
