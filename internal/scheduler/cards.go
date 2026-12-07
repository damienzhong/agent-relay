package scheduler

import (
	"context"
	"strconv"
	"strings"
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

// runningCard shows the run's round as 正在做, with its last steps and the
// approval waiting for the owner.
func (s *Scheduler) runningCard(ctx context.Context, rs *runState) {
	info := rs.info
	card := s.cardOf(ctx, info.RoundID)
	m := s.editRound(info.RoundID, func(*roundMem) {})
	var spent time.Duration
	if r, err := s.store.Round(ctx, info.RoundID); err == nil {
		spent = elapsed(r, s.now())
	}
	s.notify(ctx, TaskCard{Chat: rs.chat, CardID: card, TaskID: info.Task.ID, Number: info.Task.Number, RoundID: info.RoundID,
		Executor: info.Task.Executor, Kind: info.Workspace.Kind, State: CardRunning, FollowUp: info.RoundKind == "follow_up",
		Steps: m.steps, Waiting: m.waiting, Stop: true, Kept: true, Notes: m.notes, Elapsed: spent})
}

// roundEnded shows a round that ended (done, not done, needs owner) on its
// task card, with the copy's changes; for a plain task that also sets the
// put-back offer. A round that ran over a minute gets a reminder, unless
// the owner stopped it.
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
	files, git, putBack := s.changes(ctx, t)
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
	if git != nil && s.pushedBehind(ctx, t, r.Proxies) {
		m.notes = addNote(m.notes, NotePushBehind)
	}
	spent := elapsed(r, s.now())
	reply := e.reply
	var notSent []attachments.Refusal
	if state == CardDone && reply != "" && s.cfg.Attachments != nil {
		reply, notSent = s.sendFiles(ctx, t, chat, roundID, card, reply)
	}
	s.notify(ctx, TaskCard{Chat: chat, CardID: card, TaskID: t.ID, Number: t.Number, RoundID: roundID, Executor: t.Executor,
		Kind: t.Kind, State: state, FollowUp: r.Kind == "follow_up", Reply: reply, Files: files, Git: git, Test: e.test,
		Proxies: r.Proxies, Skipped: r.Declined, PutBack: putBack, NotSent: notSent, Reason: reason, ErrorCode: e.errorCode,
		Kept: true, Notes: m.notes, Elapsed: spent, Credits: r.Credits})
	if spent <= reminderAfter || r.Reason == task.ReasonCancelled {
		return
	}
	rem, err := s.store.RegisterCard(ctx, task.CardInput{Kind: task.CardReminder, TaskID: t.ID, Channel: string(chat.Channel), ChatID: chat.ChatID})
	if err != nil {
		s.logf("scheduler: reminder card of #%d: %v", t.Number, err)
	}
	s.notify(ctx, Reminder{Chat: chat, CardID: rem, TaskID: t.ID, Number: t.Number, RoundID: roundID, Done: state == CardDone,
		Conclusion: firstLine(reply), Reason: reason, ErrorCode: e.errorCode})
}

// sendFiles sends the files a done round's reply names (design「附件」) as
// replies under its task card, from the task's copy or inbox only, and
// returns the reply without those lines and the files not sent. It runs
// before the task's next round starts, so no executor process changes the
// copy meanwhile.
func (s *Scheduler) sendFiles(ctx context.Context, t task.TaskInfo, chat Chat, roundID, card int64, reply string) (string, []attachments.Refusal) {
	replyTo := ""
	if card != 0 {
		replyTo, _ = s.store.CardPlatformID(ctx, card) // "" until delivered: the files go as new messages
	}
	res, err := s.cfg.Attachments.Send(ctx, attachments.SendJob{Channel: chat.Channel, ChatID: chat.ChatID, TaskID: t.ID,
		Number: t.Number, RoundID: roundID, Copy: t.CopyPath, Inbox: s.dataPath("inbox", strconv.FormatInt(t.Number, 10)),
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

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// pushedBehind reports whether the task branch has commits that a push
// AgentRelay made in the round did not carry: the AI committed after the
// push, or the command that committed was the one held for the push (the
// walkthrough's card said 已代为推送 while the remote branch had none of
// the round's commits).
func (s *Scheduler) pushedBehind(ctx context.Context, t task.TaskInfo, proxies []task.ProxyRecord) bool {
	var pushed []task.ProxyRecord
	for _, p := range proxies {
		if p.State == task.ProxySucceeded && p.Branch == t.Branch {
			pushed = append(pushed, p)
		}
	}
	if len(pushed) == 0 {
		return false
	}
	w, err := s.store.Workspace(ctx, t.WorkspaceID)
	if err != nil || w.Kind != task.KindGit {
		return false
	}
	for _, p := range pushed {
		n, err := s.gitCopy(t, w).Unpushed(ctx, p.Remote)
		if err != nil {
			s.logf("scheduler: unpushed commits of #%d: %v", t.Number, err)
			continue
		}
		if n > 0 {
			return true
		}
	}
	return false
}
