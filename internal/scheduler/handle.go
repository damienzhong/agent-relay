package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"agentrelay/internal/attachments"
	"agentrelay/internal/im"
	"agentrelay/internal/router"
	"agentrelay/internal/task"
)

// attachmentOnlyPrompt is the prompt of a message that has only files
// (design「附件」, as the old bridge).
const attachmentOnlyPrompt = "用户发来了附件，请查看并说明内容"

// Handle carries out one event the adapter admitted (im.Gate: the bound
// owner's private chat, BindingID set). The error reports a failure of
// AgentRelay itself; whatever the owner should hear is sent through the
// Notifier. A redelivered event changes nothing and gets no second reply.
func (s *Scheduler) Handle(ctx context.Context, ev im.Event) error {
	if ev.BindingID == 0 {
		return errors.New("scheduler: event without a binding")
	}
	chat, err := s.chat(ctx, ev.BindingID)
	if err != nil {
		return err
	}
	q := s.quote(ctx, chat, ev)
	a := router.Parse(ev, q)
	if a.Kind == router.Unknown && s.cfg.Skill != nil && s.cfg.Skill(ctx, a.Word) {
		a = router.AsMessage(strings.TrimSpace(ev.Text), q)
	}
	h := handler{s: s, chat: chat, ev: ev}
	switch a.Kind {
	case router.Message:
		if f := h.s.cfg.WorkSiteCodeWanted; f != nil && len(h.ev.Attachments) == 0 && a.Number == 0 && f(a.Text) && h.s.cfg.WorkSiteCode != nil {
			if ok, err := h.once(ctx); !ok {
				return err
			}
			return h.reply(ctx, Reply{Kind: ReplyWorkSiteCode, Text: h.s.cfg.WorkSiteCode(ctx, a.Text)})
		}
		if done, err := h.looseDecide(ctx, a); done || err != nil {
			return err
		}
		// 跟管家说一句 (v26 16a-phone): 「团队名：…」 goes to its butler.
		if f := h.s.cfg.Butler; f != nil && q == nil && a.TaskID == 0 && a.Number == 0 && len(h.ev.Attachments) == 0 {
			if title, text, ok := f(ctx, a.Text, h.ev.DedupKey); ok {
				if ok, err := h.once(ctx); !ok {
					return err
				}
				return h.reply(ctx, Reply{Kind: ReplyNotice, Word: NoticeTeamButler, Reason: title, Text: text, Count: ButlerSaid})
			}
		}
		return h.message(ctx, a, false)
	case router.NewTask:
		return h.message(ctx, a, true)
	case router.NewNext:
		return h.newNext(ctx)
	case router.Workspaces:
		return h.workspaces(ctx)
	case router.SwitchWorkspace:
		return h.switchWorkspace(ctx, a)
	case router.Status:
		return h.status(ctx)
	case router.Pause, router.Resume:
		return h.intake(ctx, a.Kind == router.Pause)
	case router.Help:
		return h.help(ctx)
	case router.Usage:
		if a.Word == "同意" || a.Word == "不同意" { // alone: the current task's confirmation, when it waits for one
			if done, err := h.looseDecide(ctx, router.Action{Kind: router.Message, Text: a.Word}); done || err != nil {
				return err
			}
			// It waits for none: the word goes to the current task as a message.
			if c, err := h.s.store.Chat(ctx, h.chat.BindingID); err == nil && c.CurrentTaskID != 0 {
				return h.message(ctx, router.Action{Kind: router.Message, TaskID: c.CurrentTaskID, Text: a.Word}, false)
			}
		}
		return h.replyOnce(ctx, Reply{Kind: ReplyUsage, Word: a.Word})
	case router.Decide:
		return h.decide(ctx, a)
	case router.Stop:
		return h.stop(ctx, a)
	case router.StopAll:
		return h.stopAll(ctx)
	case router.Unknown:
		return h.reply(ctx, Reply{Kind: ReplyUnknown, Word: a.Word})
	case router.ListSessions, router.UseSession, router.IDEReply, router.UseNotice:
		return h.sessions(ctx, a)
	case router.Continue:
		return h.continueTask(ctx, a.TaskID)
	case router.ProxyModel:
		return h.setFallback(ctx, a.Text)
	case router.TeamTask, router.TeamLook:
		if ok, err := h.once(ctx); !ok {
			return err
		}
		if a.Kind == router.TeamLook || a.Word == "w-watch" || strings.HasPrefix(a.Word, "m-") {
			option, id := a.Word, a.Number
			if a.Kind == router.TeamLook {
				option, id = "look", 0
			}
			r := Reply{Kind: ReplyNotice, Word: NoticeTeamReply, Reason: "AI 团队", Text: "现在看不了，请回到电脑在团队的「成员」里看。"}
			if f := h.s.cfg.TeamMember; f != nil {
				title, text, member, choices := f(ctx, id, option, h.ev.DedupKey, a.Text)
				if title != "" {
					r.Reason = title
				}
				if text != "" {
					r.Text = text
				}
				switch {
				case member != 0:
					r.Word, r.Number = NoticeTeamMember, member
				case len(choices) > 0:
					r.Word, r.Choices = NoticeTeamMembers, choices
				}
			}
			return h.reply(ctx, r)
		}
		r := Reply{Kind: ReplyNotice, Word: NoticeTeamReply, Reason: "AI 团队", Text: "这个按钮现在用不了，请回到电脑在「AI 团队 → 协作任务」里处理。", Number: a.Number}
		if f := h.s.cfg.TeamTask; f != nil {
			title, text, more := f(ctx, a.Number, a.Word, h.ev.DedupKey, h.chat.BindingID)
			if title != "" {
				r.Reason = title
			}
			r.Text = text
			if more {
				r.Word = NoticeTeamSupplement
			}
		}
		return h.reply(ctx, r)
	case router.PlanChoice:
		return h.choosePlan(ctx, a)
	case router.Remember:
		if ok, err := h.once(ctx); !ok {
			return err
		}
		r := Reply{Kind: ReplyNotice, Word: NoticeTeamReply, Reason: "技能与记忆", Text: "现在记不了，请回电脑「技能与记忆」里加。"}
		if f := h.s.cfg.Remember; f != nil {
			if text := f(ctx, a.Text, strings.TrimSpace(h.ev.Text)); text != "" {
				r.Text = text
			}
		}
		return h.reply(ctx, r)
	case router.Menu:
		if ok, err := h.once(ctx); !ok {
			return err
		}
		title := map[string]string{"overview": "总览", "pending": "等你拍板", "quota": "额度"}[a.Word]
		r := Reply{Kind: ReplyNotice, Word: NoticeTeamReply, Reason: title, Text: "现在查不到，请稍后再点。"}
		if f := h.s.cfg.Menu; f != nil {
			if text := f(ctx, a.Word); text != "" {
				r.Text = text
			}
		}
		return h.reply(ctx, r)
	case router.TeamWord:
		if ok, err := h.once(ctx); !ok {
			return err
		}
		r := Reply{Kind: ReplyNotice, Word: NoticeTeamReply, Reason: "AI 团队", Text: "这句现在办不了，请回到电脑在「AI 团队 → 协作任务」里处理。", Number: a.Number}
		if f := h.s.cfg.TeamWord; f != nil {
			title, text, change := f(ctx, a.Number, a.Word, h.ev.DedupKey, a.Text)
			if title != "" {
				r.Reason = title
			}
			if text != "" {
				r.Text = text
			}
			if change && a.Number > 0 {
				// 中途改需求: the card with 按新计划做 · 先不加 · 做完这个再加.
				r.Word = NoticeTeamChange
			}
		}
		return h.reply(ctx, r)
	case router.WorkSiteWrite:
		if ok, err := h.once(ctx); !ok {
			return err
		}
		text := "这个确认已经处理过了。"
		if f := h.s.cfg.WorkSiteWrite; f != nil {
			text = f(ctx, a.Number, a.Approve)
		}
		return h.reply(ctx, Reply{Kind: ReplyWorkSiteWrite, Text: text})
	}
	return nil // Ignore, Verify (the verification flow of tasks 16, 17)
}

