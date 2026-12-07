package scheduler

import (
	"context"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/task"
)

// TestStopIntakeKeepsArrivalsForTheNextStart: once the background stops
// taking work (StopIntake, the first step of `agentrelay stop`), a running
// round goes on, a new message is recorded with its run pending and no
// executor starts; after the restart Recover starts it, and the round that
// was running when the background stopped is replayed once.
func TestStopIntakeKeepsArrivalsForTheNextStart(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	codex := f.exec[task.Codex]
	release := make(chan struct{})
	codex.then(hold(release))
	f.send(f.text(chatA, "/new 跑一个长任务"))
	f.started(task.Codex)
	running := f.lastRound(chatA)
	f.waitRound(running, task.RoundRunning)

	f.s.StopIntake()
	f.send(f.text(chatA, "/new 停接单之后到的消息"))
	late := f.lastRound(chatA)
	if late == running {
		t.Fatal("the late message made no round")
	}
	if got := f.str(`SELECT state FROM run WHERE round_id=?`, late); got != "pending" {
		t.Fatalf("run of the late round %s, want pending", got)
	}
	f.s.Tick(f.ctx) // a tick does not start it either
	select {
	case <-codex.starts:
		t.Fatal("a run started after StopIntake")
	case <-time.After(100 * time.Millisecond):
	}
	if got := f.roundState(running); got != task.RoundRunning {
		t.Errorf("running round %s after StopIntake", got)
	}

	rec := f.restart() // Close cancels the held run and leaves it running in the database
	if rec.Requeued != 1 {
		t.Errorf("requeued %d, want 1 (the running round)", rec.Requeued)
	}
	for i := 0; i < 2; i++ {
		f.started(task.Codex)
	}
	f.waitRound(late, task.RoundDone)
	f.waitRound(running, task.RoundDone)
	if got := f.count(`SELECT replay_count FROM round WHERE id=?`, running); got != 1 {
		t.Errorf("replay_count %d, want 1", got)
	}
}

// cleanedSessions records the copies the daily cleanup reports removed.
type cleanedSessions struct {
	mu   sync.Mutex
	gone []int64
}

func (c *cleanedSessions) List(context.Context, Chat) (string, error) { return "", nil }
func (c *cleanedSessions) Use(context.Context, Chat, int, string) (string, error) {
	return "", nil
}
func (c *cleanedSessions) FromNotice(context.Context, Chat, string, string) (int64, string, error) {
	return 0, "", nil
}
func (c *cleanedSessions) CopyCleaned(_ context.Context, taskID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gone = append(c.gone, taskID)
	return nil
}

// TestDailyCleanupTellsSessions: a Sessions that is a CopyCleaner (task 18
// deletes the Codex fork there) hears of every copy the daily cleanup
// removed, and of no other.
func TestDailyCleanupTellsSessions(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Codex)
	cs := &cleanedSessions{}
	f.s.cfg.Sessions = cs
	f.send(f.text(chatA, "/new 第一件"))
	f.started(task.Codex)
	idle := f.taskOf(f.lastRound(chatA))
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	f.send(f.text(chatA, "/new 第二件"))
	f.started(task.Codex)
	recent := f.taskOf(f.lastRound(chatA))
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	f.idle()
	f.clock.Advance(8 * 24 * time.Hour)
	f.sql(`UPDATE task SET last_activity_at=? WHERE id=?`, f.clock.Now().Add(-time.Hour).UnixMilli(), recent.ID)
	f.s.Daily(f.ctx)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if len(cs.gone) != 1 || cs.gone[0] != idle.ID {
		t.Errorf("CopyCleaned for %v, want only task %d", cs.gone, idle.ID)
	}
}
