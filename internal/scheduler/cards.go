package scheduler

import (
	"context"
	"time"

	"agentrelay/internal/attachments"
	"agentrelay/internal/executor"
	"agentrelay/internal/task"
)

// endDetails are what the run that ended a round knows beyond the database.
type endDetails struct {
	reply     string
	test      *executor.TestResult
	errorCode string
	reason    string // the card's reason when the round's own does not say (needs owner: the pause reason)
	notes     []string
	// plan: the round's reply is a proposal to hand the job to planTeam.
	plan     bool
	planTeam string
}

// cardOf returns the round's task card, from memory or the database.
func (s *Scheduler) cardOf(ctx context.Context, roundID int64) int64 {
	if m := s.editRound(roundID, func(*roundMem) {}); m.cardID != 0 {
		return m.cardID
	}
	r, err := s.store.Round(ctx, roundID)
	if err != nil {
		return 0
	}
	s.editRound(roundID, func(m *roundMem) { m.cardID = r.CardID })
	return r.CardID
}

func elapsed(r task.RoundSummary, now time.Time) time.Duration {
	if r.StartedAt.IsZero() {
		return 0
	}
	if !r.EndedAt.IsZero() {
		now = r.EndedAt
	}
	return now.Sub(r.StartedAt)
}

// shownSteps is how many of a running round's latest steps its card lists
// (R3.6, kiro-bridge).
const shownSteps = 6

// runningCard shows the run's round as 正在做, with its last steps and the
// approval waiting for the owner.
func (s *Scheduler) runningCard(ctx context.Context, rs *runState) {
	info := rs.info
	card := s.cardOf(ctx, info.RoundID)
	m := s.editRound(info.RoundID, func(m *roundMem) {
		m.model, m.effort, m.route = info.Model, info.Effort, ""
		if rs.model != "" || rs.effort != "" || rs.routeReason != "" {
			m.model, m.effort, m.route = rs.model, rs.effort, rs.routeReason
		}
		if m.model == "" {
			m.model = rs.shownModel
		}
	})
	var spent time.Duration
	if r, err := s.store.Round(ctx, info.RoundID); err == nil {
		spent = elapsed(r, s.now())
	}
	s.notify(ctx, TaskCard{Chat: rs.chat, CardID: card, TaskID: info.Task.ID, Number: info.Task.Number, RoundID: info.RoundID,
		Executor: info.Task.Executor, Kind: info.Workspace.Kind, State: CardRunning, FollowUp: info.RoundKind == "follow_up",
		Steps: m.steps, StepCount: m.stepsN, Waiting: m.waiting, Stop: true, Kept: true, Notes: m.notes, Elapsed: spent,
		Model: m.model, Effort: m.effort, Route: m.route, FullAccess: m.full})
}

// roundEnded shows a round that ended (done, not done, needs owner): in a
// result message under the owner's message, so the phone rings, with the
// task card pointing to it; a round the owner stopped on its task card.
func (s *Scheduler) roundEnded(ctx context.Context, taskID, roundID int64, e endDetails) {
	defer s.forgetRound(roundID)
	t, err := s.store.Task(ctx, taskID)
	if err != nil {
		s.logf("scheduler: task %d: %v", taskID, err)
		return
	}
	r, err := s.store.Round(ctx, roundID)
	if err != nil {
		s.logf("scheduler: round %d: %v", roundID, err)
		return
	}
	chat, err := s.chat(ctx, t.BindingID)
	if err != nil {
		s.logf("%v", err)
		return
	}
	card := s.cardOf(ctx, roundID)
	m := s.editRound(roundID, func(m *roundMem) {
		for _, n := range e.notes {
			m.notes = addNote(m.notes, n)
		}
	})
	files, git := s.roundFiles(ctx, t, r)
	reason := r.Reason
	if reason == "" {
		reason = e.reason
	}
	state := CardNotDone
	switch r.State {
	case task.RoundDone:
		state, reason = CardDone, ""
	case task.RoundNeedsOwner:
		state = CardNeedsOwner
	}
	for _, p := range r.Proxies {
		if p.State == task.ProxyUnknown {
			m.notes = addNote(m.notes, NotePushUnknown)
		}
	}
	spent := elapsed(r, s.now())
	reply := e.reply
	var notSent []attachments.Refusal
	if reply != "" && s.cfg.Attachments != nil { // any final status sends its files (R5.14)
		reply, notSent = s.sendFiles(ctx, t, chat, roundID, card, m.replyTo, reply)
	}
	var result int64
	if r.Reason != task.ReasonCancelled {
		if result, err = s.store.RegisterCard(ctx, task.CardInput{Kind: task.CardReminder, TaskID: t.ID,
			Channel: string(chat.Channel), ChatID: chat.ChatID}); err != nil {
			s.logf("scheduler: result card of #%d: %v", t.Number, err) // the task card shows the end
		}
	}
	s.saveAnswer(ctx, t, roundID, r, reply, reason, files, git, e, notSent, m, spent)
	s.notify(ctx, TaskCard{Chat: chat, CardID: card, TaskID: t.ID, Number: t.Number, RoundID: roundID, Executor: t.Executor,
		Kind: t.Kind, State: state, FollowUp: r.Kind == "follow_up", Reply: reply, Files: files, Git: git, Test: e.test,
		Proxies: r.Proxies, Skipped: r.Declined, NotSent: notSent, Reason: reason, ErrorCode: e.errorCode,
		Kept: true, Notes: m.notes, Elapsed: spent, Credits: r.Credits, Result: result,
		InputTokens: r.InputTokens, OutputTokens: r.OutputTokens,
		Model: m.model, Effort: m.effort, Route: m.route, FullAccess: m.full,
		ContextPct: r.ContextPct, ContextKnown: r.ContextKnown, Quota: s.quota(t.Executor), EndedAt: s.now(),
		PlanRound: planRound(e.plan, roundID), PlanTeam: e.planTeam})
}

