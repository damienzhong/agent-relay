package card

import (
	"agentrelay/internal/appmode"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// pen draws views as cards in one dialect, with times in loc.
type pen struct {
	d   dialect
	loc *time.Location
	// name is the name of a custom model by its internal ID (Config.ModelName);
	// nil shows none.
	name func(id string) string
}

// customExecutor is the executor of custom models: their cards show the
// model's name, never 「自定义模型」 or the provider's model ID (第 6 版).
const customExecutor = "custom"

// assistant is the AI assistant a card names: the custom model's name,
// else the CLI's.
func (p pen) assistant(exec, model string) string {
	if exec != customExecutor {
		return execName(exec)
	}
	if p.name != nil {
		if n := p.name(model); n != "" {
			return n
		}
	}
	return "已删除的 AI 助手"
}

// task draws a round's task card in one of the five states (R5.8). The
// title carries the start of the owner's message; an ended round with a
// result message turns grey as 过程 and only points to it (design「卡片」结
// 果消息), and the result message has 接着这件事 on Lark.
func (p pen) task(v *taskView) im.Card {
	if v.Moved {
		return p.moved(v)
	}
	var c im.Card
	switch v.State {
	case "queued":
		c = p.queued(v)
	case "running":
		c = p.running(v)
	case "done":
		c = p.done(v)
	case "needs_owner":
		c = p.needsOwner(v)
	default:
		c = p.notDone(v)
	}
	if v.Title != "" {
		c.Title += "｜" + v.Title
	}
	switch {
	case !v.ended():
	case v.ResultCard != 0:
		// The result is in its own card below; this one turns grey and
		// says only how it went, so a single card reads 已完成.
		c = im.Card{Title: "过程", Status: "decided", Body: pointer(v)}
		if v.Title != "" {
			c.Title += "｜" + v.Title
		}
		c.Subtitle = p.subtitle(v.Number, v.convView)
	case v.PlanRound != 0 && v.State == "done":
		c.Buttons, c.Body = p.planButtons(v), blocks(c.Body, p.planHint(v))
	case p.d.ch == Lark && (v.State == "done" || v.State == "needs_owner"):
		// 在这个会话里继续 is for a round with a session to go on (kiro-bridge);
		// an error or a stop has no button.
		c.Buttons = []im.Button{{Text: "在这个会话里继续", Primary: true,
			Callback: im.Callback{Object: im.CallbackTask, ID: itoa(v.TaskID), Option: im.OptionContinue}}}
	}
	c.Subtitle = p.subtitle(v.Number, v.convView)
	return c
}

// subtitle is the conversation on a Lark card's header, under its title,
// the same on every card of the task like an IDE tab's title: 「#2 · 骑牛记
// 产品多维度分析报告」, 「#3 · 新会话」 on the first round of a task a message
// began, 「#2」 when the title is not known. DingTalk cards have no second
// header line (the running card's 「接着 #2「…」做」 says it).
func (p pen) subtitle(number int64, c convView) string {
	if p.d.ch != Lark || number == 0 {
		return ""
	}
	switch {
	case c.Fresh:
		return fmt.Sprintf("#%d · 新会话", number)
	case c.Conv != "":
		return fmt.Sprintf("#%d · %s", number, c.Conv)
	}
	return fmt.Sprintf("#%d", number)
}

// moved is the collapsed task card of a round that went on in a new task
// card after the owner approved an action (lark-bridge-alignment R1.4).
func (p pen) moved(v *taskView) im.Card {
	title := "等你确认"
	if v.Title != "" {
		title += "｜" + v.Title
	}
	body := "已同意，进度在下面的卡片里 ↓"
	if n := max(v.StepCount, len(v.Steps)); n > 0 {
		body = fmt.Sprintf("已同意，进度在下面的卡片里 ↓（之前 %d 步）", n)
	}
	return im.Card{Title: title, Subtitle: p.subtitle(v.Number, v.convView), Status: "decided", Body: body, Footer: p.footer(v)}
}

// pointer is the body of the collapsed task card of a round whose result
// message is below (kiro-bridge): the step count when there were steps.
func pointer(v *taskView) string {
	if n := max(v.StepCount, len(v.Steps)); n > 0 {
		return fmt.Sprintf("共 %d 步，结果在下面 ↓", n)
	}
	return PointerBody
}

// PointerBody is the collapsed task card's body of a round without steps.
const PointerBody = "结果在下面 ↓"

// quote is the owner's message as a Lark quote under a queued or running
// card's steps (as the old bridge), when the card's title could not hold
// all of it.
func (p pen) quote(v *taskView) string {
	if p.d.ch != Lark || v.Quote == "" || titleOf(v.Quote) == strings.NewReplacer("\r\n", " ", "\n", " ").Replace(v.Quote) {
		return ""
	}
	ls := strings.Split(v.Quote, "\n")
	for i, l := range ls {
		ls[i] = "> " + p.d.esc(l)
	}
	return strings.Join(ls, "\n")
}

// context is the follow-up line of a queued or running card. On Lark the
// header's second line (subtitle) names the conversation instead.
func (p pen) context(v *taskView) string {
	if !v.FollowUp || p.d.ch == Lark {
		return ""
	}
	if v.Conv != "" {
		return p.d.grey(fmt.Sprintf("接着 #%d「%s」做", v.Number, p.d.esc(v.Conv)))
	}
	return p.d.grey(fmt.Sprintf("接着 #%d 做", v.Number))
}

func (p pen) queued(v *taskView) im.Card {
	d := p.d
	lines := []string{p.context(v)}
	// A round the restart (or a graceful stop) requeued was running, so it is
	// first in its task's queue: it waits behind no round.
	if !slices.Contains(v.Notes, scheduler.NoteRequeued) && !slices.Contains(v.Notes, scheduler.NoteWaitingSlot) {
		lines = append(lines, fmt.Sprintf("排在 #%d 正在做的那一轮之后，那一轮做完就开始。", v.Number))
	}
	body := p.d.lines(lines...)
	c := im.Card{Title: "排队中", Status: "queued", Body: blocks(body, p.quote(v), p.notes(v)), Footer: p.footer(v)}
	if d.buttons {
		c.Buttons = []im.Button{stopButton(v.TaskID)}
	}
	return c
}

// stopButton is 中止 on a queued or running card (R2.1): the task's stop.
func stopButton(taskID int64) im.Button {
	return im.Button{Text: "中止", Danger: true, Callback: im.Callback{Object: im.CallbackTask, ID: itoa(taskID), Option: im.OptionStop}}
}

// stepLines is the 「最近步骤」 block of a running card (R3.6, kiro-bridge):
// the count of all steps, then the last ones as plain list items; nothing
// before the first step.
func (p pen) stepLines(v *taskView) string {
	head := p.d.bold("最近步骤") + fmt.Sprintf("（共 %d 步）", max(v.StepCount, len(v.Steps)))
	if len(v.Steps) == 0 {
		return ""
	}
	ls := []string{head}
	for _, s := range v.Steps {
		ls = append(ls, "- "+p.d.esc(s))
	}
	return p.d.lines(ls...)
}

func (p pen) running(v *taskView) im.Card {
	d := p.d
	title, status := "执行中", "running"
	if v.Waiting != "" {
		title, status = "等你确认", "ask"
	}
	// The waiting line is a block of its own: right under the step list,
	// Lark took it for the last item's continuation. The bold ends before
	// the colon (Lark does not close ** right after punctuation followed by
	// a letter).
	waiting := ""
	if v.Waiting != "" {
		waiting = d.color("orange", "●") + " " + d.bold("等你确认") + "：" + d.esc(v.Waiting) + "（确认卡片另发了一条）"
	}
	c := im.Card{Title: title, Status: status, Body: blocks(d.lines(p.context(v), p.stepLines(v)), waiting, p.quote(v), p.notes(v))}
	hint := ""
	switch {
	case d.buttons && v.Stop:
		c.Buttons = []im.Button{stopButton(v.TaskID)}
	case d.buttons:
		hint = "发「停止」可停下"
	default:
		hint = "长按回复「停止」可停下"
	}
	c.Footer = joinDot(p.footer(v), hint)
	return c
}

// footer is the small print under a task card, as kiro-bridge wrote it:
// the AI tool that runs the task; 完全权限 when on; the time; the model with its effort and why it was
// chosen; for Kiro the credits; the context usage. A result card adds the
// account's credits, the workspace and when it ended. The session title is
// not repeated here: the card's title shows it.
func (p pen) footer(v *taskView) string {
	var parts []string
	if name := p.assistant(v.Executor, v.Model); name != "" {
		parts = append(parts, p.d.esc(name))
	}
	if v.Full {
		parts = append(parts, "完全权限")
	}
	end := v.EndedMs != 0
	if end {
		parts = append(parts, "耗时 "+clock(v.ElapsedMs))
	} else {
		parts = append(parts, clock(v.ElapsedMs))
	}
	model := v.Model
	switch {
	case v.Executor == customExecutor:
		// The name above is the model; its ID shows in the console only.
		model = ""
	case model == "" && !v.ended():
		// Not known yet: the automatic choice runs, or kiro-cli's default
		// model is being read. Said once the round shows it.
	case model == "":
		model = "默认模型"
	case model == "auto":
		// Kiro's Auto picks the model on its server for each request and
		// does not say which (session.json: "model selected dynamically").
		model = "模型 Auto（Kiro 每次自动挑，不告诉具体是哪个）"
	}
	if v.Effort != "" {
		if model != "" {
			model += " · "
		}
		model += "强度 " + v.Effort
	}
	if v.Route != "" {
		model += "（" + p.d.esc(v.Route) + "）"
	}
	if model != "" {
		parts = append(parts, model)
	}
	if v.Executor == string(task.Kiro) {
		parts = append(parts, fmt.Sprintf("花费 %.2f credits", v.Credits))
	}
	if v.Executor == customExecutor && (v.TokensIn > 0 || v.TokensOut > 0) {
		parts = append(parts, "输入 "+tokens(v.TokensIn)+" / 输出 "+tokens(v.TokensOut)+" token")
	}
	if v.CtxPct != nil {
		parts = append(parts, contextText(*v.CtxPct))
	}
	if end {
		if v.Quota != "" {
			parts = append(parts, "账号"+p.d.esc(v.Quota))
		}
		if v.Workspace != "" {
			parts = append(parts, "工作区："+p.d.esc(v.Workspace))
		}
		parts = append(parts, time.UnixMilli(v.EndedMs).In(p.loc).Format("01-02 15:04"))
	}
	return joinDot(parts...)
}

// contextText is the session's context usage (the same figure as Kiro
// IDE's Context Usage); from 80% Kiro compacts the history (kiro-bridge).
func contextText(pct float64) string {
	s := fmt.Sprintf("上下文 %d%%", int(math.Round(pct)))
	switch {
	case pct >= 80:
		s += "（快满了，会自动压缩历史）"
	case pct >= 65:
		s += "（偏高）"
	}
	return s
}

// replyBlock is the reply's first page, and where the rest went.
func (p pen) replyBlock(v *taskView) string {
	if !v.Paged {
		return ""
	}
	first := v.First
	if strings.TrimSpace(first) == "" && v.State == "done" && v.Pages <= 1 {
		first = p.d.grey("（没有回复）")
	}
	var more string
	switch {
	case v.Cut > 0 && v.FullText != "":
		more = p.d.lines(more, p.d.grey(fmt.Sprintf("回复太长，这里只发前 %d 页，完整的回复在后面的文件「%s」里。", v.Pages, v.FullText)))
	case v.Cut > 0:
		more = p.d.lines(more, p.d.grey(fmt.Sprintf("回复太长，后面还有 %d 页没有发，回到电脑上看完整的回复。", v.Cut)))
	}
	return blocks(first, more)
}

// commandFiles is the note under every done card's file list (design
// 「工作区」文件清单): the list has the executors' file tools only.
const commandFiles = "命令改动的文件没有列出"

// filesBlock lists the round's file changes, deletions first and red, and
// counts them when there are more than maxListed.
func (p pen) filesBlock(v *taskView) string {
	d := p.d
	if v.Total == 0 {
		if v.State == "done" {
			return "这一轮没有用文件工具改文件（" + commandFiles + "）。"
		}
		return ""
	}
	ls := make([]string, 0, len(v.Files)+1)
	for _, f := range v.Files {
		label, color := "~ 修改", "blue"
		switch f.Change {
		case "added":
			label, color = "+ 新建", "green"
		case "deleted":
			label, color = "− 删除", "red"
		}
		if !d.colors && f.Change == "deleted" {
			label = d.bold(label)
		}
		ls = append(ls, d.color(color, label+"　"+d.esc(f.Path)))
	}
	if v.Total > len(v.Files) {
		var n []string
		for _, c := range []struct {
			name  string
			count int
		}{{"新建", v.Added}, {"修改", v.Modified}, {"删除", v.Deleted}} {
			if c.count > 0 {
				n = append(n, fmt.Sprintf("%s %d", c.name, c.count))
			}
		}
		ls = append(ls, d.grey(fmt.Sprintf("…还有 %d 个（共 %d 个：%s）", v.Total-len(v.Files), v.Total, strings.Join(n, "、"))))
	}
	if v.State == "done" {
		ls = append(ls, d.grey(commandFiles))
	}
	return d.lines(ls...)
}

func (p pen) unsentBlock(v *taskView) string {
	ls := make([]string, 0, len(v.Unsent))
	for _, u := range v.Unsent {
		ls = append(ls, "没有发送："+p.d.esc(u.Name)+"："+p.d.esc(u.Reason))
	}
	return p.d.lines(ls...)
}

func (p pen) skipped(v *taskView) string {
	ls := make([]string, 0, len(v.Skipped))
	for _, s := range v.Skipped {
		ls = append(ls, "没做："+p.d.esc(s)+"（没有得到你的同意）")
	}
	return p.d.lines(ls...)
}

func (p pen) notes(v *taskView) string {
	ls := make([]string, 0, len(v.Notes))
	for _, n := range v.Notes {
		if t := noteTextAt(n, p.loc); t != "" {
			ls = append(ls, p.d.grey(p.d.esc(t)))
		}
	}
	return p.d.lines(ls...)
}

// gitBlock is the technical small print of a git task (R5.8): the branch
// checked out at the end of the round, tests, pushes and PRs.
func (p pen) gitBlock(v *taskView) string {
	d := p.d
	var ls []string
	if g := v.Git; g != nil && v.State == "done" {
		branch := "分支 " + g.Branch
		if g.Branch == "" {
			branch = "不在任何分支上（detached HEAD）"
		}
		ls = append(ls, d.grey(d.esc(branch)))
	}
	if v.Test != nil {
		ls = append(ls, d.grey(d.esc(testLine(v.Test))))
	}
	for _, x := range v.Proxies {
		text, label, url := proxyLine(x)
		line := d.grey(d.esc(text))
		if l := d.link(label, url); l != "" {
			line += d.grey("：") + l
		}
		ls = append(ls, line)
	}
	return d.lines(ls...)
}

func (p pen) done(v *taskView) im.Card {
	tail := ""
	if v.Kind == task.KindGit {
		tail = p.gitBlock(v)
	}
	return im.Card{Title: "已完成", Status: "done",
		Body:   blocks(p.replyBlock(v), p.filesBlock(v), p.unsentBlock(v), tail, p.skipped(v), p.notes(v), p.next(v)),
		Footer: p.footer(v)}
}

// next says where the next message goes, under a finished round: the
// latest card of the chat names the task a plain message continues.
func (p pen) next(v *taskView) string {
	if v.Number == 0 {
		return ""
	}
	return p.d.grey(p.d.esc(fmt.Sprintf("直接发消息就接着 #%d 做；开新任务发 /new 加上要做的事。", v.Number)))
}

// kept says that what the round did stays in the workspace (design「工作区」:
// 停止、失败、超时只结束执行进程，不回滚，不推送).
func (p pen) kept(v *taskView) string {
	s := "已做的改动留在工作区，没有推送。"
	if v.Kind == task.KindGit && v.Git != nil && v.Git.Branch != "" {
		s = "已做的改动留在工作区（分支 " + p.d.esc(v.Git.Branch) + "），没有推送。"
	}
	if v.Total > 0 {
		s = strings.TrimSuffix(s, "。") + fmt.Sprintf("，记录到 %d 个文件。", v.Total)
	}
	return s
}

func (p pen) notDone(v *taskView) im.Card {
	d := p.d
	var head string
	switch {
	case v.ElapsedMs == 0 && v.Total == 0 && v.Reason == task.ReasonCancelled:
		head = "已中止，没有执行。"
	case v.Reason == task.ReasonCancelled:
		head = d.lines("已中止。", p.kept(v), "长按这张卡片回复，可以接着做"+d.fallback("#%d 内容", v.Number)+"。")
	case v.Reason == task.ReasonInvalidConfig:
		head = d.lines(notDoneReason(v.Reason, v.ErrorCode), "可以长按这张卡片回复，再发一次"+d.fallback("#%d 内容", v.Number)+"。")
	case v.ErrorCode == kiro.ErrSessionInIDE:
		// Not started: the session is the IDE's right now; nothing to keep.
		head = d.lines(notDoneReason(v.Reason, v.ErrorCode))
	case v.ErrorCode == kiro.ErrConfigInWorkspace:
		// Refused before the AI started: nothing to keep, the owner lets
		// the commands run on the computer and sends it again.
		head = d.lines(notDoneReason(v.Reason, v.ErrorCode),
			"回到电脑上"+d.bold(appmode.Open())+"，看一下这些命令，没问题就点「允许」；不确定的话，换一个文件夹。",
			"允许以后，长按这张卡片回复，再发一次"+d.fallback("#%d 内容", v.Number)+"。")
	case v.Executor == customExecutor && strings.HasPrefix(v.ErrorCode, "custom_"):
		head = d.lines(d.esc(customReason(v.ErrorCode, p.assistant(v.Executor, v.Model))), p.kept(v),
			"长按这张卡片回复，可以接着做"+d.fallback("#%d 内容", v.Number)+"。")
	default:
		head = d.lines(notDoneReason(v.Reason, v.ErrorCode), p.kept(v), "长按这张卡片回复，可以接着做"+d.fallback("#%d 内容", v.Number)+"。")
	}
	tech := ""
	if v.Kind == task.KindGit {
		tech = p.gitBlock(v)
	}
	// The partial reply comes after a rule (kiro-bridge's 出错了 layout).
	part := p.replyBlock(v)
	if part != "" {
		head = blocks(head, "---", part)
	}
	title, status := "出错了", "error"
	switch {
	case v.Reason == task.ReasonCancelled:
		title, status = "已中止", "stopped"
	case v.ErrorCode == kiro.ErrConfigInWorkspace:
		title, status = "需要你回到电脑前", "needs_owner"
	}
	return im.Card{Title: title, Status: status,
		Body:   blocks(head, p.unsentBlock(v), tech, p.skipped(v), p.notes(v)),
		Footer: p.footer(v)}
}

func (p pen) needsOwner(v *taskView) im.Card {
	d := p.d
	why := ownerReason(v.Reason, v.ErrorCode, v.Executor)
	if v.Executor == customExecutor {
		why = customOwnerReason(v.Reason, v.ErrorCode, p.assistant(v.Executor, v.Model))
	}
	ls := []string{d.esc(why) + "，这一轮没能做。",
		"回到电脑后，" + d.bold(appmode.Open()) + "，" + ownerAction(v.Reason) + "，然后再发一次。"}
	if v.Reason == task.PauseDependencyMissing {
		ls = append(ls, isolation)
	}
	if v.Total > 0 {
		ls = append(ls, "已做的改动留在工作区。")
	}
	return im.Card{Title: "需要你回到电脑前", Status: "needs_owner", Body: blocks(d.lines(ls...), p.notes(v)),
		Footer: p.footer(v)}
}

// planButtons are a proposal's choice (v7 第 3 步): 交给研发团队 when the
// project has a team that can take it, and 就在这里做. DingTalk answers by
// a reply to the card (planHint).
func (p pen) planButtons(v *taskView) []im.Button {
	if p.d.ch != Lark {
		return nil
	}
	id := itoa(v.PlanRound)
	var out []im.Button
	if v.PlanTeam != "" {
		out = append(out, im.Button{Text: "交给研发团队", Primary: true, Callback: im.Callback{Object: im.CallbackPlan, ID: id, Option: im.OptionHand}})
	}
	return append(out, im.Button{Text: "就在这里做", Callback: im.Callback{Object: im.CallbackPlan, ID: id, Option: im.OptionKeep}})
}

func (p pen) planHint(v *taskView) string {
	switch {
	case p.d.ch == Lark && v.PlanTeam != "":
		return p.d.grey(p.d.esc("点「交给研发团队」，前面聊的内容会一起带过去；电脑上的「对话」里能改目标、换团队。"))
	case p.d.ch == Lark:
		return p.d.grey(p.d.esc("要建团队，回到电脑上的「对话」里点「给这个项目建团队」。"))
	case v.PlanTeam != "":
		return p.d.grey(p.d.esc("长按这张卡片回复「交给团队」或「就在这里做」。"))
	}
	return p.d.grey(p.d.esc("长按这张卡片回复「就在这里做」；要建团队，回到电脑上的「对话」里建。"))
}

// tokens writes a token count short: 980, 9.4k, 210k, 1.2M.
func tokens(n int64) string {
	trim := func(f float64, unit string) string {
		s := strconv.FormatFloat(f, 'f', 1, 64)
		return strings.TrimSuffix(s, ".0") + unit
	}
	switch {
	case n >= 1_000_000:
		return trim(float64(n)/1_000_000, "M")
	case n >= 100_000:
		return strconv.FormatInt((n+500)/1000, 10) + "k"
	case n >= 1000:
		return trim(float64(n)/1000, "k")
	}
	return strconv.FormatInt(n, 10)
}
