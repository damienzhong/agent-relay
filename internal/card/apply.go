package card

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"agentrelay/internal/card/dingtalk"
	"agentrelay/internal/card/lark"
	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

const (
	// larkReserve and dingReserve keep room in a task card for what it may
	// show later (files not sent, notes) beside the reply's
	// first page, which is sized once.
	larkReserve = 4 * 1024
	dingReserve = 300
	// The first page gets at least this much room.
	minFirstBytes = 2 * 1024
	minFirstRunes = 200
)

// apply takes one item in order.
func (n *Notifier) apply(ctx context.Context, it item) {
	if it.fn != nil {
		it.fn(ctx)
		return
	}
	switch in := it.intent.(type) {
	case scheduler.TaskCard:
		n.applyTask(ctx, in)
	case scheduler.ApprovalCard:
		s, err := n.slotFor(ctx, in.CardID, func() (int64, error) {
			return n.store.RegisterCard(ctx, task.CardInput{Kind: task.CardApproval, TaskID: in.TaskID, ApprovalID: in.ApprovalID,
				Channel: string(in.Chat.Channel), ChatID: in.Chat.ChatID})
		})
		if err != nil {
			n.logf("card: approval %d: %v", in.ApprovalID, err)
			return
		}
		if s.env.ReplyTo == "" {
			s.env.ReplyTo = in.ReplyTo
		}
		if s.env.Approval == nil {
			s.env.Approval = &approvalView{}
		}
		s.env.Approval.merge(in, n.screen)
		if ts := n.known(ctx, n.byRound[in.RoundID]); ts != nil && ts.env.Task != nil {
			s.env.Approval.Title, s.env.Approval.convView = ts.env.Task.Title, ts.env.Task.convView
		}
		n.want(ctx, s, false, false)
	case scheduler.Reply:
		n.applyReply(in)
	case scheduler.IDENotice: // from internal/idesessions, which registered the first card
		if _, err := n.applyNotice(ctx, IDENotice{Chat: in.Chat, CardID: in.CardID, Session: in.SessionID, Group: in.Group, Workspace: in.Workspace, Model: in.Model,
			Title: in.Title, Conclusion: in.Conclusion, Host: in.Host, ContextPct: in.ContextPct, ContextKnown: in.ContextKnown,
			Quota: in.Quota, At: in.At}); err != nil {
			n.logf("card: IDE push of %s: %v", in.SessionID, err)
		}
	}
}

// known is a card the scheduler names, if there is one.
func (n *Notifier) known(ctx context.Context, id int64) *slot {
	if id == 0 {
		return nil
	}
	s, err := n.slotFor(ctx, id, nil)
	if err != nil {
		n.logf("card %d: %v", id, err)
		return nil
	}
	return s
}

