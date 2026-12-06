package card

import (
	"fmt"
	"strings"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

// pen draws views as cards in one dialect, with times in loc.
type pen struct {
	d   dialect
	loc *time.Location
}

// task draws a round's task card in one of the five states (R5.8).
func (p pen) task(v *taskView) im.Card {
	switch v.State {
	case "queued":
		return p.queued(v)
	case "running":
		return p.running(v)
	case "done":
		return p.done(v)
	case "needs_owner":
		return p.needsOwner(v)
	}
	return p.notDone(v)
}

// where is the card's first line: the work happens in a copy.
func (v *taskView) where() string {
	switch {
	case v.Workspace == "":
		return "在副本里做"
	case v.Kind == task.KindGit:
		return "在「" + v.Workspace + "」的副本里做"
	}
	return "复制了一份「" + v.Workspace + "」，在副本里做"
}

func (p pen) context(v *taskView) string {
	if !v.FollowUp {
		return ""
	}
	return p.d.grey(fmt.Sprintf("接着 #%d 做 · 同一份副本", v.Number))
}

func (p pen) queued(v *taskView) im.Card {
	body := p.d.lines(p.context(v), fmt.Sprintf("排在 #%d 正在做的那一轮之后，那一轮做完就开始。", v.Number))
	return im.Card{Title: "排队中", Status: "queued", Body: blocks(body, p.notes(v)),
		Footer: joinDot(fmt.Sprintf("#%d", v.Number), execName(v.Executor))}
}

func (p pen) running(v *taskView) im.Card {
	d := p.d
	title, status := "正在做", "running"
	if v.Waiting != "" {
		title, status = "等你确认 ↓", "ask"
	}
	done, now := d.color("green", "✓"), d.color("blue", "●")
	ls := []string{p.context(v)}
	if !v.FollowUp {
		ls = append(ls, done+" "+d.esc(v.where()))
	}
	steps := v.Steps
	if len(steps) > 3 {
		steps = steps[len(steps)-3:]
	}
	for i, s := range steps {
		mark := done
		if i == len(steps)-1 && v.Waiting == "" {
			mark = now
		}
		ls = append(ls, mark+" "+d.esc(s))
	}
	if v.Waiting != "" {
		ls = append(ls, d.color("orange", "●")+" "+d.bold("等你确认：")+d.esc(v.Waiting)+"（确认卡片另发了一条）")
	}
	c := im.Card{Title: title, Status: status, Body: blocks(d.lines(ls...), p.notes(v))}
	hint := ""
	switch {
	case d.buttons && v.Stop:
		c.Buttons = []im.Button{{Text: "停止", Callback: im.Callback{Object: im.CallbackTask, ID: itoa(v.TaskID), Option: im.OptionStop}}}
	case d.buttons:
		hint = "发「停止」可停下"
	default:
		hint = "长按回复「停止」可停下" + d.fallback("停止 #%d", v.Number)
	}
	c.Footer = joinDot(fmt.Sprintf("#%d", v.Number), execName(v.Executor), sofar(v.ElapsedMs), hint)
	return c
}

// footer is the small print under a finished round: number, executor,
// time and Kiro's credits, and how to continue.
func (p pen) footer(v *taskView) string {
	var t, cr string
	if v.ElapsedMs > 0 {
		t = spent(v.ElapsedMs)
		if v.Executor == string(task.Kiro) {
			cr = credits(v.Credits)
		}
	}
	return joinDot(fmt.Sprintf("#%d", v.Number), execName(v.Executor), t, cr,
		"长按回复可接着改"+p.d.fallback("#%d 内容", v.Number))
}

// replyBlock is the reply's first page, and where the rest went.
func (p pen) replyBlock(v *taskView) string {
	if !v.Paged {
		return ""
	}
	first := v.First
	if strings.TrimSpace(first) == "" && v.State == "done" && v.Pages <= 1 {
		first = p.d.grey("（AI 没有写说明）")
	}
	var more string
	if v.Pages > 1 {
		more = p.d.grey(fmt.Sprintf("回复较长，后面还有 %d 页，接着发在下面。", v.Pages-1))
	}
	if v.Cut > 0 {
		more = p.d.lines(more, p.d.grey(fmt.Sprintf("回复太长，后面还有 %d 页没有发，回到电脑上看完整的回复。", v.Cut)))
	}
	return blocks(first, more)
}

// filesBlock lists the changes, deletions first and red, and counts them
// when there are more than maxListed.
func (p pen) filesBlock(v *taskView) string {
	d := p.d
	if v.Total == 0 {
		if v.State == "done" {
			return "这一轮没有改文件。"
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
		if t := noteTexts[n]; t != "" {
			ls = append(ls, p.d.grey(t))
		}
	}
	return p.d.lines(ls...)
}

// plainBlock is what a plain task's card says about putting back: the
// changes wait in the copy, the latest put-back or undo, and on DingTalk
// the long-press reply hints instead of the buttons.
func (p pen) plainBlock(v *taskView) string {
	d, o, st := p.d, v.Outcome, v.putBackState()
	var ls []string
	switch {
	case o != nil && o.State == task.PutBackNotNow && st == task.PutBackNotNow:
		ls = append(ls, fmt.Sprintf("先不放（%s）：改动留在副本里，想放回时再放。", clockOf(o.AtMs, p.loc)))
	case o != nil && o.State == task.RecordDone && !o.Undo:
		ls = append(ls, fmt.Sprintf("放回了 %d 个文件。", o.Written))
		if o.Kept > 0 {
			ls = append(ls, fmt.Sprintf("%d 个文件保留了你的版本，AI 改的版本留在副本里。", o.Kept))
		}
	case o != nil && o.State == task.RecordDone:
		ls = append(ls, fmt.Sprintf("已撤回（%s）：恢复了 %d 个文件，这些改动回到了副本里，可以重新放回。", clockOf(o.AtMs, p.loc), o.Written))
		if o.Kept > 0 {
			ls = append(ls, fmt.Sprintf("%d 个文件保留了现在的版本。", o.Kept))
		}
	case o != nil && o.State == task.RecordWaitingChoice && o.Undo:
		ls = append(ls, fmt.Sprintf("已恢复 %d 个文件；之后又改过的文件，等你在冲突卡片上选。", o.Written))
	case o != nil && o.State == task.RecordWaitingChoice:
		ls = append(ls, fmt.Sprintf("已放回 %d 个文件；你在电脑上也改过的文件，等你在冲突卡片上选。", o.Written))
	case o != nil && o.Undo:
		ls = append(ls, "撤回没完成，已恢复原样，可以再撤回一次。")
	case o != nil:
		ls = append(ls, "放回没完成，已恢复原样，可以重新放回。")
	case st == task.PutBackOffered:
		ls = append(ls, "现在还在副本里，你的文件夹没变。")
		if v.Deleted > 0 {
			ls = append(ls, "删除也只在副本里，放回时才会真正删掉。")
		}
	}
	if o != nil {
		for _, h := range o.Held {
			ls = append(ls, "没有放回："+d.esc(h.Path)+"（"+heldText(h.Reason)+"）")
		}
		if o.HeldTotal > len(o.Held) {
			ls = append(ls, fmt.Sprintf("…还有 %d 个没有放回", o.HeldTotal-len(o.Held)))
		}
	}
	if o != nil && o.State == task.RecordDone && !o.Undo {
		ls = append(ls, "想撤回，长按这张卡片回复「撤回」"+d.fallback("#%d 撤回", v.Number)+"。")
	}
	if !d.buttons && !d.plain {
		switch {
		case v.Super && (st == task.PutBackOffered || st == task.PutBackNotNow):
			ls = append(ls, d.bold("到最新的卡片上放回。"))
		case st == task.PutBackOffered:
			ls = append(ls, d.bold("长按这张卡片回复「放回」或「先不放」")+d.fallback("#%d 放回", v.Number))
		case st == task.PutBackNotNow:
			ls = append(ls, d.bold("想放回时，长按这张卡片回复「放回」")+d.fallback("#%d 放回", v.Number))
		}
	}
	return d.lines(ls...)
}

// putBackButtons are the Lark buttons of a plain task's done card.
func (p pen) putBackButtons(v *taskView) []im.Button {
	if !p.d.buttons || v.Kind != task.KindPlain || v.State != "done" {
		return nil
	}
	id, round := itoa(v.TaskID), itoa(v.RoundID)
	put := im.Button{Text: "放回我的文件夹", Primary: true,
		Callback: im.Callback{Object: im.CallbackTask, ID: id, Round: round, Option: im.OptionPutBack}}
	notNow := im.Button{Text: "先不放", Callback: im.Callback{Object: im.CallbackTask, ID: id, Round: round, Option: im.OptionNotNow}}
	o, st := v.Outcome, v.putBackState()
	off := func(b im.Button, text string) im.Button {
		b.Text, b.Disabled = text, true
		return b
	}
	switch {
	case o != nil && o.State == task.RecordDone && !o.Undo:
		return []im.Button{off(put, "已放回 · "+clockOf(o.AtMs, p.loc))}
	case o != nil && o.State == task.RecordWaitingChoice:
		return []im.Button{off(put, "先在冲突卡片上选一下")}
	case st == task.PutBackRequested:
		return []im.Button{off(put, "正在放回…")}
	case v.Super && (st == task.PutBackOffered || st == task.PutBackNotNow):
		return []im.Button{off(put, "到最新的卡片上放回")}
	case st == task.PutBackOffered:
		return []im.Button{put, notNow}
	case st == task.PutBackNotNow && o != nil:
		return []im.Button{put, off(notNow, "先不放 · "+clockOf(o.AtMs, p.loc))}
	case st == task.PutBackNotNow:
		return []im.Button{put, off(notNow, "先不放")}
	}
	return nil
}

// gitBlock is the technical small print of a git task (R5.8): branch,
// local commits, lines, tests, pushes and PRs, and the merge command. A
// round not done names its branch elsewhere and has nothing to merge.
func (p pen) gitBlock(v *taskView) string {
	d := p.d
	var ls []string
	if g := v.Git; g != nil && v.State == "done" {
		ls = append(ls, d.grey(d.esc(joinDot("分支 "+g.Branch, fmt.Sprintf("本地提交 %d 个", g.Commits),
			fmt.Sprintf("+%d −%d 行", g.Insertions, g.Deletions)))))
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
	tech := d.lines(ls...)
	if v.Git == nil || v.Git.MergeCommand == "" || v.State != "done" {
		return tech
	}
	ws := "这个仓库"
	if v.Workspace != "" {
		ws = "「" + d.esc(v.Workspace) + "」"
	}
	merge := "回到电脑合并：在" + ws + "的默认分支上运行" + "\n" + d.code(v.Git.MergeCommand)
	if d.ch == DingTalk {
		merge = "回到电脑合并：在" + ws + "的默认分支上运行 " + d.code(v.Git.MergeCommand)
	}
	return blocks(tech, merge)
}

func (p pen) done(v *taskView) im.Card {
	title, status := "做完了", "done"
	if o := v.Outcome; o != nil && o.State == task.RecordDone && v.Kind == task.KindPlain {
		title, status = "已放回 · "+clockOf(o.AtMs, p.loc), "put"
		if o.Undo {
			title, status = "已撤回 · "+clockOf(o.AtMs, p.loc), "done"
		}
	}
	tail := p.plainBlock(v)
	if v.Kind == task.KindGit {
		tail = p.gitBlock(v)
	}
	return im.Card{Title: title, Status: status,
		Body:    blocks(p.replyBlock(v), p.filesBlock(v), p.unsentBlock(v), tail, p.skipped(v), p.notes(v)),
		Footer:  p.footer(v),
		Buttons: p.putBackButtons(v)}
}

func (p pen) notDone(v *taskView) im.Card {
	d := p.d
	ls := []string{d.bold(d.esc(notDoneReason(v.Reason, v.ErrorCode)))}
	switch {
	case v.ElapsedMs == 0 && v.Total == 0 && v.Reason == task.ReasonCancelled:
		ls = append(ls, "这一条还没开始做就取消了。")
	case v.Reason == task.ReasonInvalidConfig:
		ls = append(ls, "可以长按这张卡片回复，再发一次"+d.fallback("#%d 内容", v.Number)+"。")
	default:
		kept := "已做的改动留在副本里，没有放回。"
		if v.Kind == task.KindGit {
			kept = "已做的改动留在副本里，没有提交，也没有推送。"
			if v.Git != nil && v.Git.Branch != "" {
				kept = "已做的改动留在副本里（分支 " + d.esc(v.Git.Branch) + "），没有提交，也没有推送。"
			}
		}
		if v.Total > 0 {
			kept = strings.TrimSuffix(kept, "。") + fmt.Sprintf("，涉及 %d 个文件。", v.Total)
		}
		ls = append(ls, kept, "长按这张卡片回复，可以接着做"+d.fallback("#%d 内容", v.Number)+"。")
	}
	tech := ""
	if v.Kind == task.KindGit {
		tech = p.gitBlock(v)
	}
	return im.Card{Title: "没做完", Status: "not_done",
		Body:   blocks(d.lines(ls...), p.replyBlock(v), p.unsentBlock(v), tech, p.skipped(v), p.notes(v)),
		Footer: p.footer(v)}
}

func (p pen) needsOwner(v *taskView) im.Card {
	d := p.d
	ls := []string{d.esc(ownerReason(v.Reason, v.ErrorCode, v.Executor)) + "，这一轮没能做。",
		"回到电脑后，" + d.bold("双击 AgentRelay") + "，" + ownerAction(v.Reason) + "，然后再发一次。"}
	if v.Reason == task.PauseDependencyMissing {
		ls = append(ls, isolation)
	}
	if v.Total > 0 {
		ls = append(ls, "已做的改动留在副本里。")
	}
	return im.Card{Title: "需要你回到电脑前", Status: "needs_owner", Body: blocks(d.lines(ls...), p.notes(v)),
		Footer: joinDot(fmt.Sprintf("#%d", v.Number), execName(v.Executor))}
}
