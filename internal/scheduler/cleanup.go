package scheduler

import (
	"context"
	"errors"
	"os"
	"time"

	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/task"
)

// IdlePeriod is how long a task goes without a new round before the daily
// cleanup removes what AgentRelay keeps for it (design「附件」收件目录).
const IdlePeriod = 7 * 24 * time.Hour

// KeptCopy is what doctor listed of the copy cleanup. There are no copies
// any more (task 23); doctor stops asking in a later step.
type KeptCopy struct {
	TaskID       int64
	Number       int64
	Kind         string
	Path         string
	LastActivity time.Time
	Reason       string
	Err          string
}

// KeptCopies is always empty: tasks work in the workspace itself.
func (s *Scheduler) KeptCopies() []KeptCopy { return nil }

// cleanIdle is the daily cleanup of tasks without a new round for
// IdlePeriod and without a round in progress or queued: their inbox
// inbox/<n>/ and dedicated Kiro agent configuration are removed, and a
// Sessions that is a TaskCleaner deletes what it keeps for them (the Codex
// fork of an imported thread). Each task is handled under its inbox lock
// with its state read again, so a round accepted meanwhile keeps its
// inbox. The workspace is never touched.
func (s *Scheduler) cleanIdle(ctx context.Context) {
	now := s.now()
	idle, err := s.store.IdleTasks(ctx, now.Add(-IdlePeriod))
	if err != nil {
		s.logf("scheduler: idle task cleanup: %v", err)
		return
	}
	for _, it := range idle {
		s.cleanTask(ctx, it.TaskID, now)
	}
}

func (s *Scheduler) cleanTask(ctx context.Context, taskID int64, now time.Time) {
	unlock := s.lockInbox(taskID)
	defer unlock()
	it, err := s.store.IdleTaskOf(ctx, taskID)
	if err != nil {
		if !errors.Is(err, task.ErrNotFound) {
			s.logf("scheduler: idle task %d: %v", taskID, err)
		}
		return
	}
	if it.Busy || now.Sub(it.LastActivity) <= IdlePeriod {
		return // a round came meanwhile
	}
	paths := []string{s.inboxDir(it.Number)}
	if s.cfg.KiroHome != "" {
		paths = append(paths, kiro.AgentFile(s.cfg.KiroHome, it.Number))
	}
	for _, p := range paths {
		if err := os.RemoveAll(p); err != nil {
			s.logf("scheduler: cleanup of #%d: %v", it.Number, err)
		}
	}
	if tc, ok := s.cfg.Sessions.(TaskCleaner); ok {
		if err := tc.TaskCleaned(ctx, taskID); err != nil {
			s.logf("scheduler: cleanup of #%d: %v", it.Number, err)
		}
	}
}
