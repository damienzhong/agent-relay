package scheduler

import (
	"slices"
	"testing"

	"agentrelay/internal/task"
)

// With at most one run at once, a second task waits 排队中 with the note and
// starts when the first ends; a stop while it waits ends it without a run.
func TestMaxRuns(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.s.cfg.Options = func() Options { return Options{MaxRuns: 1} }
	release := make(chan struct{})
	k := f.exec[task.Kiro]
	k.then(hold(release))
	f.send(f.text(chatA, "第一件"))
	f.started(task.Kiro)
	r1 := f.lastRound(chatA)
	f.send(f.text(chatA, "/new 第二件"))
	r2 := f.lastRound(chatA)
	f.eventually("the second waits", func() bool {
		cards := f.rec.taskCards(r2)
		return len(cards) > 0 && cards[len(cards)-1].State == CardQueued && slices.Contains(cards[len(cards)-1].Notes, NoteWaitingSlot)
	})
	checkf(t, len(k.requests()) == 1, "%d runs started", len(k.requests()))
	close(release)
	f.waitRound(r1, task.RoundDone)
	f.started(task.Kiro)
	f.waitRound(r2, task.RoundDone)

	// A third waits behind a fourth's hold, then is stopped while waiting.
	release2 := make(chan struct{})
	k.then(hold(release2))
	f.send(f.text(chatA, "/new 第三件"))
	f.started(task.Kiro)
	r3 := f.lastRound(chatA)
	f.send(f.text(chatA, "/new 第四件"))
	r4 := f.lastRound(chatA)
	f.eventually("the fourth waits", func() bool {
		cards := f.rec.taskCards(r4)
		return len(cards) > 0 && cards[len(cards)-1].State == CardQueued
	})
	if err := f.s.StopConsole(f.ctx, f.taskOf(r4).ID); err != nil {
		t.Fatal(err)
	}
	f.waitRound(r4, task.RoundNotDone+"/cancelled")
	n := len(k.requests())
	close(release2)
	f.waitRound(r3, task.RoundDone)
	f.idle()
	checkf(t, len(k.requests()) == n, "the stopped round ran")
}
