package card

import (
	"fmt"
	"strings"

	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// Welcome is the text sent when a binding is done (R5.9, interaction-v4
// scene A), for the channel providers (tasks 16, 17). workspace is the
// line's first workspace (name and kind git or plain); ch picks the reply
// hints.
func Welcome(ch im.ID, workspace, kind string) string {
	where := "我在你 Mac 上帮你干活。"
	if workspace != "" {
		where = "我在你 Mac 上的「" + workspace + "」文件夹里帮你干活。"
	}
	how := "每件事都在一份副本里做，你的文件不会变。做完我把改了哪些文件发给你，你点「放回我的文件夹」才会真正改过去。"
	if ch == DingTalk {
		how = "每件事都在一份副本里做，你的文件不会变。做完我把改了哪些文件发给你，你长按卡片回复「放回」才会真正改过去。"
	}
	examples := []string{"把这周的会议记录整理成一页周报", "把「报价」里的几张表合成一张，按客户排序", "看看合同草稿里有没有前后矛盾的地方"}
	if kind == task.KindGit {
		how = "每件事都在一份副本和单独的分支里做，你的代码不会变。做完我把改了哪些文件、分支和测试结果发给你，回到电脑合并才会真正改过去。"
		examples = []string{"修一下登录页的报错，跑一遍测试", "给 README 补上安装步骤", "看看这个函数为什么慢"}
	}
	return "绑定好了。" + where + "\n\n" + how + "\n\n可以这样说：\n· " + strings.Join(examples, "\n· ") +
		"\n\n发出后 1–2 秒内会出现卡片；没出现，说明 Mac 没开或没联网。想停下，发「停止」。"
}

// help is the reply to 帮助 and /help (R5.9, interaction-v4 scene M), with
// the commands requirements added.
func help(ch im.ID, ws *task.WorkspaceInfo) string {
	first := "直接说要做什么就行。"
	git := false
	if ws != nil && ws.Name != "" {
		first = "直接说要做什么就行，我在「" + ws.Name + "」里干活。"
		git = ws.Kind == task.KindGit
	}
	lines := []string{first}
	if git {
		lines = append(lines, "· 每件事都在副本和单独的分支里做，回到电脑合并才改你的代码")
	} else {
		lines = append(lines, "· 每件事都在副本里做，你说「放回」才改你的文件")
	}
	lines = append(lines,
		"· 装软件、上传到网上、改文件夹以外的东西，会先问你",
		"· 发「停止」：停下最近一件",
		"· 长按卡片回复：接着改 / 放回 / 撤回",
	)
	if ch == DingTalk {
		lines = append(lines, "· 长按回复不灵时，写上编号：「#12 内容」「同意 #12」「#12 放回」")
	}
	lines = append(lines,
		"· 发出后没出卡片：Mac 没开或没联网",
		"· /new：下一条消息开一件新的事；/new 内容：直接开",
		"· /ws：看有哪些文件夹；/ws 编号：换一个文件夹",
		"· /status：看现在在做什么",
		"· /list：看电脑上最近的会话；/use 编号：在手机上接着做",
		"· /pause、/resume：暂停、恢复接单",
	)
	return strings.Join(lines, "\n")
}

func kindName(kind string) string {
	if kind == task.KindGit {
		return "git 仓库"
	}
	return "普通文件夹"
}

func workspaceList(list []task.WorkspaceInfo, current int64) string {
	var b strings.Builder
	for _, w := range list {
		fmt.Fprintf(&b, "\n%d. %s（%s）", w.ID, w.Name, kindName(w.Kind))
		if w.ID == current {
			b.WriteString(" ← 现在用的")
		}
	}
	return b.String()
}

// usage answers a command word that locates nothing (R5.1).
func usage(ch im.ID, word string) string {
	switch word {
	case "同意", "不同意":
		if ch == Lark {
			return "「" + word + "」要点确认卡片上的按钮，或者长按确认卡片回复，也可以发「" + word + " #编号」。"
		}
		return "「" + word + "」要长按确认卡片回复，或者发「" + word + " #编号」。"
	case "放回", "先不放", "撤回":
		return "「" + word + "」要长按那件事的卡片回复，或者发「#编号 " + word + "」。"
	case "都用ai的", "都用ai改的", "都保留我的", "都恢复", "都保留现在的":
		w := map[string]string{"都用ai的": "都用 AI 的", "都用ai改的": "都用 AI 改的"}[word]
		if w == "" {
			w = word
		}
		return "「" + w + "」要长按冲突卡片回复，或者发「#编号 " + w + "」。"
	case "#":
		return "要接着某件事做，发「#编号 内容」，例如「#12 再加一段下周计划」。"
	case "/use":
		return "/use 后面写 /list 里的编号，例如「/use 2」。"
	}
	return "这个指令要写上编号，例如「" + word + " #12」。"
}

func numbers(ns []int64) string {
	out := make([]string, 0, len(ns))
	for _, n := range ns {
		out = append(out, fmt.Sprintf("#%d", n))
	}
	return strings.Join(out, "、")
}

var roundStates = map[string]string{"accepted": "准备开始", "running": "正在做", "waiting_approval": "等你确认", "queued": "排队中"}

var lineStates = map[string]string{"active": "正常", "paused": "暂停", "draft": "还没配置好", "waiting_for_owner": "还没配置好",
	"verifying": "正在验证"}

// pauseText is a line pause reason for /status and the paused-line reply.
func pauseText(reason string) string {
	switch reason {
	case task.PauseLoginExpired:
		return "AI 助手的登录过期了"
	case task.PauseVersionUnverified:
		return "AI 助手的版本还没经过验证"
	case task.PauseGuardSelfcheckFailed:
		return "安全检查（钩子自检）没通过"
	case task.PauseConfigCheckFailed:
		return "AI 助手的配置检查没通过"
	case task.PauseDependencyMissing:
		return "Mac 上找不到 AI 助手的程序了"
	case "":
		return "这条线路还没配置好"
	}
	return "这条线路有问题（" + reason + "）"
}

func status(st *task.Status) string {
	if st == nil {
		return "现在查不到状态，稍后再试。"
	}
	var ls []string
	if st.Workspace.ID != 0 {
		ls = append(ls, "现在用的文件夹：「"+st.Workspace.Name+"」（"+kindName(st.Workspace.Kind)+"）")
	} else {
		ls = append(ls, "现在没有可用的文件夹。")
	}
	if st.CurrentTask != 0 {
		ls = append(ls, fmt.Sprintf("当前的事：#%d", st.CurrentTask))
	}
	if len(st.Tasks) == 0 {
		ls = append(ls, "没有在做或排队的事。")
	} else {
		var ts []string
		for _, t := range st.Tasks {
			s := fmt.Sprintf("#%d %s", t.Number, roundStates[t.State])
			if t.Queued > 0 {
				s += fmt.Sprintf("，后面排着 %d 条", t.Queued)
			}
			ts = append(ts, s)
		}
		ls = append(ls, "在做的事："+strings.Join(ts, "；"))
	}
	if st.IntakePaused {
		ls = append(ls, "接单：已暂停（发 /resume 恢复）")
	} else {
		ls = append(ls, "接单：开着")
	}
	for _, l := range st.Lines {
		s := lineStates[l.State]
		if s == "" {
			s = l.State
		}
		if l.State == "paused" {
			s += "（" + pauseText(l.Reason) + "）"
		}
		ls = append(ls, "线路："+channelName(l.Channel)+" · "+execName(string(l.Executor))+" "+s)
	}
	return strings.Join(ls, "\n")
}

var refusals = map[string]string{
	scheduler.RefuseRoundInProgress:  "#%d 还在做，做完再放回。",
	scheduler.RefuseChoicePending:    "先在冲突卡片上选一下。",
	scheduler.RefuseNotLatest:        "到最新的卡片上放回。",
	scheduler.RefuseBusy:             "#%d 正在放回或撤回，等一下再试。",
	scheduler.RefuseNothing:          "#%d 现在没有要放回的改动。",
	scheduler.RefuseWorkspaceRemoved: "#%d 所在的文件夹已经从 AgentRelay 里移除了，不能放回。",
}

var undoRefusals = map[string]string{
	scheduler.RefuseUndoExpired:      "这次放回已经不能撤回了：放回超过 7 天了。",
	scheduler.RefuseUndoSuperseded:   "这次放回已经不能撤回了：之后又放回过一次。",
	scheduler.RefuseAlreadyUndone:    "这次放回已经撤回过了。",
	scheduler.RefuseNothing:          "#%d 还没有放回过，没有可撤回的。",
	scheduler.RefuseBusy:             "#%d 正在放回或撤回，等一下再试。",
	scheduler.RefuseChoicePending:    "先在冲突卡片上选一下。",
	scheduler.RefuseWorkspaceRemoved: "#%d 所在的文件夹已经从 AgentRelay 里移除了，不能撤回。",
}

func refusal(table map[string]string, reason string, n int64) string {
	t, ok := table[reason]
	if !ok {
		return fmt.Sprintf("#%d 现在不能这样做（%s）。", n, reason)
	}
	if strings.Contains(t, "%d") {
		return fmt.Sprintf(t, n)
	}
	return t
}

// names lists up to maxListed paths and counts the rest.
func names(paths []string) string {
	shown := paths
	if len(shown) > maxListed {
		shown = shown[:maxListed]
	}
	out := make([]string, 0, len(shown))
	for _, p := range shown {
		out = append(out, shortPath(p))
	}
	s := strings.Join(out, "、")
	if len(paths) > len(shown) {
		s += fmt.Sprintf(" 等 %d 个", len(paths))
	}
	return s
}

// replyText is a text reply (design「卡片」文本回复), in the words of
// interaction-v4.html; the commands requirements added are worded from
// requirements.
func replyText(r scheduler.Reply) string {
	n := r.Number
	ch := r.Chat.Channel
	fb := func(format string) string { return dingDialect.fallbackIf(ch, format, n) }
	switch r.Kind {
	case scheduler.ReplyHelp:
		return help(ch, r.Workspace)
	case scheduler.ReplyUsage:
		return usage(ch, r.Word)
	case scheduler.ReplyNewNext:
		return "好，下一条消息开一件新的事。"
	case scheduler.ReplyWorkspaces:
		if len(r.Workspaces) == 0 {
			return "还没有添加文件夹。回到电脑后双击 AgentRelay，在引导页添加一个。"
		}
		return "你添加的文件夹：" + workspaceList(r.Workspaces, r.Current) + "\n发「/ws 编号」换一个，下一条消息在那里开新的事。"
	case scheduler.ReplyWorkspaceSwitched:
		if r.Workspace == nil {
			return "好，换好了。下一条消息开一件新的事。"
		}
		return "好，换到「" + r.Workspace.Name + "」（" + kindName(r.Workspace.Kind) + "）。下一条消息在这里开新的事；正在做的事照旧在原来的文件夹做完。"
	case scheduler.ReplyWorkspaceUnknown:
		return "没找到叫「" + r.Text + "」的文件夹，或者有重名。请用编号：" + workspaceList(r.Workspaces, r.Current)
	case scheduler.ReplyStatus:
		return status(r.Status)
	case scheduler.ReplyIntakePaused:
		return "已暂停接单，发 /resume 恢复"
	case scheduler.ReplyPaused:
		if !r.Changed {
			return "已经是暂停接单了，发 /resume 恢复。"
		}
		return "好，暂停接单了。正在做和排队的事照常做完；停止、确认、放回照常。发 /resume 恢复。"
	case scheduler.ReplyResumed:
		if !r.Changed {
			return "接单本来就开着。"
		}
		return "好，恢复接单了。"
	case scheduler.ReplyLinePaused:
		return pauseText(r.Reason) + "，还没恢复，这条也处理不了。回到电脑后双击 AgentRelay，按页面提示处理。"
	case scheduler.ReplyKindUnverified:
		ws, kind := "这个文件夹", "这种文件夹"
		if r.Workspace != nil {
			ws, kind = "「"+r.Workspace.Name+"」", kindName(r.Workspace.Kind)
		}
		name := execName(string(r.Executor))
		if name == "" {
			name = "AI 助手"
		}
		return ws + "是" + kind + "，" + name + " 还没在" + kind + "上验证过，这条先不做。回到电脑后双击 AgentRelay，在引导页补做一次验证。"
	case scheduler.ReplyWorkspaceRemoved:
		return fmt.Sprintf("#%d 所在的文件夹已经从 AgentRelay 里移除了，不能再接着做。发「/new 内容」在现在的文件夹开一件新的事。", n)
	case scheduler.ReplyNoWorkspace:
		return "还没有可用的文件夹。回到电脑后双击 AgentRelay，在引导页添加一个。"
	case scheduler.ReplyNotFound:
		if n == 0 {
			return "没找到你说的那件事。发 /status 看看现在在做的事。"
		}
		return fmt.Sprintf("这里没有 #%d。发 /status 看看现在在做的事。", n)
	case scheduler.ReplyStopped:
		s := fmt.Sprintf("好，#%d 已停下。", n)
		switch {
		case r.WorkspaceKind == task.KindGit && r.Branch != "":
			s += "已做的改动留在副本里（分支 " + r.Branch + "），没有提交，也没有推送。"
		case r.WorkspaceKind == task.KindGit:
			s += "已做的改动留在副本里，没有提交，也没有推送。"
		default:
			s += "已做的改动留在副本里，没有放回。"
		}
		if r.CancelledQueued > 0 {
			s += fmt.Sprintf("排着的 %d 条消息也取消了。", r.CancelledQueued)
		}
		if len(r.Running) > 0 {
			s += "\n还在做：" + numbers(r.Running) + "。"
		}
		return s
	case scheduler.ReplyNothingToStop:
		s := "现在没有在跑的任务。"
		if n != 0 {
			s = fmt.Sprintf("#%d 现在没有在做。", n)
		}
		if len(r.Running) > 0 {
			s += "还在做：" + numbers(r.Running) + "。"
		}
		return s
	case scheduler.ReplyNoApproval:
		return fmt.Sprintf("#%d 现在没有等你确认的事。", n)
	case scheduler.ReplyAlreadyDecided:
		switch {
		case r.Decision == task.Approved:
			return fmt.Sprintf("#%d 的这个确认已经同意过了，这次回复不改变结果。", n)
		case r.Decision == task.Declined:
			return fmt.Sprintf("#%d 的这个确认已经没同意了，这次回复不改变结果。", n)
		case r.Source == task.SourceTimeout:
			return fmt.Sprintf("#%d 的这个确认 30 分钟没回，已经按不同意处理了。", n)
		case r.Source == task.SourceRestart:
			return fmt.Sprintf("#%d 的这个确认在后台重启时失效了，AI 需要时会重新问你。", n)
		}
		return fmt.Sprintf("#%d 的这个确认已经失效了。", n)
	case scheduler.ReplyMerge:
		return fmt.Sprintf("#%d 是 git 仓库里的事，不能在手机上放回。回到电脑后，在这个仓库的默认分支上运行：\n%s", n, r.MergeCommand)
	case scheduler.ReplyPutBackRefused:
		return refusal(refusals, r.Reason, n)
	case scheduler.ReplyUndoRefused:
		return refusal(undoRefusals, r.Reason, n)
	case scheduler.ReplyPutBackDone:
		return putBackDone(r, fb)
	case scheduler.ReplyUndoDone:
		return undoDone(r)
	case scheduler.ReplyPutBackFailed:
		if r.PutBack == nil || r.Reason == "error" {
			return fmt.Sprintf("#%d 的放回出错了，没完成。可以稍后再发「放回」试一次。", n)
		}
		s := fmt.Sprintf("#%d 的放回没完成，已恢复原样，可以重新放回。", n)
		if r.PutBack.Kind == task.RecordUndo {
			s = fmt.Sprintf("#%d 的撤回没完成，已恢复原样，可以再撤回一次。", n)
		}
		if len(r.PutBack.Unrestored) > 0 {
			s += "这些文件之后又被改过，保持现在的样子：" + names(r.PutBack.Unrestored) + "。"
		}
		return s
	case scheduler.ReplyNotNow:
		if !r.Changed {
			return fmt.Sprintf("#%d 现在没有等放回的改动。", n)
		}
		return "好，先不放。改动留在副本里，想放回时长按卡片回复「放回」" + fb("#%d 放回") + "。"
	case scheduler.ReplyChoiceStale:
		return "已经选过了，这次不改变结果。"
	case scheduler.ReplyNoChoice:
		return fmt.Sprintf("#%d 现在没有要你选的冲突。", n)
	case scheduler.ReplySessions:
		return r.Text
	case scheduler.ReplyUnavailable:
		switch r.Word {
		case "/list":
			return "这个版本还不能列出电脑上的会话。"
		case "/use":
			return "这个版本还不能接手电脑上的会话。"
		}
		return "这个版本还不能接着电脑上的会话做。"
	}
	return ""
}

func putBackDone(r scheduler.Reply, fb func(string) string) string {
	ws := "你的文件夹"
	if r.Workspace != nil && r.Workspace.Name != "" {
		ws = "「" + r.Workspace.Name + "」"
	}
	s := "好，已放回" + ws + "。"
	if o := r.PutBack; o != nil {
		if len(o.Written) > 0 {
			s = "好，已放回" + ws + "：" + names(o.Written) + "。"
		}
		if len(o.Kept) > 0 {
			s += "保留了你的版本：" + names(o.Kept) + "（AI 改的版本留在副本里）。"
		}
		if len(o.Held) > 0 {
			held := make([]string, 0, len(o.Held))
			for _, h := range o.Held {
				held = append(held, h.Path)
			}
			s += "没有放回：" + names(held) + "（符号链接、特殊文件或配置目录里的文件）。"
		}
	}
	return s + "\n想撤回，长按卡片回复「撤回」" + fb("#%d 撤回") + "。"
}

func undoDone(r scheduler.Reply) string {
	s := fmt.Sprintf("好，已撤回 #%d 上次的放回。", r.Number)
	if o := r.PutBack; o != nil {
		if len(o.Written) > 0 {
			s = fmt.Sprintf("好，已撤回 #%d 上次的放回：恢复了 %s。", r.Number, names(o.Written))
		}
		if len(o.Kept) > 0 {
			s += "保留了现在的版本：" + names(o.Kept) + "。"
		}
	}
	return s + "这些改动回到了副本里，想放回可以再放一次。"
}

// fallbackIf is the DingTalk "#n" text fallback, on DingTalk only.
func (d dialect) fallbackIf(ch im.ID, format string, n int64) string {
	if ch != DingTalk {
		return ""
	}
	return d.fallback(format, n)
}
