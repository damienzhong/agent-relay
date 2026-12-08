package scheduler

import (
	"testing"

	"agentrelay/internal/task"
)

// TestLoneCommandWordsNeitherCreateNorContinue: a command word sent alone,
// without a quoted card or #n, opens no task and adds no round to the
// current task; every one gets its usage, and a redelivery no second
// reply. A lone 停止 with nothing running says so. The command words are
// only 同意, 不同意 and 停止 (task 23); 放回 and the like are messages.
func TestLoneCommandWordsNeitherCreateNorContinue(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Codex)
	f.send(f.text(chatA, "整理一下 a.txt"))
	f.started(task.Codex)
	first := f.lastRound(chatA)
	f.waitRound(first, task.RoundDone)
	tasks, rounds := f.tasks(), f.rounds()
	for _, w := range []string{"同意", "不同意", "#1"} {
		f.send(f.text(chatA, w))
		if r := f.lastReply(); r.Kind != ReplyUsage || r.Word == "" {
			t.Errorf("%q: reply %+v", w, r)
		}
	}
	f.send(f.text(chatA, "停止"))
	if r := f.lastReply(); r.Kind != ReplyNothingToStop {
		t.Errorf("停止: reply %+v", r)
	}
	if f.tasks() != tasks || f.rounds() != rounds {
		t.Errorf("tasks %d -> %d, rounds %d -> %d", tasks, f.tasks(), rounds, f.rounds())
	}
	ev := f.send(f.text(chatA, "同意"))
	n := len(f.rec.replies())
	if err := f.s.Handle(f.ctx, ev); err != nil {
		t.Fatal(err)
	}
	if got := len(f.rec.replies()); got != n {
		t.Errorf("redelivered word answered again: %d replies, want %d", got, n)
	}
	if got := len(f.exec[task.Codex].requests()); got != 1 {
		t.Errorf("executor runs = %d, want 1", got)
	}
}