func (n *Notifier) applyTask(ctx context.Context, in scheduler.TaskCard) {
	s, err := n.slotFor(ctx, in.CardID, func() (int64, error) {
		return n.store.RegisterCard(ctx, task.CardInput{Kind: task.CardTask, TaskID: in.TaskID, RoundID: in.RoundID,
			Channel: string(in.Chat.Channel), ChatID: in.Chat.ChatID})
	})
	if err != nil {
		n.logf("card: task card of round %d: %v", in.RoundID, err)
		return
	}
	if s.env.Task != nil && s.env.Task.Moved {
		return // the round went on in a new card (R1.4); this one stays collapsed
	}
	if !in.Moved {
		n.byRound[in.RoundID] = s.id
	}
	if s.env.ReplyTo == "" {
		s.env.ReplyTo = in.ReplyTo
	}
	if s.env.ReplyCard == 0 && in.Under != 0 {
		s.env.ReplyCard = in.Under // answers the approval card once it is delivered
	}
	if s.env.Task == nil {
		s.env.Task = &taskView{}
	}
	v := s.env.Task
	fresh := v.TaskID == 0             // the card's first update
	if v.Title == "" && in.From != 0 { // a moved round's new card: the old card's title, quote and conversation
		if from := n.known(ctx, in.From); from != nil && from.env.Task != nil {
			v.Title, v.Quote, v.convView = from.env.Task.Title, from.env.Task.Quote, from.env.Task.convView
			if v.Workspace == "" {
				v.Workspace = from.env.Task.Workspace
			}
			fresh = false
		}
	}
	if fresh {
		v.convView = n.conversation(ctx, in.TaskID, in.RoundID)
	}
	if v.Workspace == "" {
		v.Workspace = n.workspaceName(ctx, in.TaskID)
	}
	v.mergeTask(in, n.screen)
	if in.Moved {
		v.Moved, v.Stop, v.Waiting = true, false, ""
		n.want(ctx, s, false, false)
		return
	}
	if v.ended() && v.ResultCard == 0 && !v.ResultLost {
		v.ResultCard = in.Result
	}
	paged := in.State == scheduler.CardDone || in.State == scheduler.CardNotDone
	if v.ended() && v.ResultCard != 0 {
		n.applyResult(ctx, s, v, in, paged)
	} else if paged && !v.Paged {
		n.pageReply(ctx, s, v, in)
	}
	if len(in.NotSent) > 0 && !v.Refused {
		v.Refused = true
		n.refusedCard(in, n.known(ctx, v.ResultCard))
	}
	n.want(ctx, s, in.State == scheduler.CardQueued || in.State == scheduler.CardRunning, false)
}

// refusedCard queues the 附件没发出去 card (R4.6) once the result message
// is delivered, so it follows the result. Without a result message, or when
// the result is given up, it replies under the owner's message.
func (n *Notifier) refusedCard(in scheduler.TaskCard, rs *slot) {
	r := scheduler.Reply{Chat: in.Chat, Kind: scheduler.ReplyFilesNotSent, Files: in.NotSent, ReplyTo: in.ReplyTo}
	if rs == nil {
		n.applyReply(r)
		return
	}
	n.onResult(rs, func(ok bool, platform string) {
		if ok {
			r.ReplyTo = platform
		}
		n.push(item{fn: func(context.Context) { n.applyReply(r) }})
	})
}

// applyResult shows the end of a round in its result message (design
// 「卡片」结果消息): a new card under the owner's message with what the
// task card would show, the reply's pages and files after it; the task
// card then only points to it.
func (n *Notifier) applyResult(ctx context.Context, s *slot, v *taskView, in scheduler.TaskCard, paged bool) {
	rs, err := n.slotFor(ctx, v.ResultCard, nil)
	if err != nil {
		n.logf("card: result of round %d: %v", in.RoundID, err)
		v.ResultCard = 0
		if paged && !v.Paged {
			n.pageReply(ctx, s, v, in)
		}
		return
	}
	if rs.env.ReplyTo == "" {
		rs.env.ReplyTo = s.env.ReplyTo
	}
	cp := *v
	cp.ResultCard = 0
	if old := rs.env.Task; old != nil { // what the result card did with the reply stays
		cp.First, cp.Paged, cp.Pages, cp.PageCards, cp.Cut, cp.Unsent, cp.FullText = old.First, old.Paged, old.Pages, old.PageCards, old.Cut, old.Unsent, old.FullText
	} else {
		cp.First, cp.Paged, cp.Pages, cp.PageCards, cp.Cut, cp.Unsent, cp.FullText = "", false, 0, nil, 0, nil, ""
	}
	rs.env.Task = &cp
	if paged && !cp.Paged {
		n.pageReply(ctx, rs, &cp, in)
	}
	n.want(ctx, rs, false, false)
	taskSlot := s.id
	n.onResult(rs, func(ok bool, _ string) {
		if !ok {
			n.push(item{fn: func(ctx context.Context) { n.resultLost(ctx, taskSlot, in) }})
		}
	})
}

// onResult calls fn once the card s is delivered (ok) or given up (not ok).
// A card that is settled already calls fn at once.
func (n *Notifier) onResult(s *slot, fn func(ok bool, platform string)) {
	switch {
	case s.state == StateFailed:
		go fn(false, "")
	case s.sent > 0 && s.sent >= s.desired:
		go fn(true, s.platform)
	default:
		s.hooks = append(s.hooks, hook{rev: s.desired, fn: fn})
	}
}