// quote resolves the card a reply quotes; a card of another chat or an
// unknown message quotes nothing.
func (s *Scheduler) quote(ctx context.Context, chat Chat, ev im.Event) *router.Quote {
	if ev.QuotedID == "" {
		return nil
	}
	c, err := s.store.CardByPlatformID(ctx, ev.QuotedID)
	if errors.Is(err, task.ErrNotFound) && s.cfg.TeamCard != nil {
		if id := s.cfg.TeamCard(ctx, ev.QuotedID); id != 0 { // negative: a long-term team's report
			return &router.Quote{Kind: router.QuoteTeam, TeamTask: id}
		}
	}
	if err != nil {
		if !errors.Is(err, task.ErrNotFound) {
			s.logf("scheduler: quoted card: %v", err)
		}
		return nil
	}
	if c.TaskID != 0 && c.BindingID != chat.BindingID || c.Channel != string(chat.Channel) || c.ChatID != chat.ChatID {
		return nil
	}
	return &router.Quote{Kind: c.Kind, TaskID: c.TaskID, RoundID: c.RoundID, ApprovalID: c.ApprovalID,
		IDESession: c.IDESession}
}

// handler is one event being handled.
type handler struct {
	s    *Scheduler
	chat Chat
	ev   im.Event
}

// reply sends r in the chat, under the owner's message.
func (h handler) reply(ctx context.Context, r Reply) error {
	r.Chat, r.ReplyTo = h.chat, h.ev.MessageID
	h.s.notify(ctx, r)
	return nil
}

