package scheduler

import (
	"context"
	"errors"

	"agentrelay/internal/putback"
	"agentrelay/internal/router"
	"agentrelay/internal/task"
	"agentrelay/internal/worktree"
)

// putBackTarget resolves the task of 放回, 先不放 and 撤回: a button or a
// quoted card, or "#n".
func (h handler) putBackTarget(ctx context.Context, a router.Action) (task.TaskInfo, bool, error) {
	if a.Number != 0 {
		return h.target(ctx, a.Number)
	}
	t, err := h.s.store.Task(ctx, a.TaskID)
	if errors.Is(err, task.ErrNotFound) || err == nil && t.BindingID != h.chat.BindingID {
		return t, false, h.replyOnce(ctx, Reply{Kind: ReplyNotFound})
	}
	return t, err == nil, err
}

// merge answers 放回 and 撤回 on a git task: it merges on the computer.
func (h handler) merge(ctx context.Context, t task.TaskInfo) error {
	return h.replyOnce(ctx, Reply{Kind: ReplyMerge, Number: t.Number, Branch: t.Branch, MergeCommand: worktree.MergeCommand(t.Branch)})
}

func putBackSource(a router.Action) string {
	if a.Source == router.SourceButton {
		return "button"
	}
	return "reply"
}

// putBack is 放回 (R5.10): the decision is task.RequestPutBack's conditional
// update, the writing is PutBack's.
func (h handler) putBack(ctx context.Context, a router.Action) error {
	t, ok, err := h.putBackTarget(ctx, a)
	if !ok {
		return err
	}
	if t.Kind == task.KindGit {
		return h.merge(ctx, t)
	}
	round := int64(0)
	if a.Source == router.SourceButton {
		round = a.RoundID // only the newest card's buttons count; replies may quote any card of the task
	}
	res, err := h.s.store.RequestPutBack(ctx, task.PutBackInput{DedupKey: h.ev.DedupKey, BindingID: h.chat.BindingID, TaskID: t.ID,
		Source: putBackSource(a), RoundID: round})
	if res.Duplicate {
		return nil
	}
	if r, refused := putBackRefusal(err); refused {
		return h.reply(ctx, Reply{Kind: ReplyPutBackRefused, Number: t.Number, Reason: r})
	}
	if err != nil {
		return err
	}
	if !res.Applied {
		return h.reply(ctx, Reply{Kind: ReplyPutBackRefused, Number: t.Number, Reason: RefuseNothing})
	}
	h.s.runPutBack(ctx, h, t, res.PutBackID)
	return nil
}

func (h handler) notNow(ctx context.Context, a router.Action) error {
	t, ok, err := h.putBackTarget(ctx, a)
	if !ok {
		return err
	}
	if t.Kind == task.KindGit {
		return h.merge(ctx, t)
	}
	round := int64(0)
	if a.Source == router.SourceButton {
		round = a.RoundID
	}
	res, err := h.s.store.NotNow(ctx, task.PutBackInput{DedupKey: h.ev.DedupKey, BindingID: h.chat.BindingID, TaskID: t.ID,
		Source: putBackSource(a), RoundID: round})
	if res.Duplicate {
		return nil
	}
	if r, refused := putBackRefusal(err); refused {
		return h.reply(ctx, Reply{Kind: ReplyPutBackRefused, Number: t.Number, Reason: r})
	}
	if err != nil {
		return err
	}
	if res.Applied {
		h.s.notify(ctx, TaskPutBack{Chat: h.chat, CardID: t.LatestCardID, TaskID: t.ID, Number: t.Number, State: task.PutBackNotNow,
			TaskState: res.State, At: h.s.now()})
	}
	return h.reply(ctx, Reply{Kind: ReplyNotNow, Number: t.Number, Changed: res.Applied})
}

// undo is 撤回 of the task's latest put-back, within 7 days.
func (h handler) undo(ctx context.Context, a router.Action) error {
	t, ok, err := h.putBackTarget(ctx, a)
	if !ok {
		return err
	}
	if t.Kind == task.KindGit {
		return h.merge(ctx, t)
	}
	res, err := h.s.store.RequestUndo(ctx, task.UndoInput{DedupKey: h.ev.DedupKey, BindingID: h.chat.BindingID, TaskID: t.ID,
		Source: putBackSource(a), RoundID: a.RoundID})
	if res.Duplicate {
		return nil
	}
	if r, refused := putBackRefusal(err); refused {
		return h.reply(ctx, Reply{Kind: ReplyUndoRefused, Number: t.Number, Reason: r})
	}
	if err != nil {
		return err
	}
	if !res.Applied {
		return h.reply(ctx, Reply{Kind: ReplyUndoRefused, Number: t.Number, Reason: RefuseNothing})
	}
	h.s.runPutBack(ctx, h, t, res.PutBackID)
	return nil
}

