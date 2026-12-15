package card

import (
	"fmt"
	"strings"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
	"agentrelay/internal/wt"
)

// approval draws an approval card (R5.5): what the AI wants to do, its
// impact and the rule, that it waits for the owner (one reminder after an
// hour, no expiry) and that agreeing lets the round's other ask-first
// actions run; later who decided when.
func (p pen) approval(v *approvalView) im.Card {
	d := p.d
	// The bold ends before the colon: Lark does not close ** right after
	// punctuation followed by a letter (「**想做：**删除」 showed the stars).
	what := []string{d.bold(fmt.Sprintf("#%d 想做", v.Number)) + "：" + d.esc(v.Summary)}
	if c, ok := strings.CutPrefix(v.Summary, scheduler.SummaryCommand); ok {
		what = []string{d.bold(fmt.Sprintf("#%d 想运行这条命令", v.Number)) + "：", d.code(strings.ReplaceAll(splitCommand(c), "```", "'''"))}
	}
	site := false
	if c, ok := strings.CutPrefix(v.Summary, wt.ConfirmPrefix); ok {
		// A work site write (internal/wt): the site and its environment,
		// production in red, then the request exactly as it will be sent.
		site = true
		first, req, _ := strings.Cut(c, "\n")
		where := d.esc(first)
		if strings.HasSuffix(first, "· 生产") {
			where = d.color("red", d.bold(d.esc(first)))
		}
		what = []string{d.bold(fmt.Sprintf("#%d 想在工作站点上做写操作", v.Number)) + "：", "站点　" + where}
		if req != "" {
			what = append(what, d.code(strings.ReplaceAll(req, "```", "'''")))
		}
	}
	if x := v.Push; x != nil {
		plan := "实际要做：把分支 " + x.Branch + " 推到 " + x.Remote + " 的同名分支（不强推）"
		if x.PR {
			plan += "，再开一个合到 " + x.Base + " 的 PR"
		}
		what = append(what, d.esc(plan))
	}
	what = append(what, "影响　"+d.esc(impactOf(v.RuleID, v.Summary)), "原因　"+d.esc(ruleWhy(v.RuleID)))
	at := clockOf(v.DecidedAtMs, p.loc)
	title := "等你确认"
	if v.Title != "" {
		title += "｜" + v.Title
	}
	if v.State == "pending" || v.State == "" {
		grant := "同意后，这一轮里其他需要确认的动作也会直接做（想每一项都问你，在控制台「权限」里关掉）。"
		if v.NoRoundGrant {
			grant = "同意只放行这一步，之后需要确认的动作还会再问你。"
		}
		footer := "不着急，等你回复；1 小时后还没回，会再提醒你一次"
		loose := looseWords
		if site {
			grant = "同意只放行上面这一个请求，AI 再发别的写请求还会再问你。看清站点和环境再点。"
			footer = fmt.Sprintf("AI 在等你回复；%d 分钟内没回，按不同意处理", int(wt.PhoneWait.Minutes()))
			loose = "直接回复「可以」「确认」也算同意，回复「不要」「取消」算不同意。"
		}
		c := im.Card{Title: title, Subtitle: p.subtitle(v.Number, v.convView), Status: "ask",
			Body:   blocks(d.lines(what...), grant, loose),
			Footer: footer}
		id := itoa(v.ApprovalID)
		if d.buttons {
			c.Buttons = []im.Button{
				{Text: "同意", Primary: true, Callback: im.Callback{Object: im.CallbackApproval, ID: id, Option: im.OptionApprove}},
				{Text: "不同意", Danger: true, Callback: im.Callback{Object: im.CallbackApproval, ID: id, Option: im.OptionDecline}},
			}
		} else {
			c.Body = blocks(c.Body, "长按这张卡片回复「同意」或「不同意」"+
				fmt.Sprintf("（或发「同意 #%d」「不同意 #%d」）", v.Number, v.Number))
		}
		return c
	}
	// Decided (kiro-bridge): the title stays, the card is grey, the state and
	// who decided when are in the body, and the buttons are gone.
	var state, result string
	switch {
	case v.State == string(task.Approved) && v.Via == task.ViaConsole:
		state, result = "已同意，正在继续", "你在 "+at+" 在电脑上同意了。"
	case v.State == string(task.Approved):
		state, result = "已同意，正在继续", "你在 "+at+" 同意了。"
	case v.State == string(task.Declined) && v.Via == task.ViaConsole:
		state, result = "已不同意", "你在 "+at+" 在电脑上不同意，这一步不做。"
	case v.State == string(task.Declined):
		state, result = "已不同意", "你在 "+at+" 不同意，这一步不做。"
	case v.Source == string(task.SourceTimeout):
		state, result = "已不同意", "当时没回，按不同意处理，这一步没做。"
	case v.Source == string(task.SourceStop):
		state, result = "已失效", "任务停下了，这个确认已失效。"
	case v.Source == string(task.SourceRestart):
		state, result = "已失效", "后台重启过，这个确认已失效。AI 需要时会重新问你。"
	default:
		state, result = "已失效", "这个确认已失效。"
	}
	return im.Card{Title: title, Subtitle: p.subtitle(v.Number, v.convView), Status: "decided", Body: blocks(d.lines(what...), d.bold(state), result)}
}

