package card

import (
	"agentrelay/internal/appmode"
	"fmt"
	"path/filepath"
	"strings"

	"agentrelay/internal/attachments"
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
	how := "AI 直接在这个文件夹里改文件，改动马上生效，没有副本，也不能一键撤回。做完我把改了哪些文件发给你。"
	examples := []string{"把这周的会议记录整理成一页周报", "把「报价」里的几张表合成一张，按客户排序", "看看合同草稿里有没有前后矛盾的地方"}
	if kind == task.KindGit {
		how = "AI 直接在这个仓库当前的分支上改，可以提交到这个分支；推送和开 PR 会先问你。做完我把改了哪些文件、分支和测试结果发给你。"
		examples = []string{"修一下登录页的报错，跑一遍测试", "给 README 补上安装步骤", "看看这个函数为什么慢"}
	}
	return "绑定好了。" + where + "\n\n" + how + "\n\n可以这样说：\n· " + strings.Join(examples, "\n· ") +
		"\n\n发出后 1–2 秒内会出现卡片；没出现，说明 Mac 没开或没联网。想停下，发「停止」。"
}

// help is the reply to 帮助 and /help (R5.9, interaction-v4 scene M), with
// the commands requirements added; exec is the line's executor (R5.12),
// "AI" when unknown.
func help(ch im.ID, ws *task.WorkspaceInfo, exec task.Executor) string {
	who := "AI"
	if exec != "" {
		who = execName(string(exec))
	}
	first := "直接说要做什么就行。"
	git := false
	if ws != nil && ws.Name != "" {
		first = "直接说要做什么就行，我在「" + ws.Name + "」里干活。"
		git = ws.Kind == task.KindGit
	}
	lines := []string{first}
	if git {
		lines = append(lines, "· "+who+" 直接在当前分支上改，可以提交；推送和开 PR 会先问你")
	} else {
		lines = append(lines, "· "+who+" 直接改这个文件夹里的文件，改动马上生效")
	}
	lines = append(lines,
		"· 装软件、上传到网上、改文件夹以外的东西、丢掉没提交的改动，会先问你",
		"· 有事等你确认时，单独回「可以」「好的」就是同意，回「不要」「先不」就是不同意；句子中间带这些词不算",
		"· 发「停止」：停下最近一件",
		"· 长按卡片回复：接着改",
	)
	if ch == DingTalk {
		lines = append(lines, "· 长按回复不灵时，写上编号：「#12 内容」「同意 #12」「停止 #12」")
	}
	lines = append(lines,
		"· 发出后没出卡片：Mac 没开或没联网",
		"· /new：下一条消息开一个新任务；/new 内容：直接开",
		"· 换个助手做：发「/codex 内容」「/claude 内容」「/kiro 内容」开一个新任务，之后接着说的话还是它做；"+defaultWho(exec),
		"· /ws：看有哪些文件夹；/ws 编号：换一个文件夹",
		"· /status：看现在在做什么",
		"· /list：看电脑上最近的会话；/use 编号：在手机上接着做",
		"· /pause、/resume：暂停、恢复接单",
		"· /stop：停下这个聊天里所有在做和排队的事",
	)
	return strings.Join(lines, "\n")
}

// defaultWho ends the help's line on the AI tools: who does a message
// without a prefix.
func defaultWho(exec task.Executor) string {
	if exec == "" {
		return "不写就用现在的"
	}
	return "不写就是 " + execName(string(exec))
}

func kindName(kind string) string {
	if kind == task.KindGit {
		return "git 仓库"
	}
	return "普通文件夹"
}

// folderKinds is a workspace's folders and their kinds (R5.11): just the
// kind when its one folder has the workspace's name, else every folder's
// name with its kind.
func folderKinds(w task.WorkspaceInfo) string {
	if len(w.Folders) == 1 && filepath.Base(w.Folders[0].RealPath) == w.Name {
		return kindName(w.Kind)
	}
	parts := make([]string, 0, len(w.Folders))
	for _, f := range w.Folders {
		parts = append(parts, filepath.Base(f.RealPath)+"："+kindName(f.Kind))
	}
	if len(parts) == 0 {
		return kindName(w.Kind)
	}
	return strings.Join(parts, "、")
}

