package scheduler

import (
	"context"
	"errors"
	"fmt"

	"agentrelay/internal/router"
	"agentrelay/internal/task"
)

// decide is the owner's decision on an approval: a button, a reply on the
// approval card (or on the task's card), or "同意 #n" for the task's one
// pending approval. Only the first decision counts (task.Decide); a later
// one gets the current state.
func (h handler) decide(ctx context.Context, a router.Action) error {
	id, taskID := a.ApprovalID, a.TaskID
	if a.Number != 0 {
		t, ok, err := h.target(ctx, a.Number)
		if !ok {
			return err
		}
		taskID = t.ID
	}
	if id == 0 {
		pending, err := h.s.store.PendingApprovalOf(ctx, taskID)
		if err != nil {
			return err
		}
		if pending == 0 {
			if taskID != 0 && a.Source != router.SourceButton {
				// The task waits for no confirmation: a lone 同意 / 不同意 is
				// what the owner says to it, so it goes on as a follow-up.
				return h.message(ctx, router.Action{Kind: router.Message, TaskID: taskID, Text: decisionWord(a)}, false)
			}
			number := a.Number
			if t, err := h.s.store.Task(ctx, taskID); err == nil {
				number = t.Number
			}
			return h.replyOnce(ctx, Reply{Kind: ReplyNoApproval, Number: number})
		}
		id = pending
	}
	info, err := h.s.store.Approval(ctx, id)
	if errors.Is(err, task.ErrNotFound) || err == nil && info.BindingID != h.chat.BindingID {
		return h.replyOnce(ctx, Reply{Kind: ReplyNotFound, Number: a.Number}) // another chat's approval is not found here
	}
	if err != nil {
		return err
	}
	decision, source := task.Declined, task.SourceReply
	if a.Approve {
		decision = task.Approved
	}
	if a.Source == router.SourceButton {
		source = task.SourceButton
	}
	d, err := h.s.decide(ctx, task.DecideInput{ApprovalID: id, Decision: decision, Source: source, DedupKey: h.ev.DedupKey})
	if err != nil || d.Duplicate || d.Applied {
		return err
	}
	if info, err = h.s.store.Approval(ctx, id); err == nil {
		h.s.approvalCard(ctx, info) // the card shows who decided, its buttons stay off
	}
	if source == task.SourceReply {
		return h.reply(ctx, Reply{Kind: ReplyAlreadyDecided, Number: info.Number, Decision: d.State, Source: d.Source})
	}
	return nil
}

// decisionWord is the word of a typed decision, as the follow-up's prompt.
func decisionWord(a router.Action) string {
	if a.Word != "" {
		return a.Word
	}
	if a.Approve {
		return "同意"
	}
	return "不同意"
}

// looseDecide reads a message to a task that waits for a confirmation
// as kiro-bridge did (router.LooseDecision): 合并、确认、可以、好的… approve
// it, 不要、取消、先不… decline it. The task is the one the message names
// (#n or a quoted card), else the chat's current task. A message that is
// more than the decision word goes to the task afterwards as a follow-up,
// so what else it says is not lost. done is false when the message is not
// a decision, or its task waits for none: it is then an ordinary message.
func (h handler) looseDecide(ctx context.Context, a router.Action) (done bool, err error) {
	if len(h.ev.Attachments) > 0 {
		return false, nil
	}
	approve, ok := router.LooseDecision(a.Text)
	if !ok {
		return false, nil
	}
	taskID := a.TaskID
	if a.Number != 0 {
		t, err := h.s.store.TaskByNumber(ctx, h.chat.BindingID, a.Number)
		if err != nil {
			return false, nil // the message path tells the owner
		}
		taskID = t.ID
	}
	if taskID == 0 {
		c, err := h.s.store.Chat(ctx, h.chat.BindingID)
		if err != nil {
			return false, err
		}
		taskID = c.CurrentTaskID
	}
	if taskID == 0 {
		return false, nil
	}
	id, err := h.s.store.PendingApprovalOf(ctx, taskID)
	if err != nil || id == 0 {
		return false, err
	}
	if err := h.decide(ctx, router.Action{Kind: router.Decide, ApprovalID: id, Approve: approve, Source: router.SourceReply}); err != nil {
		return true, err
	}
	if router.PureDecision(a.Text) {
		return true, nil
	}
	rest := h
	rest.ev.DedupKey = h.ev.DedupKey + "#message" // the decision claimed the event's own key
	return true, rest.message(ctx, router.Action{Kind: router.Message, TaskID: taskID, Text: a.Text}, false)
}