// resultLost writes the reply of a result message that was given up into
// its task card, paged as before a result message existed (kiro-bridge).
func (n *Notifier) resultLost(ctx context.Context, taskSlot int64, in scheduler.TaskCard) {
	s := n.known(ctx, taskSlot)
	if s == nil || s.env.Task == nil {
		return
	}
	v := s.env.Task
	v.ResultCard, v.ResultLost = 0, true
	v.First, v.Paged, v.Pages, v.PageCards, v.Cut, v.FullText = "", false, 0, nil, 0, ""
	if in.State == scheduler.CardDone || in.State == scheduler.CardNotDone {
		n.pageReply(ctx, s, v, in)
	}
	n.want(ctx, s, false, false)
}

// conversation is the conversation of task taskID as round roundID's card
// shows it: the title of the task's session as Kiro IDE lists it (an
// imported session's, or the one Kiro gave the session a message began);
// before there is one, the title of the task's first round's card, or
// Fresh on that first round.
func (n *Notifier) conversation(ctx context.Context, taskID, roundID int64) convView {
	t, err := n.store.Task(ctx, taskID)
	if err != nil {
		return convView{}
	}
	if t.SessionID != "" && n.cfg.SessionTitle != nil {
		if title := titleOf(strings.TrimSpace(n.screen(oneLine(n.cfg.SessionTitle(ctx, t.Executor, t.SessionID), 200)))); title != "" {
			return convView{Conv: title}
		}
	}
	var first, card int64
	if err := n.db.QueryRowContext(ctx, `SELECT id, COALESCE(card_id, 0) FROM round WHERE task_id=? ORDER BY id LIMIT 1`, taskID).Scan(&first, &card); err != nil {
		return convView{}
	}
	if first == roundID {
		return convView{Fresh: t.Source != "session_import"}
	}
	if fs := n.known(ctx, card); fs != nil && fs.env.Task != nil {
		return convView{Conv: fs.env.Task.Title}
	}
	return convView{}
}

func (n *Notifier) workspaceName(ctx context.Context, taskID int64) string {
	t, err := n.store.Task(ctx, taskID)
	if err != nil {
		return ""
	}
	w, err := n.store.Workspace(ctx, t.WorkspaceID)
	if err != nil {
		return ""
	}
	return oneLine(n.screen(w.Name), 40)
}

// pageReply takes the final reply apart once: the files to send back, the
// first page for the task card and continuation page cards for the rest
// (registered now, sent after the task card's next revision, each after
// the one before).
func (n *Notifier) pageReply(ctx context.Context, s *slot, v *taskView, in scheduler.TaskCard) {
	v.Paged = true
	body, files := extractFiles(in.Reply)
	v.Out = files
	if len(files) > 0 {
		n.sendFiles(s, v, in)
	}
	body = strings.TrimSpace(n.screen(phoneOptions(body)))
	if body == "" {
		return
	}
	d := dialectOf(s.channel)
	md := d.reply(body)
	first, rest := n.taskLimits(s, v)
	pages, cut := paginate(md, first, rest)
	if len(pages) == 0 {
		return
	}
	var full im.Files
	if len(pages)+cut > fullTextPages {
		if f, ok := n.cfg.Outbound(s.channel).(im.Files); ok {
			full = f
			cut += len(pages) - fullTextPages
			pages = pages[:fullTextPages]
			v.FullText = fullTextName(in.Number)
		}
	}
	for i := range pages {
		pages[i] = n.screen(pages[i])
	}
	v.First, v.Pages, v.Cut = pages[0], len(pages), cut
	state, status := stateOf(in)
	after, afterRev := s.id, s.desired+1
	for k := 1; k < len(pages); k++ {
		id, err := n.store.RegisterCard(ctx, task.CardInput{Kind: task.CardPage, TaskID: in.TaskID, Channel: string(s.channel), ChatID: s.chatID})
		if err != nil {
			n.logf("card: page %d of round %d: %v", k+1, in.RoundID, err)
			return
		}
		ps, err := n.slotFor(ctx, id, nil)
		if err != nil {
			n.logf("card %d: %v", id, err)
			return
		}
		ps.env.ReplyCard, ps.env.After, ps.env.AfterRev = s.id, after, afterRev
		ps.env.Page = &pageView{convView: v.convView, TaskID: in.TaskID, Number: in.Number, Text: pages[k], Page: k + 1, Pages: len(pages),
			Title: state, Status: status}
		n.want(ctx, ps, false, false)
		v.PageCards = append(v.PageCards, id)
		after, afterRev = id, 1
		if full != nil && k == len(pages)-1 {
			n.sendFullText(ps, s.id, full, in.Chat.ChatID, v.FullText, body)
		}
	}
}

