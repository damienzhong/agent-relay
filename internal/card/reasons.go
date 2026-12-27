package card

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/executor"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/policy"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// errorTexts are the everyday reasons of the scheduler's and Codex's error
// codes; Kiro's come from kiro.Reason.
var errorTexts = map[string]string{
	scheduler.ErrExecutorMissing:  "这项任务用的 AI 助手没有配置",
	scheduler.ErrStartFailed:      "AI 助手没能启动",
	scheduler.ErrKindUnsupported:  "这个文件夹的类型不对",
	scheduler.ErrWorkspaceMissing: "这项任务的文件夹不在了，可能被移动或删除",
	codexapp.CodeResume:           "原会话没法接上",
	codexapp.CodeProtocol:         "Codex 的回应不对",
	codexapp.CodeExited:           "Codex 中途退出了",
	codexapp.CodeUsageLimit:       "Codex 的用量到上限了",
	codexapp.CodeTurnFailed:       "Codex 这一轮失败了",
	codexapp.CodeTurnInterrupted:  "Codex 自己中断了这一轮",
}

// errorText is the reason of an error code, "" for unknown codes.
func errorText(code string) string {
	if t := kiro.Reason(code); t != "" {
		return t
	}
	return errorTexts[code]
}

// notDoneReason is the one-sentence reason of a round not done (R5.8).
func notDoneReason(reason, code string) string {
	switch reason {
	case task.ReasonCancelled:
		return "已中止。"
	case task.ReasonTimedOut:
		return "30 分钟没有任何输出，或者超过 6 小时，已结束。"
	case task.ReasonInterrupted:
		return "后台重启了两次，这一轮没能做完。"
	case task.ReasonInvalidConfig:
		return "线路配置变了，这条没有做。"
	}
	if t := errorText(code); t != "" {
		return t + "。"
	}
	if code != "" {
		return "执行出错了（" + code + "）。"
	}
	return "执行出错了。"
}

// ownerReason is what the owner has to fix on the computer (R4.3), from a
// line pause code or the executor's error code.
func ownerReason(reason, code, exec string) string {
	name := execName(exec)
	if name == "" {
		name = "AI 助手"
	}
	switch reason {
	case task.PauseLoginExpired:
		return "Mac 上 " + name + " 的登录过期了"
	case task.PauseVersionUnverified:
		return "Mac 上 " + name + " 的版本变了，还没经过验证"
	case task.PauseGuardSelfcheckFailed:
		return name + " 的安全检查（钩子自检）没通过"
	case task.PauseConfigCheckFailed:
		return name + " 的配置检查没通过"
	case task.PauseDependencyMissing:
		return "Mac 上找不到 " + name + " 了"
	}
	if t := errorText(code); t != "" {
		return t
	}
	return name + " 现在用不了"
}

// ownerAction is what to do after double-clicking AgentRelay.
func ownerAction(reason string) string {
	if reason == task.PauseLoginExpired || reason == string(executor.LoginExpired) {
		return "按页面提示重新登录"
	}
	return "按页面提示处理"
}

// isolation is the note of a missing dependency (R10.3).
const isolation = "程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过。"

// noteTexts are the card notes the scheduler sends (scheduler.Note*).
var noteTexts = map[string]string{
	scheduler.NoteResumeLost:     "原会话无法恢复，已重新开始。",
	scheduler.NotePushUnknown:    "推送结果不明，回到电脑看一下。",
	scheduler.NoteRequeued:       "后台停止了，重启后接着做。",
	scheduler.NoteWaitingSlot:    "同时在做的事已经到了上限，前面有一件做完就开始。",
	scheduler.NoteReplyAgain:     "",
	scheduler.NoteHelperFallback: "辅助任务模型不可用，已改用默认模型来判断用哪一档。",
}

// noteTextAt is noteText with the offline note (scheduler.
// NoteOfflinePrefix), whose times are said in loc.
func noteTextAt(n string, loc *time.Location) string {
	if span, ok := strings.CutPrefix(n, scheduler.NoteOfflinePrefix); ok {
		a, b, _ := strings.Cut(span, "-")
		from, err1 := strconv.ParseInt(a, 10, 64)
		to, err2 := strconv.ParseInt(b, 10, 64)
		if err1 != nil || err2 != nil || to < from {
			return ""
		}
		return offlineText(time.UnixMilli(from).In(loc), time.UnixMilli(to).In(loc))
	}
	return noteText(n)
}

// offlineText says an offline gap: 「这台 Mac 06:53 → 07:25 离线了约 32
// 分钟（睡眠或后台停过），这段时间发的消息可能没收到，没回的话重发一次。」
func offlineText(from, to time.Time) string {
	layout := "15:04"
	if from.Format("2006-01-02") != to.Format("2006-01-02") {
		layout = "01-02 15:04"
	}
	span := from.Format(layout) + " → " + to.Format(layout)
	return fmt.Sprintf("这台 Mac %s 离线了约 %s（睡眠或后台停过），这段时间发的消息可能没收到，没回复的话重发一次。", span, gapText(to.Sub(from)))
}