// stop is the owner's 停止 (R5.7): the task of a stop button or a quoted
// card, "#n", or the chat's current task (when it has nothing to stop, the
// chat's latest task that has). Other chats' tasks are not found.
func (h handler) stop(ctx context.Context, a router.Action) error {
	taskID := a.TaskID
	if a.Number != 0 {
		t, ok, err := h.target(ctx, a.Number)
		if !ok {
			return err
		}
		taskID = t.ID
	}
	if taskID == 0 {
		target, err := h.s.store.StopTarget(ctx, h.chat.BindingID)
		if err != nil {
			return err
		}
		if target == 0 {
			return h.replyOnce(ctx, Reply{Kind: ReplyNothingToStop})
		}
		taskID = target
	}
	res, err := h.applyStop(ctx, taskID, h.ev.DedupKey)
	if res.Duplicate {
		return nil
	}
	switch {
	case errors.Is(err, task.ErrNotFound):
		return h.reply(ctx, Reply{Kind: ReplyNotFound, Number: a.Number})
	case errors.Is(err, task.ErrNothingToStop):
		busy, _ := h.s.store.BusyTasks(ctx, h.chat.BindingID)
		return h.stopReply(ctx, a, Reply{Kind: ReplyNothingToStop, Number: res.Number, Running: busy})
	case err != nil:
		return err
	}
	h.s.stopped(ctx, res)
	busy, err := h.s.store.BusyTasks(ctx, h.chat.BindingID)
	if err != nil {
		return err
	}
	running := busy[:0]
	for _, n := range busy {
		if n != res.Number {
			running = append(running, n)
		}
	}
	return h.stopReply(ctx, a, Reply{Kind: ReplyStopped, Number: res.Number, CancelledQueued: res.CancelledQueued, Running: running})
}

// applyStop ends the rounds of taskID that the owner's stop reaches: the
// store ends them, and the executors of the runs in progress (also runs not
// claimed yet, e.g. a Kiro continuation still pushing) are cancelled. key
// is the event's dedup key for this task.
func (h handler) applyStop(ctx context.Context, taskID int64, key string) (task.StopResult, error) {
	unlock := h.s.lockTask(taskID)
	executing := h.s.taskRuns(taskID)
	res, err := h.s.store.Stop(ctx, task.StopInput{DedupKey: key, BindingID: h.chat.BindingID, TaskID: taskID})
	unlock()
	if err == nil && !res.Duplicate {
		for _, id := range executing {
			h.s.cancelRun(id)
		}
	}
	return res, err
}

// stopAll is /stop (R5.7): every task of this chat with a running or queued
// round stops, and one reply says how many. An event handled before stops
// nothing again and gets no second reply.
func (h handler) stopAll(ctx context.Context) error {
	busy, err := h.s.store.BusyTasks(ctx, h.chat.BindingID)
	if err != nil {
		return err
	}
	stopped, dups := 0, 0
	for _, number := range busy {
		t, err := h.s.store.TaskByNumber(ctx, h.chat.BindingID, number)
		if err != nil {
			return err
		}
		res, err := h.applyStop(ctx, t.ID, fmt.Sprintf("%s#%d", h.ev.DedupKey, t.ID))
		switch {
		case errors.Is(err, task.ErrNothingToStop):
			continue
		case err != nil:
			return err
		case res.Duplicate:
			dups++
			continue
		}
		h.s.stopped(ctx, res)
		stopped++
	}
	if dups > 0 && stopped == 0 {
		return nil
	}
	return h.reply(ctx, Reply{Kind: ReplyStopAll, Count: stopped})
}

// stopReply answers a stop with a reply message, except for a stop button:
// its card shows the stop, and a reply would arrive as a new message
// because a card callback has no message to reply under (kiro-bridge only
// patches the card).
func (h handler) stopReply(ctx context.Context, a router.Action, r Reply) error {
	if a.Source == router.SourceButton {
		return nil
	}
	return h.reply(ctx, r)
}

// stopped carries out a stop or timeout the store applied: running runs
// are cancelled (their executors reap them; finish records the reason),
// expired approvals are shown and their Codex judges woken, cancelled
// queued rounds and a round that ended at once are shown as not done.
func (s *Scheduler) stopped(ctx context.Context, res task.StopResult) {
	for _, id := range res.RunsToCancel {
		s.cancelRun(id)
	}
	for _, id := range res.ExpiredApprovals {
		s.signal(id)
		if a, err := s.store.Approval(ctx, id); err == nil {
			s.approvalCard(ctx, a)
		}
	}
	s.endedCards(ctx, res.QueuedRounds)
	if res.RoundEnded {
		s.endedCards(ctx, []int64{res.RoundID})
		s.startRun(res.Next.RunID)
	}
}

// timeOut ends a round over 30 minutes without output or 6 hours in total
// by the stop path with reason timed_out; the task's queued rounds go on.
func (s *Scheduler) timeOut(ctx context.Context, r task.TimedOutRound) {
	unlock := s.lockTask(r.TaskID)
	res, err := s.store.TimeOut(ctx, r.RoundID)
	unlock()
	if errors.Is(err, task.ErrConflict) {
		return // ended or stopped meanwhile
	}
	if err != nil {
		s.logf("scheduler: time out round %d: %v", r.RoundID, err)
		return
	}
	s.stopped(ctx, res)
}