// sendFiles sends the files a done round's reply names (design「附件」) as
// replies under the owner's message, next to the result message (under
// the task card when this instance does not know the message), from the
// task's workspace or inbox only, and returns the reply without those
// lines and the files not sent.
func (s *Scheduler) sendFiles(ctx context.Context, t task.TaskInfo, chat Chat, roundID, card int64, owner, reply string) (string, []attachments.Refusal) {
	replyTo := owner
	if replyTo == "" && card != 0 {
		replyTo, _ = s.store.CardPlatformID(ctx, card) // "" until delivered: the files go as new messages
	}
	w, err := s.store.Workspace(ctx, t.WorkspaceID)
	if err != nil {
		s.logf("scheduler: workspace of #%d: %v", t.Number, err)
		return reply, nil
	}
	res, err := s.cfg.Attachments.Send(ctx, attachments.SendJob{Channel: chat.Channel, ChatID: chat.ChatID, TaskID: t.ID,
		Number: t.Number, RoundID: roundID, Workspace: w.RealPath, MoreFolders: moreFolders(w), Inbox: s.inboxDir(t.Number),
		ReplyTo: replyTo, Reply: reply})
	if err != nil {
		s.logf("scheduler: files of #%d: %v", t.Number, err)
	}
	return res.Reply, res.NotSent
}

// endedCards shows rounds that ended without a run of this instance (a
// stop of queued rounds, a restart) as not done.
func (s *Scheduler) endedCards(ctx context.Context, rounds []int64, notes ...string) {
	for _, id := range rounds {
		r, err := s.store.Round(ctx, id)
		if err != nil {
			s.logf("scheduler: round %d: %v", id, err)
			continue
		}
		s.roundEnded(ctx, r.TaskID, id, endDetails{notes: notes})
	}
}

// queuedCard shows a round as 排队中.
func (s *Scheduler) queuedCard(ctx context.Context, roundID int64, replyTo string, notes ...string) {
	r, err := s.store.Round(ctx, roundID)
	if err != nil {
		s.logf("scheduler: round %d: %v", roundID, err)
		return
	}
	t, err := s.store.Task(ctx, r.TaskID)
	if err != nil {
		return
	}
	chat, err := s.chat(ctx, t.BindingID)
	if err != nil {
		return
	}
	m := s.editRound(roundID, func(m *roundMem) {
		for _, n := range notes {
			m.notes = addNote(m.notes, n)
		}
	})
	s.notify(ctx, TaskCard{Chat: chat, CardID: s.cardOf(ctx, roundID), ReplyTo: replyTo, TaskID: t.ID, Number: t.Number,
		RoundID: roundID, Executor: t.Executor, Kind: t.Kind, State: CardQueued, FollowUp: r.Kind == "follow_up", Kept: true,
		Notes: m.notes})
}

// roundFiles is what the card shows of the workspace at the end of a round
// (design「工作区」文件清单): the round's file list, and for a git
// workspace the branch checked out now.
func (s *Scheduler) roundFiles(ctx context.Context, t task.TaskInfo, r task.RoundSummary) ([]FileChange, *GitStats) {
	files := make([]FileChange, 0, len(r.Files))
	for _, f := range r.Files {
		files = append(files, FileChange{Path: f.Path, Change: f.Change})
	}
	if t.Kind != task.KindGit {
		return files, nil
	}
	w, err := s.store.Workspace(ctx, t.WorkspaceID)
	if err != nil {
		s.logf("scheduler: workspace of #%d: %v", t.Number, err)
		return files, nil
	}
	branch, err := s.currentBranch(ctx, w, w.Folder(w.RealPath)) // the card's branch line: the primary folder
	if err != nil {
		s.logf("scheduler: branch of #%d: %v", t.Number, err)
	}
	return files, &GitStats{Branch: branch}
}

// quota is the Kiro account's credits for a result card, "" for Codex or
// when unknown.
func (s *Scheduler) quota(ex task.Executor) string {
	if ex != task.Kiro || s.cfg.Quota == nil {
		return ""
	}
	return s.cfg.Quota()
}

func planRound(plan bool, roundID int64) int64 {
	if plan {
		return roundID
	}
	return 0
}