// fullTextPages is how many pages of a long reply are sent as cards when
// the whole reply can go out as a file (kiro-bridge: 超过 3 张时，前 3 张
// 照发，再附完整 .md); without files up to maxPages are.
const fullTextPages = 3

func fullTextName(number int64) string { return fmt.Sprintf("任务%d-完整回复.md", number) }

// sendFullText sends the whole reply (screened) as a Markdown file once
// the last page card after is delivered or given up, so it comes after
// the pages. When it cannot be sent the task card taskSlot says so.
func (n *Notifier) sendFullText(after *slot, taskSlot int64, files im.Files, chatID, name, body string) {
	n.onResult(after, func(bool, string) {
		_, err := files.SendFile(context.Background(), im.FileMessage{ChatID: chatID, Kind: im.AttachmentFile, Name: name, Data: []byte(body + "\n")})
		if err == nil {
			return
		}
		n.logf("card %d: send the whole reply: %v", taskSlot, err)
		n.push(item{fn: func(ctx context.Context) {
			cs := n.known(ctx, taskSlot)
			if cs == nil || cs.env.Task == nil {
				return
			}
			cs.env.Task.FullText = ""
			cs.env.Task.Unsent = append(cs.env.Task.Unsent, Unsent{Name: name, Reason: "发送失败"})
			n.want(ctx, cs, false, false)
		}})
	})
}

// stateOf is the state word and the color of a round's card, for the
// continuation pages of its reply (R4.3).
func stateOf(in scheduler.TaskCard) (title, status string) {
	switch in.State {
	case scheduler.CardDone:
		return "已完成", "done"
	case scheduler.CardNeedsOwner:
		return "需要你回到电脑前", "needs_owner"
	}
	if in.Reason == task.ReasonCancelled {
		return "已中止", "stopped"
	}
	return "出错了", "error"
}

// taskLimits are the page limits of a task card's reply on its platform:
// the first page shares the card with the rest of the card and room for
// later changes; the others fill a page card.
func (n *Notifier) taskLimits(s *slot, v *taskView) (first, rest limit) {
	p := n.pen(s.channel, s.chatID)
	probe := *v
	probe.First, probe.Pages, probe.Cut = "x", 99, 0
	c := p.task(&probe)
	pc := p.page(&pageView{Number: v.Number, Text: "x", Page: 99, Pages: 99, Title: "已完成", Status: "done"})
	return n.limitsOf(s, c, pc)
}

// limitsOf measures the cards around a page ("x" stands for it).
func (n *Notifier) limitsOf(s *slot, fc, rc im.Card) (first, rest limit) {
	if s.channel == Lark {
		over := func(x im.Card) int {
			size, err := lark.BodySize(s.chatID, s.env.Key, x)
			if err != nil {
				return lark.BodyBudget
			}
			return size - lark.TextCost("x")
		}
		first = limit{runes: lark.MaxPageRunes, bytes: max(lark.BodyBudget-over(fc)-larkReserve, minFirstBytes), tables: lark.MaxTables}
		rest = limit{runes: lark.MaxPageRunes, bytes: lark.BodyBudget - over(rc), tables: lark.MaxTables}
		return first, rest
	}
	first = limit{runes: max(dingtalk.MaxCardRunes-(dingtalk.Runes(fc)-1)-dingReserve, minFirstRunes)}
	rest = limit{runes: dingtalk.MaxCardRunes - (dingtalk.Runes(rc) - 1)}
	return first, rest
}