// when is a file's change time on the computer, with the date.
func (p pen) when(msTime int64) string {
	if msTime == 0 {
		return "刚才"
	}
	t := time.UnixMilli(msTime).In(p.loc)
	return t.Format("1月2日 15:04")
}

// Verification card states (VerifyCard.State).
const (
	VerifyReceived = "received" // the message arrived: the card is sent
	VerifyUpdated  = "updated"  // the card is updated in place once
	VerifyDone     = "done"     // Lark: the button's callback arrived
)

// verify draws the verification card of 「试一下」(R4.1).
func (p pen) verify(v *verifyView) im.Card {
	if v.Contact {
		return p.contact(v)
	}
	d := p.d
	at := time.UnixMilli(v.AtMs).In(p.loc).Format("15:04:05")
	c := im.Card{Title: "验通：收到了你的消息", Status: "verify", Footer: "AgentRelay 验通"}
	button := im.Button{Text: "收到了", Primary: true, Callback: im.Callback{Object: im.CallbackVerify, ID: v.VerifyID}}
	switch v.State {
	case VerifyDone:
		c.Title, c.Status = "已验通", "verified"
		c.Body = "收到时间 " + at + "。卡片发送、更新和按钮都正常，回到引导页看结果。"
		if d.buttons {
			button.Text, button.Primary, button.Disabled = "已验通 · "+clockOf(v.DoneAtMs, p.loc), false, true
			c.Buttons = []im.Button{button}
		}
		return c
	case VerifyUpdated:
		c.Title = "验通：卡片能更新"
		c.Body = "收到时间 " + at + "。卡片发送和原地更新都正常。"
		if d.buttons {
			c.Body = d.lines(c.Body, "点下面的「收到了」，再回到引导页看结果。")
		} else {
			c.Body = d.lines(c.Body, "回到引导页，确认手机上看到了这张卡片。")
		}
	default:
		c.Body = "收到时间 " + at + "。正在检查这张卡片能不能原地更新…"
	}
	if d.buttons {
		c.Buttons = []im.Button{button}
	}
	return c
}