// gapText says d in minutes, hours and days (ops.Duration).
func gapText(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%d 分钟", m)
	case m < 24*60:
		if m%60 == 0 {
			return fmt.Sprintf("%d 小时", m/60)
		}
		return fmt.Sprintf("%d 小时 %d 分钟", m/60, m%60)
	}
	if h := m % (24 * 60) / 60; h != 0 {
		return fmt.Sprintf("%d 天 %d 小时", m/(24*60), h)
	}
	return fmt.Sprintf("%d 天", m/(24*60))
}

// noteText is a round note in words; the handoff notes carry the context
// usage after their colon.
func noteText(n string) string {
	for _, h := range []struct{ prefix, text string }{
		{scheduler.NoteHandoffPrefix, "上下文到了 %s%%，先让原会话写交接说明，再换到新会话接着做。"},
		{scheduler.NoteHandoffDonePrefix, "上下文到了 %s%%，已换到新会话接着做；原会话还在会话列表里。"},
		{scheduler.NoteHandoffFailedPrefix, "上下文到了 %s%%，交接没成功，仍在原会话里做。"},
	} {
		if pct, ok := strings.CutPrefix(n, h.prefix); ok && pct != "" && len(pct) <= 3 && strings.Trim(pct, "0123456789") == "" {
			return fmt.Sprintf(h.text, pct)
		}
	}
	return noteTexts[n]
}

// ruleTexts are an ask-first rule's impact and why it asks (R5.5: 影响多大、
// 命中哪条规则), in everyday words.
var ruleTexts = map[string][2]string{
	policy.RulePush:      {"分支会推到远端仓库，别人能看到", "推送和开 PR 要先问你"},
	policy.RuleUpload:    {"文件会离开这台 Mac", "上传到网上要先问你"},
	policy.RuleDeploy:    {"会改到服务器、集群或线上环境", "发布、部署、连服务器要先问你"},
	policy.RuleDataWrite: {"会改数据库里的数据", "写数据要先问你"},
	policy.RuleDiscard:   {"会丢掉还没提交的改动、改写提交历史或切换分支，你和这个文件夹里的其他任务都会受影响", "丢弃改动、改写历史、切换分支要先问你"},
	policy.RuleDelete:    {"会删掉分支或这个文件夹以外的数据", "删分支和文件夹以外的东西要先问你"},
	// No 直接做 switch or per-folder permission covers these three.
	policy.RuleDeleteAncestor: {"会删掉这个文件夹本身或包含它的上级文件夹；删上级文件夹时，旁边的项目也会一起删掉", "删工作区或它的上级文件夹要先问你"},
	policy.RuleDiscardOther:   {"会丢掉另一个仓库里还没提交的改动、改写它的历史或切换它的分支", "丢弃别的仓库的改动要先问你"},
	policy.RuleDeleteTmp:      {"会删掉 /tmp 本身或它里面的所有东西；/tmp 是整台 Mac 共用的，别的程序放在那里的文件也会一起删掉", "删整个 /tmp 要先问你"},
	policy.RuleDependency:     {"会从网上下载并装上新的软件组件", "安装新的软件组件要先问你"},
	policy.RuleOutsideWrite:   {"会改到这个文件夹以外的文件", "改这个文件夹以外的东西要先问你"},
	policy.RuleUndecidable:    {"看不出这一步具体会做什么", "看不出影响的动作要先问你"},
	policy.RulePrivilege:      {"会用管理员权限运行", "用管理员权限要先问你"},
	// Asked about instead of refused when the AI runs like in the IDE
	// (「和 IDE 一样」, policy Env.Loose).
	policy.RuleCredential:    {"会读写密码、密钥或登录信息", "碰密码和密钥要先问你"},
	policy.RuleAgentRelay:    {"会改到 AgentRelay 自己的设置、数据或规则", "改 AgentRelay 自己要先问你"},
	policy.RuleSandboxBypass: {"会在任务里再开一个 AI 助手，它做的事 AgentRelay 管不到", "跳过确认的动作要先问你"},
	policy.RulePushDefault:   {"会推到默认分支（例如 main）、强推或合并，别人马上能看到", "推送和合并要先问你"},
	policy.RulePushTarget:    {"会推到一个网址或本机路径，而不是仓库里配好的远端", "推送要先问你"},
	policy.RulePushPlain:     {"会在这个文件夹以外的仓库里推送", "推送要先问你"},
	// A work site write (internal/wt): the request is the card itself.
	task.RuleWorkSiteWrite: {"会改动这个站点上的数据或状态（例如触发任务、改配置、删记录）", "工作站点的写操作要先问你；上面是 AgentRelay 按真实请求列出来的，不是 AI 的转述"},
}

// ruleImpact is the 影响 row of an approval card.
func ruleImpact(rule string) string {
	if t, ok := ruleTexts[rule]; ok {
		return t[0]
	}
	return "可能影响到这个文件夹以外的东西"
}

