package scheduler

import (
	"context"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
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

// TestShutdownInterruptsAndTheNextStartReplays: the background's stop
// cancels a running round, waits for its process, records the run
// interrupted (not the owner's stop: the round is not ended) and shows
// 后台停止了 on its card without the stop button; the next start replays
// the round once and it finishes. A pending run nobody started stays
// pending and starts at the next start too.
func TestShutdownInterruptsAndTheNextStartReplays(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	codex := f.exec[task.Codex]
	codex.then(hold(make(chan struct{})))
	f.send(f.text(chatA, "/new 跑一个长任务"))
	f.started(task.Codex)
	running := f.lastRound(chatA)
	f.waitRound(running, task.RoundRunning)
	f.s.StopIntake()
	f.send(f.text(chatA, "/new 停接单之后到的消息"))
	late := f.lastRound(chatA)

	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	if err := f.s.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if got := f.str(`SELECT state FROM run WHERE round_id=?`, running); got != "interrupted" {
		t.Errorf("run of the running round %s, want interrupted", got)
	}
	if got := f.roundState(running); got != task.RoundRunning {
		t.Errorf("round %s after Shutdown, want running (replayed at the next start)", got)
	}
	if got := f.str(`SELECT state FROM run WHERE round_id=?`, late); got != "pending" {
		t.Errorf("run of the late round %s, want pending", got)
	}
	cards := f.rec.taskCards(running)
	last := cards[len(cards)-1]
	if last.State != CardRunning || last.Stop || len(last.Notes) == 0 || last.Notes[len(last.Notes)-1] != NoteRequeued {
		t.Errorf("last card after Shutdown %+v, want running with note %s and no stop button", last, NoteRequeued)
	}

	f.s = f.newScheduler()
	rec, err := f.s.Recover(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Requeued != 1 || rec.Reaped != 0 {
		t.Errorf("recovery %+v, want 1 requeued and nothing to reap", rec)
	}
	for i := 0; i < 2; i++ {
		f.started(task.Codex)
	}
	f.waitRound(running, task.RoundDone)
	f.waitRound(late, task.RoundDone)
	if got := f.count(`SELECT replay_count FROM round WHERE id=?`, running); got != 1 {
		t.Errorf("replay_count %d, want 1", got)
	}
}

// TestSessionKnownBeforeTheRunEnds: an executor reports its session as
// soon as it has one; a round the background's stop interrupted is replayed
// on that session (Kiro --resume-id, Codex thread/resume), although its
// run never finished.
func TestSessionKnownBeforeTheRunEnds(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	codex := f.exec[task.Codex]
	codex.then(func(l *live) executor.Result {
		l.cb.OnSession("thread-early")
		l.cb.OnOutput()
		<-l.ctx.Done()
		return executor.Result{Outcome: executor.Cancelled}
	})
	f.send(f.text(chatA, "/new 第一轮就被打断"))
	f.started(task.Codex)
	round := f.lastRound(chatA)
	f.eventually("the session recorded", func() bool {
		return f.str(`SELECT COALESCE(session_id, '') FROM task WHERE id=?`, f.taskOf(round).ID) == "thread-early"
	})
	f.s.StopIntake()
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	if err := f.s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	f.s = f.newScheduler()
	if _, err := f.s.Recover(f.ctx); err != nil {
		t.Fatal(err)
	}
	if l := f.started(task.Codex); l.req.SessionID != "thread-early" {
		t.Errorf("replay resumes session %q, want thread-early", l.req.SessionID)
	}
	f.waitRound(round, task.RoundDone)
}

// TestShutdownDeadline: when the executor does not give its process up
// before the deadline, Shutdown returns the context's error and leaves the
// run running, so the next start reaps it by PID and replays the round.
func TestShutdownDeadline(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Kiro)
	kiro := f.exec[task.Kiro]
	stuck := make(chan struct{})
	defer close(stuck)
	kiro.then(func(l *live) executor.Result {
		l.cb.OnOutput()
		<-stuck // ignores cancellation, like a process that will not die
		return executor.Result{Outcome: executor.Cancelled}
	})
	f.send(f.text(chatA, "/new 不肯停的任务"))
	f.started(task.Kiro)
	round := f.lastRound(chatA)
	f.waitRound(round, task.RoundRunning)
	f.s.StopIntake()
	ctx, cancel := context.WithTimeout(f.ctx, 200*time.Millisecond)
	defer cancel()
	if err := f.s.Shutdown(ctx); err == nil {
		t.Fatal("Shutdown returned nil past its deadline")
	}
	if got := f.str(`SELECT state FROM run WHERE round_id=?`, round); got != "running" {
		t.Errorf("run %s after a missed deadline, want running", got)
	}
}

// cleanedSessions records the copies the daily cleanup reports removed.
type cleanedSessions struct {
	mu   sync.Mutex
	gone []int64
}

func (c *cleanedSessions) List(context.Context, Chat) (SessionList, error) { return SessionList{}, nil }
func (c *cleanedSessions) Use(context.Context, Chat, SessionPick, string) (string, error) {
	return "", nil
}
func (c *cleanedSessions) Resume(context.Context, Chat, string, string) (string, error) {
	return "", nil
}
func (c *cleanedSessions) FromNotice(context.Context, Chat, string, string) (int64, string, error) {
	return 0, "", nil
}
func (c *cleanedSessions) TaskCleaned(_ context.Context, taskID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gone = append(c.gone, taskID)
	return nil
}

// TestDailyCleanupTellsSessions: a Sessions that is a TaskCleaner (task 18
// deletes the Codex fork there) hears of every idle task the daily cleanup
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
		t.Errorf("TaskCleaned for %v, want only task %d", cs.gone, idle.ID)
	}
}