// contact draws the card that answers the owner's first message (Lark,
// the setup page's third screen): it asks whether it is the owner, and
// once confirmed the first task starts.
func (p pen) contact(v *verifyView) im.Card {
	c := im.Card{Title: "连上了你的 Mac", Status: "verify", Footer: "AgentRelay"}
	button := im.Button{Text: "是我，开始干活", Primary: true, Callback: im.Callback{Object: im.CallbackVerify, ID: v.VerifyID}}
	switch v.State {
	case VerifyDone:
		c.Status = "verified"
		c.Body = "确认是你本人。以后只处理这个账号的消息。\n刚才这句话已经交给 AI，进度看下一张卡片。"
		button.Text, button.Primary, button.Disabled = "✓ 是我 · "+clockOf(v.DoneAtMs, p.loc), false, true
	case VerifyUpdated:
		c.Body = "收到你的确认。再到电脑上的 AgentRelay 页面点一下「是我」，就开始干活。"
		button.Text, button.Primary, button.Disabled = "已在 Lark 上确认", false, true
	default:
		c.Body = "收到。开始之前确认一下：是你本人在用吗？\n以后只处理这个账号的消息。"
	}
	c.Buttons = []im.Button{button}
	return c
}

// page draws a continuation page of a long reply (kiro-bridge): 「<状态>｜续 k/N」
// in the state's color, the text, and no footer or button.
func (p pen) page(v *pageView) im.Card {
	return im.Card{Title: fmt.Sprintf("%s｜续 %d/%d", v.Title, v.Page, v.Pages), Subtitle: p.subtitle(v.Number, v.convView), Status: v.Status, Body: v.Text}
}

// notice draws a page of an IDE completion push (R9.3).
func (p pen) notice(v *noticeView) im.Card {
	head, status := "IDE 做完了", "done"
	if v.Ask {
		head, status = "IDE 等你回复", "ask"
	}
	title := head + "｜" + v.Title
	if v.Page > 1 {
		title = fmt.Sprintf("%s｜%s 续 %d/%d", head, v.Title, v.Page, v.Pages)
	}
	body := v.Text
	if v.Page == 1 && v.Pages > 1 {
		body = blocks(body, p.d.grey(fmt.Sprintf("后面还有 %d 页，接着发在下面。", v.Pages-1)))
	}
	// The footer (kiro-bridge): IDE, the workspace, the session title, the model.
	model := v.Model
	if model == "" {
		model = "-"
	}
	c := im.Card{Title: title, Status: status, Body: body, Footer: p.noticeFooter(v, model)}
	if p.d.ch == Lark && v.Page == 1 && v.CardID != 0 && !v.Group {
		c.Buttons = []im.Button{{Text: "在这个会话里继续", Primary: true,
			Callback: im.Callback{Object: im.CallbackNotice, ID: itoa(v.CardID)}}}
	}
	return c
}

// asksBack tells whether the last 200 characters of a conclusion ask the
// owner something (kiro-bridge's 等你回复).
func asksBack(s string) bool {
	r := []rune(s)
	if len(r) > 200 {
		r = r[len(r)-200:]
	}
	for _, w := range []string{"要不要", "是否", "请确认", "你定", "【需要确认】"} {
		if strings.Contains(string(r), w) {
			return true
		}
	}
	return false
}

// waitText says an approval wait in minutes or hours: 「10 分钟」「1 小时」.

// noticeFooter is an IDE push's small print, as kiro-bridge's: IDE, this
// Mac, the workspace, the model, the session's context usage, the account's
// credits and when the turn ended. The session title is the card's title.
func (p pen) noticeFooter(v *noticeView, model string) string {
	parts := []string{"IDE"}
	if v.Host != "" {
		parts = append(parts, "电脑："+p.d.esc(v.Host))
	}
	if v.Workspace != "" {
		parts = append(parts, "工作区："+p.d.esc(v.Workspace))
	}
	parts = append(parts, p.d.esc(model))
	if v.CtxPct != nil {
		parts = append(parts, contextText(*v.CtxPct))
	}
	if v.Quota != "" {
		parts = append(parts, "账号"+p.d.esc(v.Quota))
	}
	if v.AtMs != 0 {
		parts = append(parts, time.UnixMilli(v.AtMs).In(p.loc).Format("01-02 15:04"))
	}
	return joinDot(parts...)
}