// once claims the event's dedup key for a reply that changes no state;
// false means it was handled before.
func (h handler) once(ctx context.Context) (bool, error) {
	dup, err := h.s.store.ClaimEvent(ctx, h.ev.DedupKey, "command", task.ResultApplied)
	return !dup && err == nil, err
}

// replyOnce sends r unless the event was handled before.
func (h handler) replyOnce(ctx context.Context, r Reply) error {
	if ok, err := h.once(ctx); !ok {
		return err
	}
	return h.reply(ctx, r)
}

// target resolves "#n" to a task of this chat; ok is false (and the
// owner told) when there is none.
func (h handler) target(ctx context.Context, number int64) (task.TaskInfo, bool, error) {
	t, err := h.s.store.TaskByNumber(ctx, h.chat.BindingID, number)
	if errors.Is(err, task.ErrNotFound) {
		return t, false, h.replyOnce(ctx, Reply{Kind: ReplyNotFound, Number: number})
	}
	return t, err == nil, err
}

// message is a new task or a follow-up (design「入站路由」, last rows, and
// /new 内容): the intake switch and the line are checked by Submit.
func (h handler) message(ctx context.Context, a router.Action, forceNew bool) error {
	in := task.MessageInput{DedupKey: h.ev.DedupKey, BindingID: h.chat.BindingID, Prompt: a.Text, TaskID: a.TaskID, ForceNew: forceNew,
		Executor: task.Executor(a.Executor)}
	if a.Number != 0 {
		t, ok, err := h.target(ctx, a.Number)
		if !ok {
			return err
		}
		in.TaskID = t.ID
	}
	if in.Prompt == "" && len(h.ev.Attachments) > 0 {
		in.Prompt = attachmentOnlyPrompt
	}
	// The files are fetched before the message is routed: it may open a
	// new task, which has no number (and no inbox) yet.
	var staged attachments.Staged
	if len(h.ev.Attachments) > 0 && h.s.cfg.Attachments != nil {
		staged = h.s.cfg.Attachments.Stage(ctx, attachments.StageJob{Channel: h.chat.Channel, ChatID: h.chat.ChatID,
			MessageID: h.ev.MessageID, Refs: h.ev.Attachments})
		in.Attachments = staged.Manifest
	}
	out, err := h.s.store.Submit(ctx, in)
	if out.Duplicate || out.RoundID == 0 {
		if staged.Manifest != "" {
			h.s.cfg.Attachments.Discard(staged.Manifest)
		}
	}
	if out.Duplicate {
		return nil
	}
	if out.WorkspaceMoved {
		h.workspaceMoved(ctx)
	}
	switch {
	case errors.Is(err, task.ErrIntakePaused):
		return h.reply(ctx, Reply{Kind: ReplyIntakePaused})
	case errors.Is(err, task.ErrLinePaused):
		return h.reply(ctx, Reply{Kind: ReplyLinePaused, Reason: out.PauseReason, Executor: h.executor(ctx)})
	case errors.Is(err, task.ErrKindUnverified):
		r := Reply{Kind: ReplyKindUnverified}
		if w, err := h.s.store.Workspace(ctx, out.WorkspaceID); err == nil {
			r.Workspace = &w
		}
		if out.Executor != "" {
			r.Executor = out.Executor
		} else if line, err := h.s.store.Status(ctx, h.chat.BindingID); err == nil {
			for _, l := range line.Lines {
				if l.Channel == string(h.chat.Channel) {
					r.Executor = l.Executor
				}
			}
		}
		return h.reply(ctx, r)
	case errors.Is(err, task.ErrNoWorkspaceFor):
		return h.reply(ctx, Reply{Kind: ReplyNoWorkspaceFor, Executor: out.Executor, Text: out.Folder})
	case errors.Is(err, task.ErrExecutorLogin):
		return h.reply(ctx, Reply{Kind: ReplyExecutorLogin, Executor: out.Executor})
	case errors.Is(err, task.ErrWorkspaceRemoved):
		return h.reply(ctx, Reply{Kind: ReplyWorkspaceRemoved, Number: out.Number})
	case errors.Is(err, task.ErrNoWorkspace):
		return h.reply(ctx, Reply{Kind: ReplyNoWorkspace})
	case errors.Is(err, task.ErrNotFound):
		return h.reply(ctx, Reply{Kind: ReplyNotFound, Number: a.Number})
	case err != nil:
		return err
	}
	var notes []string
	if gap, ok, err := h.s.store.TakeOfflineGap(ctx); err != nil {
		h.s.logf("scheduler: offline gap: %v", err)
	} else if ok {
		notes = append(notes, fmt.Sprintf("%s%d-%d", NoteOfflinePrefix, gap.From.UnixMilli(), gap.To.UnixMilli()))
	}
	h.s.newRound(ctx, h.chat, h.ev.MessageID, task.ConvPhone, in.Prompt, out, notes...)
	if len(staged.Refused) > 0 {
		h.reply(ctx, Reply{Kind: ReplyFilesNotReceived, Number: out.Number, Files: staged.Refused})
	}
	return nil
}