// testLine is a git card's test result: the last test command's exit code,
// or 看不出 when the command line's exit code is not the test's.
func testLine(t *testView) string {
	switch {
	case t.ExitCode == executor.ExitUnknown:
		return t.Command + "：看不出结果"
	case t.ExitCode == 0:
		return t.Command + " 通过"
	}
	return fmt.Sprintf("%s 没通过（退出码 %d）", t.Command, t.ExitCode)
}

// proxyLine is a push or PR AgentRelay made in the round (R5.13): a
// sentence and, for a PR, the link to open with its label.
func proxyLine(p proxyView) (text, label, url string) {
	target := p.Branch
	if p.Remote != "" {
		target = p.Remote + " 的 " + p.Branch
	}
	link := strings.HasPrefix(p.Result, "https://")
	switch {
	case p.Kind == "push" && p.State == task.ProxySucceeded:
		return "已代为推送到 " + target, "", ""
	case p.Kind == "pr" && p.State == task.ProxySucceeded && link && strings.Contains(p.Result, "/compare/"):
		return "分支已推送，PR 还没开", "在网页上开 PR", p.Result
	case p.Kind == "pr" && p.State == task.ProxySucceeded && link:
		return "已开 PR", "查看 PR", p.Result
	case p.Kind == "pr" && p.State == task.ProxySucceeded:
		return "分支已推送，PR 请到网页上开", "", ""
	case p.State == task.ProxyUnknown:
		return "推送结果不明，回到电脑看一下", "", ""
	case p.State == task.ProxyRunning:
		return "正在代为推送", "", ""
	case p.Kind == "pr":
		return "开 PR 没成功（" + p.Result + "）", "", ""
	}
	return "推送没成功（" + p.Result + "）", "", ""
}

// ruleWhy is the 原因 row of an approval card.
func ruleWhy(rule string) string {
	if t, ok := ruleTexts[rule]; ok {
		return t[1]
	}
	return policy.RuleTitle(rule) + "，要先问你"
}

// impactOf is the 影响 row of an approval: the rule's, except for
// AgentRelay itself, where running one of its programs (its command line,
// a copy just built) and touching its data or app are told apart.
func impactOf(rule, summary string) string {
	if rule != policy.RuleAgentRelay {
		return ruleImpact(rule)
	}
	c, ok := strings.CutPrefix(summary, scheduler.SummaryCommand)
	if !ok {
		return ruleImpact(rule)
	}
	if strings.Contains(c, "Application Support/AgentRelay") || strings.Contains(c, "AgentRelay.app") ||
		strings.Contains(c, "LaunchAgents/com.agentrelay") {
		return "会碰到 AgentRelay 的数据目录或应用本身（设置、记录、规则都在那里）"
	}
	return "会运行一个 AgentRelay 程序（它的命令行，或者一份刚编译出来的），命令里没有直接写 AgentRelay 的数据目录和应用；有没有 --data-dir、用的是哪个，看上面的命令"
}

// splitCommand puts a long command on several lines at its && || ; and |
// (shown only: the approval's summary stays the command as it is), so the
// card shows it without scrolling sideways.
func splitCommand(c string) string {
	if len([]rune(c)) <= 60 {
		return c
	}
	var b strings.Builder
	quote := rune(0)
	rs := []rune(c)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' && i+3 < len(rs) && (string(rs[i+1:i+3]) == "&&" || string(rs[i+1:i+3]) == "||") && rs[i+3] == ' ':
			b.WriteString(" " + string(rs[i+1:i+3]) + "\n")
			i += 3
			continue
		case (r == ';' || r == '|') && i+1 < len(rs) && rs[i+1] == ' ' && (i == 0 || rs[i-1] != '|'):
			b.WriteString(string(r) + "\n")
			i++
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// customReason is why a custom model's round failed, by the model's name
// (第 6 版: 出错提示也按名字说), with what to do next.
func customReason(code, name string) string {
	n := "「" + name + "」"
	switch code {
	case "custom_no_model":
		return "这个 AI 助手已经删掉了。在控制台给这条线路换一个 AI 助手。"
	case "custom_incomplete":
		return n + "还没配完整：没填接口地址或 API key。回到电脑前，在控制台「连接」里点它的「去配置」。"
	case "custom_tool_limit":
		return n + "这一轮已经用了 200 次工具还没做完，先停下了。看看做到哪了，再发一句让它接着做。"
	case "custom_session":
		return n + "的对话记录读不出来。发「/new」开个新会话再说一次。"
	}
	e := &custommodel.Error{Kind: custommodel.Kind(strings.TrimPrefix(code, "custom_"))}
	return e.Message(name)
}

// customOwnerReason is ownerReason for a custom model, in a few words
// before 「，这一轮没能做。」.
func customOwnerReason(reason, code, name string) string {
	n := "「" + name + "」"
	switch {
	case code == "custom_incomplete" || reason == task.PauseConfigCheckFailed:
		return n + "还没配完整：没填接口地址或 API key"
	case code == "custom_key" || reason == task.PauseLoginExpired:
		return n + "的 API key 不对或已失效"
	}
	return n + "现在用不了"
}