func workspaceList(list []task.WorkspaceInfo, current int64) string {
	var b strings.Builder
	for _, w := range list {
		fmt.Fprintf(&b, "\n%d. %s（%s）", w.ID, w.Name, folderKinds(w))
		if w.ID == current {
			b.WriteString(" ← 现在用的")
		}
	}
	return b.String()
}

// looseWords is the line of an approval card that names the replies
// read as a decision when the task waits for it (router.LooseDecision).
const looseWords = "直接回复「可以」「好的」「合并」「确认」也算同意，回复「不要」「取消」「先不」算不同意；话里还有别的要求，确认完会接着交给 AI。"

// usage answers a command word that locates nothing (R5.1): 同意 alone
// when the chat's current task waits for no confirmation.
func usage(ch im.ID, word string) string {
	switch word {
	case "同意", "不同意":
		if ch == Lark {
			return "当前任务没有在等你确认。要确认别的任务，点那张确认卡片上的按钮，或者长按它回复「" + word + "」，也可以发「" + word + " #编号」。"
		}
		return "当前任务没有在等你确认。要确认别的任务，长按那张确认卡片回复「" + word + "」，或者发「" + word + " #编号」。"
	case "#":
		return "要接着某个任务做，发「#编号 内容」，例如「#12 再加一段下周计划」。"
	case "/use":
		return "先发 /list，再 /use 列表里的编号。"
	case "/codex", "/claude", "/kiro":
		return "在 " + word + " 后面写上要做的事，例如「" + word + " 把首页标题改成中文」，就用 " + execName(strings.TrimPrefix(word, "/")) + " 开一个新任务。"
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

var roundStates = map[string]string{"accepted": "准备开始", "running": "执行中", "waiting_approval": "等你确认", "queued": "排队中"}

var lineStates = map[string]string{"active": "正常", "paused": "暂停", "draft": "还没配置好", "waiting_for_owner": "还没配置好",
	"verifying": "正在验证"}

// assistantOf is 「<executor> 的」 for the line's executor (R5.12),
// 「AI 助手的」 when it is unknown.
func assistantOf(exec task.Executor) string {
	if exec == "" {
		return "AI 助手的"
	}
	return execName(string(exec)) + " 的"
}

// statusName is the AI assistant of a /status line or task: a custom
// model's name (set by the scheduler), else the CLI's.
func statusName(exec task.Executor, name string) string {
	if exec == task.Custom {
		if name == "" {
			return scheduler.DeletedModel
		}
		return name
	}
	return execName(string(exec))
}

// pauseTextOf is pauseText for a line whose assistant may be a custom
// model: its reasons are said by the model's name (「DeepSeek 主力」的 API
// key 不对…).
func pauseTextOf(reason string, exec task.Executor, name string) string {
	if exec != task.Custom {
		return pauseText(reason, exec)
	}
	n := "「" + statusName(exec, name) + "」"
	switch reason {
	case task.PauseLoginExpired:
		return n + "的 API key 不对或已失效"
	case task.PauseConfigCheckFailed:
		return n + "没配完整或试跑没通过"
	case "":
		return "这条线路还没配置好"
	}
	return n + "现在用不了（" + reason + "）"
}

// pauseText is a line pause reason for /status and the paused-line reply;
// exec is the line's executor.
func pauseText(reason string, exec task.Executor) string {
	of := assistantOf(exec)
	switch reason {
	case task.PauseLoginExpired:
		return of + "登录过期了"
	case task.PauseVersionUnverified:
		return of + "版本太旧，需要更新"
	case task.PauseGuardSelfcheckFailed:
		return "安全检查（钩子自检）没通过"
	case task.PauseConfigCheckFailed:
		return of + "配置检查没通过"
	case task.PauseDependencyMissing:
		return "Mac 上找不到 " + of + "程序了"
	case "":
		return "这条线路还没配置好"
	}
	return "这条线路有问题（" + reason + "）"
}

// status is the /status text of a chat on channel ch: only ch's line
// (R5.12).
func status(st *task.Status, ch im.ID) string {
	if st == nil {
		return "现在查不到状态，稍后再试。"
	}
	var ls []string
	if st.Workspace.ID != 0 {
		ls = append(ls, "现在用的文件夹：「"+st.Workspace.Name+"」（"+folderKinds(st.Workspace)+"）")
	} else {
		ls = append(ls, "现在没有可用的文件夹。")
	}
	if st.CurrentTask != 0 {
		ls = append(ls, fmt.Sprintf("当前任务：#%d", st.CurrentTask))
	}
	if len(st.Tasks) == 0 {
		ls = append(ls, "没有在做或排队的事。")
	} else {
		var ts []string
		for _, t := range st.Tasks {
			s := fmt.Sprintf("#%d %s", t.Number, roundStates[t.State])
			if name := statusName(t.Executor, t.Name); name != "" {
				s = fmt.Sprintf("#%d（%s）%s", t.Number, name, roundStates[t.State])
			}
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
		if l.Channel != string(ch) {
			continue
		}
		s := lineStates[l.State]
		if s == "" {
			s = l.State
		}
		if l.State == "paused" {
			s += "（" + pauseTextOf(l.Reason, l.Executor, l.Name) + "）"
		}
		ls = append(ls, "线路："+channelName(l.Channel)+" · "+statusName(l.Executor, l.Name)+" "+s)
	}
	return strings.Join(ls, "\n")
}

// replyText is a text reply (design「卡片」文本回复), in the words of
// interaction-v4.html; the commands requirements added are worded from
// requirements.
func replyText(r scheduler.Reply) string {
	n := r.Number
	ch := r.Chat.Channel
	switch r.Kind {
	case scheduler.ReplyHelp:
		return help(ch, r.Workspace, r.Executor)
	case scheduler.ReplyUsage:
		return usage(ch, r.Word)
	case scheduler.ReplyNewNext:
		return "好，下一条消息开一个新任务。"
	case scheduler.ReplyWorkSiteWrite, scheduler.ReplyWorkSiteCode:
		return r.Text
	case scheduler.ReplyWorkspaces:
		if len(r.Workspaces) == 0 {
			who := "现在用的 AI 助手"
			if r.Executor != "" {
				who = execName(string(r.Executor)) + " "
			}
			return who + "还没有添加文件夹。回到电脑后" + appmode.Open() + "，在引导页添加一个。"
		}
		return "你添加的文件夹：" + workspaceList(r.Workspaces, r.Current) + "\n发「/ws 编号」换一个，下一条消息在那里开新任务。"
	case scheduler.ReplyWorkspaceSwitched:
		if r.Workspace == nil {
			return "好，换好了。下一条消息开一个新任务。"
		}
		if r.Changed {
			return "好，加上了「" + r.Workspace.Name + "」（" + folderKinds(*r.Workspace) + "）并换到这里。下一条消息在这里开新任务；正在做的任务照旧在原来的文件夹做完。"
		}
		return "好，换到「" + r.Workspace.Name + "」（" + folderKinds(*r.Workspace) + "）。下一条消息在这里开新任务；正在做的任务照旧在原来的文件夹做完。"
	case scheduler.ReplyWorkspaceUnknown:
		if r.Text == "" { // a /ws card's 切换 on a workspace no longer listed
			return "这个文件夹已经不在列表里了。现在的文件夹：" + workspaceList(r.Workspaces, r.Current)
		}
		if r.Reason != "" { // a project /ws looked for and could not add
			return r.Reason + "。现在的文件夹：" + workspaceList(r.Workspaces, r.Current)
		}
		return "没找到叫「" + r.Text + "」的文件夹，或者有重名。请用编号：" + workspaceList(r.Workspaces, r.Current)
	case scheduler.ReplyStatus:
		s := status(r.Status, ch)
		if t := strings.TrimSpace(strings.ReplaceAll(r.Text, "**", "")); t != "" {
			s += "\n" + t
		}
		return s
	case scheduler.ReplyIntakePaused:
		return "已暂停接单，发 /resume 恢复"
	case scheduler.ReplyPaused:
		if !r.Changed {
			return "已经是暂停接单了，发 /resume 恢复。"
		}
		return "好，暂停接单了。正在做和排队的事照常做完；停止、确认照常。发 /resume 恢复。"
	case scheduler.ReplyResumed:
		if !r.Changed {
			return "接单本来就开着。"
		}
		return "好，恢复接单了。"
	case scheduler.ReplyLinePaused:
		return pauseText(r.Reason, r.Executor) + "，还没恢复，这条也处理不了。回到电脑后" + appmode.Open() + "，按页面提示处理。"
	case scheduler.ReplyKindUnverified:
		name := execName(string(r.Executor))
		if name == "" {
			name = "AI 助手"
		}
		return name + " 还没通过试跑验证，这条先不做。回到电脑后" + appmode.Open() + "，在引导页试跑一次。"
	case scheduler.ReplyWorkspaceRemoved:
		return fmt.Sprintf("#%d 所在的文件夹已经从 AgentRelay 里移除了，不能再接着做。发「/new 内容」在现在的文件夹开一个新任务。", n)
	case scheduler.ReplyNoWorkspace:
		return "还没有可用的文件夹。回到电脑后" + appmode.Open() + "，在引导页添加一个。"
	case scheduler.ReplyNoWorkspaceFor:
		name := execName(string(r.Executor))
		if r.Text == "" {
			return name + " 还没有添加文件夹，这条先不做。回到电脑后" + appmode.Open() + "，给 " + name + " 添加一个文件夹。"
		}
		return name + " 还没有添加「" + r.Text + "」这个文件夹，这条先不做。回到电脑后" + appmode.Open() + "，给 " + name + " 也添加这个文件夹；或者不写前缀，用现在的 AI 助手做。"
	case scheduler.ReplyExecutorLogin:
		name := execName(string(r.Executor))
		return name + " 的登录过期了，这条先不做。回到电脑后在终端里重新登录 " + name + "，再发一次。"
	case scheduler.ReplyNotFound:
		if n == 0 {
			return "没找到你说的任务。发 /status 看看现在在做的任务。"
		}
		return fmt.Sprintf("这里没有 #%d。发 /status 看看现在在做的事。", n)
	case scheduler.ReplyStopped:
		s := fmt.Sprintf("好，#%d 已停下。已做的改动留在工作区，没有推送。", n)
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
	case scheduler.ReplyApprovalReminder:
		what := ""
		if t := oneLine(r.Text, 120); t != "" { // the approval summary, already redacted
			what = "：" + t
		}
		return fmt.Sprintf("#%d 还在等你确认%s。回上面那张确认卡片「同意」或「不同意」就行，也可以在电脑上的控制台里处理。不着急，不回不会当成不同意。", n, what)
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
	case scheduler.ReplySessions:
		if r.Sessions != nil {
			return r.Sessions.Text
		}
		return r.Text
	case scheduler.ReplyNotice:
		return r.Text
	case scheduler.ReplyProxyModel:
		switch {
		case r.Reason == "bad":
			return "「" + r.Word + "」不能在代理断了时临时用：不走代理时 Kiro 用不了 Claude 模型，也不能用 auto。可以选 grok、kimi、deepseek 这类模型。"
		case r.Word == "":
			return "好的，代理断了时不换模型，手机上的 Kiro 任务照常等代理恢复。"
		}
		return "好的，代理断了时，手机上的 Kiro 任务临时用 " + r.Word + "，不走代理。代理恢复后自动用回原来的模型。"
	case scheduler.ReplyContinue:
		return fmt.Sprintf("好，下一条消息接着 #%d 做。", n)
	case scheduler.ReplyFilesNotReceived:
		ls := make([]string, 0, len(r.Files)+1)
		ls = append(ls, fmt.Sprintf("#%d 有文件没收到：", n))
		for _, f := range r.Files {
			ls = append(ls, "· "+f.Name+"（"+attachments.ReasonText(f.Reason)+"）")
		}
		return strings.Join(ls, "\n")
	case scheduler.ReplyStopAll:
		if r.Count == 0 {
			return "没有在跑或排队的任务。"
		}
		return fmt.Sprintf("已中止 %d 个任务。已做的改动留在工作区，没有推送。", r.Count)
	case scheduler.ReplyFilesNotSent:
		ls := make([]string, 0, len(r.Files))
		for _, f := range r.Files {
			ls = append(ls, "- "+f.Name+"："+attachments.ReasonText(f.Reason))
		}
		return strings.Join(ls, "\n")
	case scheduler.ReplyWorkspaceMoved:
		if r.Workspace == nil {
			return "原来的文件夹已经从 AgentRelay 里移除了，现在没有可用的文件夹。回到电脑后" + appmode.Open() + "，在引导页添加一个。"
		}
		return "原来的文件夹已经从 AgentRelay 里移除了，现在换到「" + r.Workspace.Name + "」（" + folderKinds(*r.Workspace) + "），新任务在这里做。"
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