// workspaceMoved tells the owner, once, that the chat's current workspace
// was removed and which one it is now (design「当前任务和当前工作区」).
func (h handler) workspaceMoved(ctx context.Context) {
	r := Reply{Kind: ReplyWorkspaceMoved}
	if c, err := h.s.store.Chat(ctx, h.chat.BindingID); err == nil && c.CurrentWorkspaceID != 0 {
		if w, err := h.s.store.Workspace(ctx, c.CurrentWorkspaceID); err == nil && !w.Removed {
			r.Workspace = &w
		}
	}
	h.reply(ctx, r)
}

// newRound shows a round just accepted (正在做) or queued (排队中), with
// notes for the whole round (NoteOfflinePrefix), and starts it.
func (s *Scheduler) newRound(ctx context.Context, chat Chat, replyTo, source, prompt string, out task.Intake, notes ...string) {
	t, err := s.store.Task(ctx, out.TaskID)
	if err != nil {
		s.logf("scheduler: task %d: %v", out.TaskID, err)
		return
	}
	// 对话: what the owner said, for the console (the prompt itself is
	// cleared when the round ends).
	if err := s.store.AddOwnerMessage(ctx, t.ID, out.RoundID, source, prompt); err != nil {
		s.logf("scheduler: message of #%d: %v", t.Number, err)
	}
	card, err := s.store.RegisterCard(ctx, task.CardInput{Kind: task.CardTask, TaskID: t.ID, RoundID: out.RoundID,
		Channel: string(chat.Channel), ChatID: chat.ChatID})
	if err != nil {
		s.logf("scheduler: task card of #%d: %v", t.Number, err)
	}
	m := s.editRound(out.RoundID, func(m *roundMem) {
		m.cardID, m.replyTo = card, replyTo
		for _, n := range notes {
			m.notes = addNote(m.notes, n)
		}
	})
	state := CardRunning
	if out.RoundState == task.RoundQueued {
		state = CardQueued
	}
	s.notify(ctx, TaskCard{Chat: chat, CardID: card, ReplyTo: replyTo, TaskID: t.ID, Number: t.Number, RoundID: out.RoundID,
		Executor: t.Executor, Kind: t.Kind, State: state, FollowUp: !out.NewTask, Prompt: prompt, Stop: state == CardRunning, Kept: true, Notes: m.notes})
	s.startRun(out.RunID)
}

func (h handler) newNext(ctx context.Context) error {
	res, err := h.s.store.MarkNewTask(ctx, task.CommandInput{DedupKey: h.ev.DedupKey, BindingID: h.chat.BindingID})
	if err != nil || res.Duplicate {
		return err
	}
	return h.reply(ctx, Reply{Kind: ReplyNewNext})
}

