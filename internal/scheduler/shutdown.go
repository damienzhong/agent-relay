package scheduler

import (
	"context"
	"time"
)

// Shutdown is the background's stop, after StopIntake (design「macOS 分发及
// 启动」: stop 先停止接单，再取消并回收所有运行中的执行进程). Every run is
// cancelled and its executor reaps the processes. A run reaped in time is
// recorded interrupted (task.Store.InterruptRun) and its card says the
// background stopped (NoteRequeued: 后台停止了，重启后接着做): this is not
// the owner's stop, so the next start's Recover replays the round once
// (R7.2). A round with the owner's stop or a timeout pending gets no note;
// Recover ends it with that reason. When ctx ends first, Shutdown returns
// ctx.Err() and leaves the runs it could not wait for running in the
// database: the next Recover stops their processes by PID and start time,
// then replays them. Handle starts nothing afterwards. Call it once.
func (s *Scheduler) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.closed, s.stopping = true, true
	runs := make([]*runState, 0, len(s.runs))
	for _, rs := range s.runs {
		runs = append(runs, rs)
	}
	s.mu.Unlock()
	s.cancel()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	db := context.WithoutCancel(ctx)
	for _, rs := range runs {
		if !rs.isClaimed() {
			continue // no process was started: the run stays pending for the next start
		}
		changed, err := s.store.InterruptRun(db, rs.id)
		if err != nil {
			s.logf("scheduler: interrupt run %d: %v", rs.id, err)
			continue
		}
		if !changed || s.stopRequested(db, rs.info.RoundID) {
			continue
		}
		s.editRound(rs.info.RoundID, func(m *roundMem) {
			m.notes = addNote(m.notes, NoteRequeued)
			m.waiting = ""
		})
		s.stoppedCard(db, rs)
	}
	return nil
}

// StartRuns starts pending runs (the setup page resumed a line and
// promoted their queued rounds).
func (s *Scheduler) StartRuns(ids []int64) {
	for _, id := range ids {
		s.startRun(id)
	}
}

// stoppedCard shows a round whose run the background's stop interrupted:
// 正在做 with the note, without the stop button.
func (s *Scheduler) stoppedCard(ctx context.Context, rs *runState) {
	info := rs.info
	m := s.editRound(info.RoundID, func(*roundMem) {})
	var spent time.Duration
	if r, err := s.store.Round(ctx, info.RoundID); err == nil {
		spent = elapsed(r, s.now())
	}
	s.notify(ctx, TaskCard{Chat: rs.chat, CardID: s.cardOf(ctx, info.RoundID), TaskID: info.Task.ID, Number: info.Task.Number,
		RoundID: info.RoundID, Executor: info.Task.Executor, Kind: info.Workspace.Kind, State: CardRunning,
		FollowUp: info.RoundKind == "follow_up", Steps: m.steps, Kept: true, Notes: m.notes, Elapsed: spent})
}
