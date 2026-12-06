package card

import (
	"fmt"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

// approval draws an approval card (R5.5): what the AI wants to do, its
// impact and the rule, the 30-minute limit and that agreeing lets the
// round's other ask-first actions run; later who decided when.
func (p pen) approval(v *approvalView) im.Card {
	d := p.d
	what := []string{d.bold(fmt.Sprintf("#%d 想做：", v.Number)) + d.esc(v.Summary)}
	if x := v.Push; x != nil {
		plan := "实际要做：把分支 " + x.Branch + " 推到 " + x.Remote + " 的同名分支（不强推）"
		if x.PR {
			plan += "，再开一个合到 " + x.Base + " 的 PR"
		}
		what = append(what, d.esc(plan))
	}
	what = append(what, "影响　"+d.esc(ruleImpact(v.RuleID)), "原因　"+d.esc(ruleWhy(v.RuleID)))
	at := clockOf(v.DecidedAtMs, p.loc)
	if v.State == "pending" || v.State == "" {
		c := im.Card{Title: "等你确认：" + oneLine(v.Summary, 40), Status: "ask",
			Body: blocks(d.lines(what...), "同意后，这一轮里其他需要确认的动作也会直接做。"),
			Footer: joinDot(fmt.Sprintf("#%d", v.Number),
				fmt.Sprintf("30 分钟内没回就当不同意（%s 前）", clockOf(v.ExpiresAtMs, p.loc)))}
		id := itoa(v.ApprovalID)
		if d.buttons {
			c.Buttons = []im.Button{
				{Text: "同意", Primary: true, Callback: im.Callback{Object: im.CallbackApproval, ID: id, Option: im.OptionApprove}},
				{Text: "不同意", Callback: im.Callback{Object: im.CallbackApproval, ID: id, Option: im.OptionDecline}},
			}
		} else {
			c.Body = blocks(c.Body, d.bold("长按这张卡片回复「同意」或「不同意」")+
				fmt.Sprintf("（或发「同意 #%d」「不同意 #%d」）", v.Number, v.Number))
		}
		return c
	}
	var title, result string
	switch {
	case v.State == string(task.Approved):
		title, result = "已同意 · "+at, "你在 "+at+" 同意了。"
	case v.State == string(task.Declined):
		title, result = "没同意 · "+at, "你在 "+at+" 没同意，这一步不做。"
	case v.Source == string(task.SourceTimeout):
		title, result = "超时，按不同意处理", "30 分钟内没回，按不同意处理，这一步不做。"
	case v.Source == string(task.SourceStop):
		title, result = "已失效", "任务停下了，这个确认已失效。"
	case v.Source == string(task.SourceRestart):
		title, result = "已失效", "后台重启过，这个确认已失效。AI 需要时会重新问你。"
	default:
		title, result = "已失效", "这个确认已失效。"
	}
	c := im.Card{Title: title, Status: "decided", Body: blocks(d.lines(what...), d.bold(result)),
		Footer: fmt.Sprintf("#%d", v.Number)}
	if d.buttons {
		c.Buttons = []im.Button{{Text: trimStop(result), Disabled: true,
			Callback: im.Callback{Object: im.CallbackApproval, ID: itoa(v.ApprovalID), Option: im.OptionApprove}}}
	}
	return c
}

// trimStop drops a sentence's full stop for a button.
func trimStop(s string) string {
	r := []rune(s)
	if n := len(r); n > 0 && r[n-1] == '。' {
		r = r[:n-1]
	}
	return oneLine(string(r), 40)
}

// conflict draws a conflict card: the files changed on the computer, one
// choice for all of them, later the choice.
func (p pen) conflict(v *conflictView) im.Card {
	d := p.d
	ai, mine := "都用 AI 改的", "都保留我的"
	title, intro, rest := "放回前要你选", "这些文件在 AI 做事期间，你在电脑上也改过：", "没冲突的文件已经放回了。选「都保留我的」时，AI 改的版本留在副本里。"
	if v.Undo {
		ai, mine = "都恢复", "都保留现在的"
		title, intro, rest = "撤回前要你选", "这些文件在放回之后，你在电脑上又改过：", "其余文件已经恢复了。"
	}
	ls := []string{intro}
	for _, f := range v.Files {
		when := "你在电脑上删掉了"
		if f.Exists {
			when = "你在 " + p.when(f.ModTime) + " 改过"
		}
		ls = append(ls, d.bold(d.esc(f.Path))+"（"+when+"）")
	}
	if v.Total > len(v.Files) {
		ls = append(ls, d.grey(fmt.Sprintf("…还有 %d 个（共 %d 个）", v.Total-len(v.Files), v.Total)))
	}
	c := im.Card{Title: title, Status: "conflict", Footer: fmt.Sprintf("#%d", v.Number)}
	id := itoa(v.PutBackID)
	if v.Choice != "" {
		chosen := ai
		if v.Choice == task.ChoiceMine {
			chosen = mine
		}
		c.Title, c.Status = "已选："+chosen+" · "+clockOf(v.ChosenAtMs, p.loc), "decided"
		c.Body = blocks(d.lines(ls...), "已按你的选择处理。")
		if d.buttons {
			c.Buttons = []im.Button{{Text: "已选：" + chosen, Disabled: true,
				Callback: im.Callback{Object: im.CallbackPutBack, ID: id, Option: v.Choice}}}
		}
		return c
	}
	c.Body = blocks(d.lines(ls...), rest)
	if d.buttons {
		c.Buttons = []im.Button{
			{Text: ai, Primary: true, Callback: im.Callback{Object: im.CallbackPutBack, ID: id, Option: im.OptionAI}},
			{Text: mine, Callback: im.Callback{Object: im.CallbackPutBack, ID: id, Option: im.OptionMine}},
		}
	} else {
		reply := "都用 AI 的"
		if v.Undo {
			reply = "都恢复"
		}
		c.Body = blocks(c.Body, d.bold("长按这张卡片回复「"+reply+"」或「"+mine+"」")+d.fallback("#%d "+reply, v.Number))
	}
	return c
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

// page draws a continuation page of a long reply: 「#n 续 k/m」.
func (p pen) page(v *pageView) im.Card {
	return im.Card{Title: fmt.Sprintf("#%d 续 %d/%d", v.Number, v.Page, v.Pages), Status: "page", Body: v.Text,
		Footer: joinDot(fmt.Sprintf("#%d", v.Number), "长按回复可接着改"+p.d.fallback("#%d 内容", v.Number))}
}

// notice draws a page of an IDE completion push (R9.3).
func (p pen) notice(v *noticeView) im.Card {
	title := "IDE 里的「" + v.Title + "」做完了"
	if v.Page > 1 {
		title = fmt.Sprintf("IDE 里的「%s」续 %d/%d", v.Title, v.Page, v.Pages)
	}
	body := v.Text
	if v.Page == 1 && v.Pages > 1 {
		body = blocks(body, p.d.grey(fmt.Sprintf("后面还有 %d 页，接着发在下面。", v.Pages-1)))
	}
	return im.Card{Title: title, Status: "notice", Body: body, Footer: "长按回复，可以在手机上接着这个会话做"}
}