// continueTask is 接着这件事: the task becomes the chat's current task.
func (h handler) continueTask(ctx context.Context, taskID int64) error {
	res, err := h.s.store.SetCurrentTask(ctx, task.CommandInput{DedupKey: h.ev.DedupKey, BindingID: h.chat.BindingID}, taskID)
	if res.Duplicate {
		return nil
	}
	if errors.Is(err, task.ErrNotFound) {
		return h.reply(ctx, Reply{Kind: ReplyNotFound})
	}
	if err != nil {
		return err
	}
	t, err := h.s.store.Task(ctx, taskID)
	if err != nil {
		return err
	}
	return h.reply(ctx, Reply{Kind: ReplyContinue, Number: t.Number})
}

func (h handler) workspaces(ctx context.Context) error {
	if ok, err := h.once(ctx); !ok {
		return err
	}
	list, chat, err := h.workspaceList(ctx)
	if err != nil {
		return err
	}
	return h.reply(ctx, Reply{Kind: ReplyWorkspaces, Workspaces: list, Current: chat.CurrentWorkspaceID, Executor: h.executor(ctx)})
}

// executor is the executor of the chat's line, for the replies that name
// it (R5.12); empty when it cannot be read.
func (h handler) executor(ctx context.Context) task.Executor {
	exec, err := h.s.store.LineExecutor(ctx, h.chat.BindingID)
	if err != nil {
		h.s.logf("scheduler: line executor: %v", err)
	}
	return exec
}

// workspaceList is /ws's list: the workspaces of the chat's line's
// executor (R5.11).
func (h handler) workspaceList(ctx context.Context) ([]task.WorkspaceInfo, task.ChatInfo, error) {
	exec, err := h.s.store.LineExecutor(ctx, h.chat.BindingID)
	if err != nil {
		return nil, task.ChatInfo{}, err
	}
	var list []task.WorkspaceInfo
	if exec != "" {
		list, err = h.s.store.Workspaces(ctx, exec)
	}
	if err != nil {
		return nil, task.ChatInfo{}, err
	}
	chat, err := h.s.store.Chat(ctx, h.chat.BindingID)
	return list, chat, err
}

// switchWorkspace is /ws <编号或名字>: the number is the workspace ID the
// list shows; a name must match exactly one live workspace (ignoring
// case). Otherwise the reply lists them and asks for the number. A /ws
// card's 切换 names the workspace by ID only.
func (h handler) switchWorkspace(ctx context.Context, a router.Action) error {
	list, chat, err := h.workspaceList(ctx)
	if err != nil {
		return err
	}
	arg := a.Text
	var match []task.WorkspaceInfo
	for _, w := range list {
		if a.Workspace != 0 {
			if w.ID == a.Workspace {
				match = []task.WorkspaceInfo{w}
			}
			continue
		}
		if fmt.Sprint(w.ID) == arg {
			match = []task.WorkspaceInfo{w}
			break
		}
		if strings.EqualFold(w.Name, arg) {
			match = append(match, w)
		}
	}
	added := false
	if len(match) == 0 && a.Workspace == 0 && arg != "" && h.s.cfg.AddWorkspace != nil {
		// A project not added yet: find it by name or path and add it.
		exec, err := h.s.store.LineExecutor(ctx, h.chat.BindingID)
		if err != nil {
			return err
		}
		id, err := h.s.cfg.AddWorkspace(ctx, exec, arg)
		var why interface{ Owner() string }
		if errors.As(err, &why) {
			return h.replyOnce(ctx, Reply{Kind: ReplyWorkspaceUnknown, Text: arg, Reason: why.Owner(), Workspaces: list, Current: chat.CurrentWorkspaceID})
		}
		if err != nil {
			return err
		}
		w, err := h.s.store.Workspace(ctx, id)
		if err != nil {
			return err
		}
		match, added = []task.WorkspaceInfo{w}, true
	}
	if len(match) != 1 {
		return h.replyOnce(ctx, Reply{Kind: ReplyWorkspaceUnknown, Text: arg, Workspaces: list, Current: chat.CurrentWorkspaceID})
	}
	res, err := h.s.store.SwitchWorkspace(ctx, task.CommandInput{DedupKey: h.ev.DedupKey, BindingID: h.chat.BindingID}, match[0].ID)
	if res.Duplicate {
		return nil
	}
	if errors.Is(err, task.ErrNotFound) || errors.Is(err, task.ErrWorkspaceRemoved) {
		return h.reply(ctx, Reply{Kind: ReplyWorkspaceUnknown, Text: arg, Workspaces: list, Current: chat.CurrentWorkspaceID})
	}
	if err != nil {
		return err
	}
	return h.reply(ctx, Reply{Kind: ReplyWorkspaceSwitched, Workspace: &match[0], Changed: added})
}

