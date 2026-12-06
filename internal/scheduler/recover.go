package scheduler

import (
	"context"
	"fmt"
	"syscall"
	"time"

	"agentrelay/internal/proc"
	"agentrelay/internal/task"
)

// Recovery is what Recover found, for the "恢复在线" notice (R10.2) and
// doctor.
type Recovery struct {
	Reaped         int // leftover executor processes stopped
	Requeued       int // rounds back in the queue for their one replay
	NotDone        int // rounds interrupted a second time, or with a stop in progress
	InvalidConfig  int // pending runs whose line configuration changed
	Expired        int // approvals that waited across the restart
	UnknownPushes  int // pushes whose outcome is unknown
	PutBacksUndone int // put-backs and undos rolled back
	Started        int // runs started
}

// Recover runs once at startup, before Handle and Run: it stops leftover
// executor processes of the previous instance (the PID and start time on
// their runs), lets internal/task settle the database (task.Recover:
// interrupted runs, one replay per round with the original session,
// approvals expired, pushes unknown), rolls back put-backs a restart
// interrupted, shows all of it on the cards and starts the pending runs.
func (s *Scheduler) Recover(ctx context.Context) (Recovery, error) {
	var out Recovery
	live, err := s.store.RunningRuns(ctx)
	if err != nil {
		return out, err
	}
	for _, l := range live {
		if l.PID <= 0 || l.Started.IsZero() {
			continue
		}
		if err := s.cfg.Reap(l.PID, l.Started); err != nil {
			s.logf("scheduler: leftover process of run %d: %v", l.RunID, err)
			continue
		}
		out.Reaped++
	}
	cfgs, err := s.store.Configs(ctx)
	if err != nil {
		return out, err
	}
	rec, err := s.store.Recover(ctx, cfgs.Valid)
	if err != nil {
		return out, err
	}
	out.Requeued, out.NotDone, out.InvalidConfig = len(rec.Requeued), len(rec.NotDone)+len(rec.Stopped), len(rec.InvalidConfig)
	out.Expired, out.UnknownPushes = len(rec.ExpiredApprovals), len(rec.UnknownProxies)
	if s.cfg.PutBack != nil {
		outs, err := s.cfg.PutBack.Recover(ctx)
		if err != nil {
			s.logf("scheduler: put-back recovery: %v", err)
		}
		for _, o := range outs {
			out.PutBacksUndone++
			t, err := s.store.Task(ctx, o.TaskID)
			if err != nil {
				continue
			}
			if chat, err := s.chat(ctx, t.BindingID); err == nil {
				s.notify(ctx, TaskPutBack{Chat: chat, CardID: t.LatestCardID, TaskID: t.ID, Number: t.Number,
					Undo: o.Kind == task.RecordUndo, State: o.State, TaskState: o.TaskState, At: s.now()})
			}
		}
	}
	for _, id := range rec.ExpiredApprovals {
		if a, err := s.store.Approval(ctx, id); err == nil {
			s.approvalCard(ctx, a)
		}
	}
	unknown := map[int64]bool{}
	for _, r := range rec.Requeued {
		if sum, err := s.store.Round(ctx, r); err == nil {
			for _, p := range sum.Proxies {
				if p.State == task.ProxyUnknown {
					unknown[r] = true
				}
			}
		}
	}
	for _, r := range rec.Requeued {
		notes := []string{NoteRequeued}
		if unknown[r] {
			notes = append(notes, NotePushUnknown)
		}
		s.queuedCard(ctx, r, "", notes...)
	}
	s.endedCards(ctx, rec.NotDone, NoteReplyAgain)
	s.endedCards(ctx, rec.InvalidConfig, NoteReplyAgain)
	s.endedCards(ctx, rec.Stopped)
	for _, id := range rec.Runs {
		s.startRun(id)
		out.Started++
	}
	return out, nil
}

// reapLeftover stops the process group of a previous instance's executor
// when pid still has the recorded start time; a reused PID is left alone.
// Detached descendants of that process are not known after a restart.
func reapLeftover(pid int, started time.Time) error {
	now, err := proc.StartTime(pid)
	if err != nil || !now.Equal(started) {
		return nil // gone, or another process now has that PID
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		_ = syscall.Kill(-pid, sig)
		_ = syscall.Kill(pid, sig)
		deadline := time.Now().Add(proc.Grace)
		for time.Now().Before(deadline) {
			if t, err := proc.StartTime(pid); err != nil || !t.Equal(started) {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return fmt.Errorf("scheduler: process %d did not exit", pid)
}