// sendFiles hands the reply's files to task 13 once the task card's next
// revision is on the platform, then lists the refused ones on the card.
// Without Files every file is listed as not sent.
func (n *Notifier) sendFiles(s *slot, v *taskView, in scheduler.TaskCard) {
	if n.cfg.Files == nil {
		for _, f := range v.Out {
			v.Unsent = append(v.Unsent, Unsent{Name: path.Base(n.screen(f.Path)), Reason: "这个版本还不能发回文件"})
		}
		return
	}
	job := FileJob{Chat: in.Chat, TaskID: in.TaskID, Number: in.Number, RoundID: in.RoundID, Files: append([]OutFile(nil), v.Out...)}
	id := s.id
	s.hooks = append(s.hooks, hook{rev: s.desired + 1, fn: func(ok bool, platform string) {
		if ok {
			job.ReplyTo = platform
		}
		unsent, err := n.cfg.Files.Send(context.Background(), job)
		if err != nil {
			n.logf("card %d: send files: %v", id, err)
		}
		if len(unsent) == 0 {
			return
		}
		n.push(item{fn: func(ctx context.Context) {
			cs := n.known(ctx, id)
			if cs == nil || cs.env.Task == nil {
				return
			}
			for _, u := range unsent {
				cs.env.Task.Unsent = append(cs.env.Task.Unsent, Unsent{Name: oneLine(n.screen(u.Name), 80), Reason: oneLine(n.screen(u.Reason), 80)})
			}
			n.want(ctx, cs, false, false)
		}})
	}})
}

// applyReply queues a reply: a card on Lark (design「卡片」指令回复),
// text otherwise and when the card would not fit one message.
func (n *Notifier) applyReply(r scheduler.Reply) {
	before := len(n.texts)
	if r.Chat.Channel != Lark || !n.queueCard(r) {
		n.queueText(r.Chat, r.ReplyTo, replyText(r))
	}
	if t := teamOf(r); t != 0 && len(n.texts) > before {
		n.texts[len(n.texts)-1].team = t
	}
}

// memberCardBase starts the ids of members' session cards (team.MemberCardBase).
const memberCardBase = 1 << 40

// butlerCardBase starts the ids of the butler's recommendation cards
// (team.ButlerCardBase).
const butlerCardBase = 1 << 41

// teamTaskRE is the collaboration task a plain team notice is about (its
// first line names it: AI 团队 · T-12 开始了).
var teamTaskRE = regexp.MustCompile(`^AI 团队 · T-(\d+)\b`)

// teamOf is the collaboration task of a team notice (0: none), so that a
// reply quoting it can name the task (固定词).
func teamOf(r scheduler.Reply) int64 {
	if r.Kind != scheduler.ReplyNotice || !strings.HasPrefix(r.Word, "team") || r.Word == scheduler.NoticeTeamRelease || r.Word == scheduler.NoticeTeamRetro {
		return 0
	}
	if r.Word == scheduler.NoticeTeamCheck {
		return -r.Number // a long-term team's report: the check, negative
	}
	if r.Word == scheduler.NoticeTeamMember {
		return -(memberCardBase + r.Number) // a member's session card (team.MemberCardID)
	}
	if r.Word == scheduler.NoticeTeamButler {
		if r.Count == scheduler.ButlerRec && r.Number > 0 {
			return -(butlerCardBase + r.Number) // a recommendation (team.RecCardID)
		}
		return 0
	}
	if r.Number > 0 {
		return r.Number
	}
	if m := teamTaskRE.FindStringSubmatch(r.Text); m != nil {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		return id
	}
	return 0
}