func (h handler) status(ctx context.Context) error {
	if ok, err := h.once(ctx); !ok {
		return err
	}
	st, err := h.s.store.Status(ctx, h.chat.BindingID)
	if err != nil {
		return err
	}
	name := func(id string) string {
		if h.s.cfg.ModelName != nil {
			if n := h.s.cfg.ModelName(id); n != "" {
				return n
			}
		}
		return DeletedModel
	}
	for i := range st.Lines {
		if st.Lines[i].Executor == task.Custom {
			st.Lines[i].Name = name(st.Lines[i].ModelRef)
		}
	}
	for i := range st.Tasks {
		if st.Tasks[i].Executor == task.Custom {
			st.Tasks[i].Name = name(st.Tasks[i].ModelRef)
		}
	}
	r := Reply{Kind: ReplyStatus, Status: &st}
	if h.s.cfg.StatusLines != nil {
		r.Text = h.s.cfg.StatusLines(ctx)
	}
	return h.reply(ctx, r)
}

// intake is /pause and /resume (R10.1). The event is claimed first, so a
// redelivered command neither flips the switch back nor answers twice.
func (h handler) intake(ctx context.Context, paused bool) error {
	if ok, err := h.once(ctx); !ok {
		return err
	}
	changed, err := h.s.store.SetIntake(ctx, task.IntakeInput{BindingID: h.chat.BindingID, Paused: paused, Source: task.IntakeFromCommand})
	if err != nil {
		return err
	}
	kind := ReplyResumed
	if paused {
		kind = ReplyPaused
	}
	return h.reply(ctx, Reply{Kind: kind, Changed: changed})
}

func (h handler) help(ctx context.Context) error {
	if ok, err := h.once(ctx); !ok {
		return err
	}
	r := Reply{Kind: ReplyHelp, Executor: h.executor(ctx)}
	if c, err := h.s.store.Chat(ctx, h.chat.BindingID); err == nil && c.CurrentWorkspaceID != 0 {
		if w, err := h.s.store.Workspace(ctx, c.CurrentWorkspaceID); err == nil {
			r.Workspace = &w
		}
	}
	return h.reply(ctx, r)
}

// sessions routes /list, /use and replies to IDE pushes to task 18.
func (h handler) sessions(ctx context.Context, a router.Action) error {
	sess := h.s.cfg.Sessions
	if sess == nil {
		word := map[router.Kind]string{router.ListSessions: "/list", router.UseSession: "/use", router.IDEReply: "ide", router.UseNotice: "ide"}[a.Kind]
		return h.replyOnce(ctx, Reply{Kind: ReplyUnavailable, Word: word})
	}
	var text string
	var err error
	switch a.Kind {
	case router.ListSessions:
		if ok, err := h.once(ctx); !ok {
			return err
		}
		list, err := sess.List(ctx, h.chat)
		if err != nil {
			return err
		}
		return h.reply(ctx, Reply{Kind: ReplySessions, Sessions: &list})
	case router.UseSession:
		text, err = sess.Use(ctx, h.chat, SessionPick{N: a.Arg, ID: a.Session}, h.ev.DedupKey)
	case router.UseNotice:
		c, cerr := h.s.store.CardByID(ctx, a.Card)
		if cerr != nil && !errors.Is(cerr, task.ErrNotFound) {
			return cerr
		}
		if cerr != nil || c.Kind != task.CardIDENotice || c.Channel != string(h.chat.Channel) || c.ChatID != h.chat.ChatID {
			return h.replyOnce(ctx, Reply{Kind: ReplyNotFound})
		}
		text, err = sess.Resume(ctx, h.chat, c.IDESession, h.ev.DedupKey)
	case router.IDEReply:
		var taskID int64
		taskID, text, err = sess.FromNotice(ctx, h.chat, a.Session, h.ev.DedupKey+"#import")
		if err == nil && taskID != 0 {
			// Long-pressing an IDE push goes straight on in its session: one
			// task card, no takeover reply first (kiro-bridge).
			return h.message(ctx, router.Action{Kind: router.Message, TaskID: taskID, Text: a.Text}, false)
		}
	}
	if err != nil || text == "" {
		return err
	}
	return h.reply(ctx, Reply{Kind: ReplySessions, Text: text})
}

// DeletedModel is what a custom model the owner deleted is called.
const DeletedModel = "已删除的 AI 助手"
