package scheduler

import (
	"context"
	"errors"
	"fmt"

	"agentrelay/internal/task"
)

// ErrNotAnnounced: the approval is still being announced (its card is not
// registered yet); the console asks again in a moment.
var ErrNotAnnounced = errors.New("scheduler: approval not announced yet")

// DecideConsole applies the owner's 同意 / 不同意 pressed in the console
// (控制台「等你确认」): the same first-decision-wins update as a button in
// the chat, recorded via console. Applied, it follows up exactly like a
// chat decision (cards, Codex judge, Kiro continuation). Not applied, it
// returns the decision that won and leaves everything as it is.
func (s *Scheduler) DecideConsole(ctx context.Context, approvalID int64, approve bool) (task.Decided, error) {
	a, err := s.store.Approval(ctx, approvalID)
	if err != nil {
		return task.Decided{}, err
	}
	if a.State == "pending" && a.CardID == 0 {
		return task.Decided{}, ErrNotAnnounced
	}
	decision := task.Declined
	if approve {
		decision = task.Approved
	}
	return s.decide(ctx, task.DecideInput{ApprovalID: approvalID, Decision: decision, Source: task.SourceButton,
		Via: task.ViaConsole, DedupKey: fmt.Sprintf("console:%d", approvalID)})
}

// StopConsole is 「中止」 pressed in the console: the same stop as the
// task card's button (R5.7), for the chat the task belongs to.
func (s *Scheduler) StopConsole(ctx context.Context, taskID int64) error {
	t, err := s.store.Task(ctx, taskID)
	if err != nil {
		return err
	}
	chat, err := s.chat(ctx, t.BindingID)
	if err != nil {
		return err
	}
	h := handler{s: s, chat: chat}
	res, err := h.applyStop(ctx, taskID, fmt.Sprintf("console-stop:%d:%d", taskID, s.now().UnixNano()))
	if err != nil || res.Duplicate {
		return err
	}
	s.stopped(ctx, res)
	return nil
}