// queueCard queues the Lark card of a command reply; false when r has
// none or it is over one page or the request body budget. The card is not
// registered: it is never updated, and its buttons name what they act on.
func (n *Notifier) queueCard(r scheduler.Reply) bool {
	c, ok := replyCard(r, n.screen)
	if !ok {
		return false
	}
	runes := lark.Runes(c.Body)
	for _, row := range c.Rows {
		runes += lark.Runes(row.Text) + lark.Runes(row.Note)
	}
	key := newKey()
	if size, err := lark.BodySize(r.Chat.ChatID, key, c); err != nil || size > lark.BodyBudget || runes > lark.MaxPageRunes {
		return false
	}
	n.texts = append(n.texts, &textJob{channel: r.Chat.Channel, chatID: r.Chat.ChatID, replyTo: r.ReplyTo, card: &c,
		pages: []string{""}, keys: []string{key}, first: n.clock.Now()})
	return true
}

// queueText screens a text and queues it, paged to the platform's length.
func (n *Notifier) queueText(chat scheduler.Chat, replyTo, text string) {
	text = strings.TrimSpace(n.screen(text))
	if text == "" {
		return
	}
	lim := limit{runes: lark.MaxPageRunes}
	if chat.Channel == DingTalk {
		lim = limit{runes: dingtalk.MaxCardRunes}
	}
	pages, _ := paginate(text, lim, lim)
	keys := make([]string, len(pages))
	for i := range pages {
		pages[i] = n.screen(pages[i])
		keys[i] = newKey()
	}
	n.texts = append(n.texts, &textJob{channel: chat.Channel, chatID: chat.ChatID, replyTo: replyTo, pages: pages, keys: keys,
		first: n.clock.Now()})
}

// applyNotice registers and sends an IDE completion push.
func (n *Notifier) applyNotice(ctx context.Context, in IDENotice) (int64, error) {
	title := oneLine(n.screen(in.Title), titleRunes)
	if title == "" {
		title = "会话"
	}
	d := dialectOf(in.Chat.Channel)
	body := strings.TrimSpace(n.screen(in.Conclusion))
	if body == "" {
		body = "（没有回复内容）"
	}
	p := n.pen(in.Chat.Channel, in.Chat.ChatID)
	register := func() (int64, error) {
		return n.store.RegisterCard(ctx, task.CardInput{Kind: task.CardIDENotice, IDESession: in.Session,
			Channel: string(in.Chat.Channel), ChatID: in.Chat.ChatID})
	}
	firstID := in.CardID
	if firstID == 0 {
		id, err := register()
		if err != nil {
			return 0, err
		}
		firstID = id
	}
	s, err := n.slotFor(ctx, firstID, nil)
	if err != nil {
		return 0, err
	}
	ask := asksBack(in.Conclusion)
	first, rest := n.limitsOf(s, p.notice(&noticeView{Title: title, Text: "x", Page: 1, Pages: 99, Ask: ask}),
		p.notice(&noticeView{Title: title, Text: "x", Page: 99, Pages: 99, Ask: ask}))
	pages, _ := paginate(d.reply(body), first, rest)
	if len(pages) == 0 {
		pages = []string{""}
	}
	prev := int64(0)
	for k, text := range pages {
		ps := s
		if k > 0 {
			id, err := register()
			if err != nil {
				return firstID, err
			}
			if ps, err = n.slotFor(ctx, id, nil); err != nil {
				return firstID, err
			}
			ps.env.After, ps.env.AfterRev = prev, 1
		}
		ps.env.Notice = &noticeView{Session: in.Session, Group: in.Group, Workspace: oneLine(n.screen(in.Workspace), 40), CardID: firstID, Title: title, Model: oneLine(n.screen(in.Model), 60),
			Text: n.screen(text), Page: k + 1, Pages: len(pages),
			Host: oneLine(n.screen(in.Host), 40), Quota: oneLine(n.screen(in.Quota), 40), AtMs: ms(in.At)}
		if in.ContextKnown {
			pct := in.ContextPct
			ps.env.Notice.CtxPct = &pct
		}
		n.want(ctx, ps, false, false)
		prev = ps.id
	}
	return firstID, nil
}