// choose is the one choice on a conflict card: its button, a reply on it,
// or "#n 都用 AI 的" for the task's record waiting for a choice.
func (h handler) choose(ctx context.Context, a router.Action) error {
	id := a.PutBackID
	var t task.TaskInfo
	if id == 0 {
		var ok bool
		var err error
		if t, ok, err = h.putBackTarget(ctx, a); !ok {
			return err
		}
		if id, err = h.s.store.WaitingChoiceOf(ctx, t.ID); err != nil {
			return err
		}
		if id == 0 {
			return h.replyOnce(ctx, Reply{Kind: ReplyNoChoice, Number: t.Number})
		}
	}
	res, err := h.s.store.ChoosePutBack(ctx, task.ChoiceInput{DedupKey: h.ev.DedupKey, BindingID: h.chat.BindingID, PutBackID: id,
		Choice: a.Choice, Source: putBackSource(a)})
	if res.Duplicate {
		return nil
	}
	if errors.Is(err, task.ErrNotFound) {
		return h.reply(ctx, Reply{Kind: ReplyNotFound, Number: a.Number})
	}
	if errors.Is(err, task.ErrWorkspaceRemoved) {
		return h.reply(ctx, Reply{Kind: ReplyPutBackRefused, Number: t.Number, Reason: RefuseWorkspaceRemoved})
	}
	if err != nil {
		return err
	}
	if !res.Applied {
		return h.reply(ctx, Reply{Kind: ReplyChoiceStale, Number: t.Number})
	}
	if t.ID == 0 {
		rec, _, err := h.s.store.LoadPutBack(ctx, id)
		if err != nil {
			return err
		}
		if t, err = h.s.store.Task(ctx, rec.TaskID); err != nil {
			return err
		}
	}
	h.s.runPutBack(ctx, h, t, id)
	return nil
}

func putBackRefusal(err error) (string, bool) {
	for e, r := range map[error]string{
		task.ErrRoundInProgress: RefuseRoundInProgress, task.ErrChoicePending: RefuseChoicePending,
		task.ErrNotLatestRound: RefuseNotLatest, task.ErrPutBackBusy: RefuseBusy, task.ErrWorkspaceRemoved: RefuseWorkspaceRemoved,
		task.ErrNothingToUndo: RefuseNothing, task.ErrAlreadyUndone: RefuseAlreadyUndone, task.ErrUndoSuperseded: RefuseUndoSuperseded,
		task.ErrUndoExpired: RefuseUndoExpired, task.ErrNotFound: RefuseNothing,
	} {
		if errors.Is(err, e) {
			return r, true
		}
	}
	return "", false
}

// runPutBack writes the record (put-back, undo, or the chosen conflicts)
// and shows the outcome: the task card's put-back state and a reply, or a
// conflict card.
func (s *Scheduler) runPutBack(ctx context.Context, h handler, t task.TaskInfo, id int64) {
	if s.cfg.PutBack == nil {
		s.logf("scheduler: put-back %d: no PutBack service", id)
		h.reply(ctx, Reply{Kind: ReplyPutBackFailed, Number: t.Number, Reason: "error"})
		return
	}
	out, err := s.cfg.PutBack.Run(ctx, id)
	if err != nil {
		s.logf("scheduler: put-back %d: %v", id, err)
		h.reply(ctx, Reply{Kind: ReplyPutBackFailed, Number: t.Number, Reason: "error"})
		return
	}
	s.putBackOutcome(ctx, h.chat, h.ev.MessageID, t, out)
}

func (s *Scheduler) putBackOutcome(ctx context.Context, chat Chat, replyTo string, t task.TaskInfo, out putback.Outcome) {
	undo := out.Kind == task.RecordUndo
	ws, _ := s.store.Workspace(ctx, t.WorkspaceID)
	if out.State == task.RecordWaitingChoice {
		card, err := s.store.RegisterCard(ctx, task.CardInput{Kind: task.CardConflict, TaskID: t.ID, PutBackID: out.ID,
			Channel: string(chat.Channel), ChatID: chat.ChatID})
		if err != nil {
			s.logf("scheduler: conflict card of put-back %d: %v", out.ID, err)
		}
		s.notify(ctx, ConflictCard{Chat: chat, CardID: card, PutBackID: out.ID, TaskID: t.ID, Number: t.Number, Undo: undo,
			Conflicts: out.Conflicts})
		if len(out.Written) > 0 || len(out.Held) > 0 {
			s.notify(ctx, TaskPutBack{Chat: chat, CardID: t.LatestCardID, TaskID: t.ID, Number: t.Number, Undo: undo,
				State: out.State, At: s.now(), Written: out.Written, Held: out.Held})
		}
		return
	}
	if rec, _, err := s.store.LoadPutBack(ctx, out.ID); err == nil && rec.Choice != "" {
		// RegisterCard returns the conflict card the record already has.
		card, err := s.store.RegisterCard(ctx, task.CardInput{Kind: task.CardConflict, TaskID: t.ID, PutBackID: out.ID,
			Channel: string(chat.Channel), ChatID: chat.ChatID})
		if err != nil {
			s.logf("scheduler: conflict card of put-back %d: %v", out.ID, err)
		}
		s.notify(ctx, ConflictCard{Chat: chat, CardID: card, PutBackID: out.ID, TaskID: t.ID, Number: t.Number, Undo: undo,
			Choice: rec.Choice})
	}
	s.notify(ctx, TaskPutBack{Chat: chat, CardID: t.LatestCardID, TaskID: t.ID, Number: t.Number, Undo: undo, State: out.State,
		TaskState: out.TaskState, At: s.now(), Written: out.Written, Kept: out.Kept, Held: out.Held})
	kind := ReplyPutBackDone
	switch {
	case out.State != task.RecordDone:
		kind = ReplyPutBackFailed
	case undo:
		kind = ReplyUndoDone
	}
	s.notify(ctx, Reply{Chat: chat, ReplyTo: replyTo, Kind: kind, Number: t.Number, Workspace: &ws, PutBack: &out})
}
