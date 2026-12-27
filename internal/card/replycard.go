package card

import (
	"fmt"
	"strconv"
	"strings"

	"agentrelay/internal/card/lark"
	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// Status hints of command reply cards (lark.templates): the header's
// color by the outcome, as the old bridge colored them.
const (
	replyInfo  = "info"  // blue: an answer
	replyOK    = "ok"    // green: done as asked
	replyWarn  = "warn"  // orange: something to sort out
	replyError = "error" // red: refused, nothing found
	replyQuiet = "quiet" // grey: nothing happened
)

// replyTitles are the card titles and colors of the replies drawn as the
// text of replyText under a header.
var replyTitles = map[scheduler.ReplyKind][2]string{
	scheduler.ReplyUsage:             {"用法", replyWarn},
	scheduler.ReplyNewNext:           {"新任务", replyInfo},
	scheduler.ReplyWorkSiteWrite:     {"工作站点写操作", replyInfo},
	scheduler.ReplyWorkSiteCode:      {"工作站点验证码", replyInfo},
	scheduler.ReplyWorkspaceSwitched: {"已换文件夹", replyOK},
	scheduler.ReplyIntakePaused:      {"已暂停接单", replyQuiet},
	scheduler.ReplyLinePaused:        {"线路暂停了", replyWarn},
	scheduler.ReplyKindUnverified:    {"还没试跑验证", replyWarn},
	scheduler.ReplyWorkspaceRemoved:  {"文件夹已移除", replyError},
	scheduler.ReplyNoWorkspace:       {"还没有文件夹", replyWarn},
	scheduler.ReplyNoWorkspaceFor:    {"这个文件夹还没加", replyWarn},
	scheduler.ReplyExecutorLogin:     {"要重新登录", replyWarn},
	scheduler.ReplyNotFound:          {"没找到", replyError},
	scheduler.ReplyStopped:           {"已停下", replyQuiet},
	scheduler.ReplyStopAll:           {"中止", replyQuiet},
	scheduler.ReplyNothingToStop:     {"没有在做的事", replyQuiet},
	scheduler.ReplyNoApproval:        {"没有要确认的事", replyQuiet},
	scheduler.ReplyAlreadyDecided:    {"已经处理过了", replyQuiet},
	scheduler.ReplyUnavailable:       {"还不能用", replyQuiet},
	scheduler.ReplyFilesNotReceived:  {"有文件没收到", replyWarn},
	scheduler.ReplyFilesNotSent:      {"附件没发出去", replyError},
	scheduler.ReplyWorkspaceMoved:    {"换了文件夹", replyWarn},
	scheduler.ReplyContinue:          {"接着这个任务", replyOK},
	scheduler.ReplyProxyModel:        {"代理断了时用的模型", replyOK},
}

// noticeTitles are the titles and colors of the status notices (design
// 「运行状态通知」), by Reply.Word.
var noticeTitles = map[string][2]string{
	scheduler.NoticeMissing:           {"依赖程序不见了", replyError},
	scheduler.NoticeRestored:          {"依赖已恢复", replyOK},
	scheduler.NoticeDaily:             {"每日状态", replyInfo},
	scheduler.NoticeDailyMissing:      {"每日状态", replyError},
	scheduler.NoticeStarted:           {"已上线", replyOK},
	scheduler.NoticeTest:              {"测试消息", replyOK},
	scheduler.NoticeSetting:           {"设置改了", replyWarn},
	scheduler.NoticeProxyDown:         {"代理断了", replyError},
	scheduler.NoticeProxyBack:         {"代理恢复了", replyOK},
	scheduler.NoticeWorkSiteLogin:     {"工作站点要重新登录", replyWarn},
	scheduler.NoticeWorkSiteCode:      {"工作站点要验证码", replyWarn},
	scheduler.NoticeWorkSiteWrite:     {"AI 想在工作站点上做写操作", replyWarn},
	scheduler.NoticeWorkSiteWriteProd: {"AI 想在生产环境的工作站点上做写操作", replyError},
	scheduler.NoticeWorkSiteWriteDone: {"工作站点写操作", replyInfo},
	scheduler.NoticeTeam:              {"AI 团队", replyInfo},
	scheduler.NoticeTeamProgress:      {"AI 团队", replyInfo},
	scheduler.NoticeMorning:           {"早报", replyInfo},
	scheduler.NoticeQuota:             {"额度快用完了", replyWarn},
	scheduler.NoticeTeamResult:        {"AI 团队", replyOK},
	scheduler.NoticeTeamReply:         {"AI 团队", replyInfo},
	scheduler.NoticeTeamChange:        {"需求变了，计划要重排", replyInfo},
	scheduler.NoticeTeamMember:        {"成员的会话", replyInfo},
	scheduler.NoticeTeamMembers:       {"团队成员", replyInfo},
	scheduler.NoticeTeamButler:        {"管家", replyInfo},
	scheduler.NoticeTeamCheck:         {"长期团队", replyInfo},
	scheduler.NoticeTeamRetro:         {"复盘", replyOK},
	scheduler.NoticeConfig:            {"配置改动", replyInfo},
	scheduler.NoticeDelegate:          {"交给它定的事", replyOK},
	scheduler.NoticeMember:            {"分工提议", replyWarn},
	scheduler.NoticeEvoPlan:           {"下一代要改的", replyInfo},
	scheduler.NoticeEvoUpgrade:        {"下一代可以升级了", replyWarn},
	scheduler.NoticeEvoEvent:          {"进化", replyOK},
	scheduler.NoticeEvoPilot:          {"试用", replyInfo},
	scheduler.NoticeTeamSupplement:    {"安排补验", replyWarn},
	scheduler.NoticeTeamDesign:        {"请审核设计稿", replyInfo},
	scheduler.NoticeTeamProduct:       {"请体验成品", replyInfo},
	scheduler.NoticeTeamResend:        {"附件没有送达", replyWarn},
	scheduler.NoticeTeamAssess:        {"AI 团队 · 测试结果", replyInfo},
	scheduler.NoticeTeamRelease:       {"AI 团队 · 发布", replyInfo},
}

// replyCard is the Lark card of a command reply (design「卡片」指令回复),
// in the old bridge's layout: a colored header, one item per line with
// bold labels, notes in small grey and hints in the footer; /list and /ws
// items one row each with a button. screen screens a plain text for
// credentials; the card's text is screened before it is escaped. ok is
// false for a reply that is not drawn as a card.
func replyCard(r scheduler.Reply, screen func(string) string) (im.Card, bool) {
	e := func(s string) string { return lark.Escape(screen(s)) }
	switch r.Kind {
	case scheduler.ReplyStatus:
		if r.Status == nil {
			break
		}
		c := statusCard(r.Status, r.Chat.Channel, e)
		if t := strings.TrimSpace(r.Text); t != "" {
			c.Body += "\n" + noticeBody(t, e)
		}
		return c, true
	case scheduler.ReplySessions:
		if r.Sessions != nil && len(r.Sessions.Items) > 0 {
			return sessionsCard(r.Sessions, e, screen), true
		}
		if r.Sessions == nil { // the reply to /use
			return textCard("接着用这个会话", replyInfo, replyText(r), e), true
		}
		return textCard("会话列表", replyInfo, replyText(r), e), true
	case scheduler.ReplyUsage:
		if r.Word == "/use" { // kiro-bridge: 编号不对, red
			return textCard("编号不对", replyError, "先发 /list，再 /use 列表里的编号。", e), true
		}
	case scheduler.ReplyUnknown:
		c := helpCard(replyText(scheduler.Reply{Kind: scheduler.ReplyHelp, Chat: r.Chat}), e)
		c.Title, c.Status = "不认识的命令", replyError
		return c, true
	case scheduler.ReplyWorkspaces:
		if len(r.Workspaces) == 0 {
			return textCard("工作区", replyWarn, replyText(r), e), true
		}
		return im.Card{Title: "工作区", Status: replyInfo, Rows: workspaceRows(r.Workspaces, r.Current, e),
			Footer: "也可以发 /ws 编号 或 /ws 名字；换过去之后，下一条消息在那里开新任务"}, true
	case scheduler.ReplyWorkspaceUnknown:
		head := "没找到叫「" + e(r.Text) + "」的文件夹，或者有重名。点下面的「切换」，或者发 /ws 编号。"
		if r.Text == "" {
			head = "这个文件夹已经不在列表里了。现在的文件夹："
		} else if r.Reason != "" {
			head = e(r.Reason) + "。也可以点下面的「切换」。"
		}
		return im.Card{Title: "没找到这个文件夹", Status: replyError, Body: head, Rows: workspaceRows(r.Workspaces, r.Current, e)}, true
	case scheduler.ReplyHelp:
		return helpCard(replyText(r), e), true
	case scheduler.ReplyPaused:
		return textCard("暂停接单", replyWarn, replyText(r), e), true
	case scheduler.ReplyResumed:
		return textCard("恢复接单", replyOK, replyText(r), e), true
	case scheduler.ReplyNotice:
		t, ok := noticeTitles[r.Word]
		if !ok {
			t = [2]string{"AgentRelay", replyInfo}
		}
		c := im.Card{Title: t[0], Status: t[1], Body: noticeBody(replyText(r), e)}
		switch r.Word {
		case scheduler.NoticeProxyDown:
			c.Buttons = fallbackButtons(r.Choices, r.Reason)
		case scheduler.NoticeTeamProgress, scheduler.NoticeTeam:
			// 看进度、暂停、先做这个 on a step's progress (需求 70): local, no AI.
			if id := teamOf(r); id > 0 {
				w := func(text, word string, primary bool) im.Button {
					return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: strconv.FormatInt(id, 10), Option: "w-" + word}}
				}
				c.Buttons = []im.Button{w("看进度", "progress", true), w("进会话看", "watch", false), w("暂停", "pause", false), w("先做这个", "first", false)}
			}
		case scheduler.NoticeTeamMember:
			// A member's session (⑲～㉑): read only; a reply quoting it is
			// 插一句话.
			if r.Reason != "" {
				c.Title = r.Reason
			}
			id := strconv.FormatInt(r.Number, 10)
			b := func(text, option string, primary bool) im.Button {
				return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: option}}
			}
			if strings.HasSuffix(r.Reason, "读到了你插的话") {
				c.Status = replyOK
				c.Buttons = []im.Button{b("进会话看", "m-watch", false), b("好", "m-ok", false)}
			} else {
				c.Buttons = []im.Button{b("刷新", "m-watch", false), b("看全文", "m-full", false)}
			}
		case scheduler.NoticeTeamChange:
			// 中途改需求 (⑪): the three answers, local (no AI).
			c.Title = "需求变了，计划要重排"
			c.Body = noticeBody(strings.TrimPrefix(replyText(r), "需求变了，计划要重排。\n"), e)
			if id := r.Number; id > 0 {
				w := func(text, word string, primary bool) im.Button {
					return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: strconv.FormatInt(id, 10), Option: "w-" + word}}
				}
				c.Buttons = []im.Button{w("按新计划做", "replan", true), w("先不加", "drop", false), w("做完这个再加", "later", false)}
			}
		case scheduler.NoticeTeamButler:
			// 团队管家 (16a-phone): a recommendation (就这么办 · 回电脑配), an
			// ask (its options), an answer (no buttons). Local taps.
			if r.Reason != "" {
				c.Title = r.Reason
			}
			id := strconv.FormatInt(r.Number, 10)
			b := func(text, option string, primary bool) im.Button {
				return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: option}}
			}
			switch r.Count {
			case scheduler.ButlerRec:
				ok := "就这么办"
				if len(r.Choices) > 0 && r.Choices[0] != "" {
					ok = r.Choices[0]
				}
				c.Buttons = []im.Button{b(ok, "br-ok", true), b("回电脑配", "br-pc", false)}
			case scheduler.ButlerSaid:
				if r.Number > 0 { // 管家直接答 (17a ⑩)
					c.Buttons = []im.Button{b("在电脑上看表", "br-look", false)}
				}
			case scheduler.ButlerAsk:
				c.Status = replyWarn
				for i, ch := range r.Choices {
					if i > 3 {
						break
					}
					c.Buttons = append(c.Buttons, b(ch, "bn-"+strconv.Itoa(i), i == 0))
				}
			}
		case scheduler.NoticeTeamMembers:
			// 看看谁 (㉒): a button per member.
			if r.Reason != "" {
				c.Title = r.Reason
			}
			for i, ch := range r.Choices {
				id, name, ok := strings.Cut(ch, ":")
				if !ok || i >= 6 {
					continue
				}
				c.Buttons = append(c.Buttons, im.Button{Text: "进 " + name, Primary: i == 0, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: "m-watch"}})
			}
		case scheduler.NoticeTeamCheck:
			// 长期团队的汇报 (⑯⑱): 交给研发 and 先不管, local, no AI.
			if r.Reason != "" {
				c.Title = r.Reason
			}
			id := strconv.FormatInt(r.Number, 10)
			b := func(text, option string, primary bool) im.Button {
				return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: option}}
			}
			switch {
			case r.Count&scheduler.TeamCheckDecided != 0:
			case r.Count&scheduler.TeamCheckOver != 0:
				c.Status = replyWarn
				c.Buttons = []im.Button{b("交给研发", "chk-dev", true), b("先不管", "chk-skip", false)}
			case r.Count&scheduler.TeamCheckAdvice != 0:
				c.Buttons = []im.Button{b("交给研发排", "chk-dev", false), b("知道了", "chk-skip", false)}
			}
			// 证据 ▾ (⑯): where each number was read, on every report.
			c.Buttons = append(c.Buttons, b("证据 ▾", "chk-ev", false))
		case scheduler.NoticeConfig:
			// 写回项目文件 (㉓～㉖): approve or not, redo, undo.
			if r.Reason != "" {
				c.Title = r.Reason
			}
			id := strconv.FormatInt(r.Number, 10)
			b := func(text, option string, primary bool) im.Button {
				return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: option}}
			}
			switch r.Count {
			case scheduler.ConfigWaiting:
				c.Status = replyWarn
				c.Buttons = []im.Button{b("批准合进 main", "cfg-ok", true), b("不要", "cfg-no", false)}
			case scheduler.ConfigFailed:
				c.Status = replyError
				c.Buttons = []im.Button{b("按最新 main 重做", "cfg-redo", true)}
			case scheduler.ConfigUndo:
				c.Status = replyOK
				c.Buttons = []im.Button{b("撤回", "cfg-undo", false)}
			default:
				c.Status = replyOK
			}
		case scheduler.NoticeEvoPlan, scheduler.NoticeEvoUpgrade, scheduler.NoticeEvoEvent, scheduler.NoticeEvoPilot:
			// 进化 (㉞～㊱).
			if r.Reason != "" {
				c.Title = r.Reason
			}
			id := strconv.FormatInt(r.Number, 10)
			b := func(text, option string, primary bool) im.Button {
				return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: option}}
			}
			switch {
			case r.Word == scheduler.NoticeEvoPlan && r.Count == 1:
				c.Buttons = []im.Button{b("都交给研发", "evo-all", true), b("回电脑挑", "evo-pick", false)}
			case r.Word == scheduler.NoticeEvoUpgrade && r.Count == 1:
				// ㊲ 评测有退步: not asked to upgrade.
				c.Status = replyError
				c.Buttons = []im.Button{b("交给研发修", "evo-fix", true), b("回电脑看", "evo-look", false)}
			case r.Word == scheduler.NoticeEvoUpgrade && r.Count == 2:
				c.Status = replyError
			case r.Word == scheduler.NoticeEvoUpgrade:
				c.Buttons = []im.Button{b("升级", "evo-up", true), b("先不升", "evo-later", false)}
			case r.Word == scheduler.NoticeEvoPilot && r.Count == 1:
				// ㊳ 开始试用.
				c.Buttons = []im.Button{b("停止试用", "evo-pstop", false)}
			case r.Word == scheduler.NoticeEvoPilot && r.Count == 2:
				// ㊴ 可以全部换.
				c.Status = replyWarn
				c.Buttons = []im.Button{b("全部换", "evo-switch", true), b("再试一天", "evo-again", false)}
			case r.Word == scheduler.NoticeEvoPilot && r.Count == 3:
				// ㊵ 试用停了.
				c.Status = replyError
				c.Buttons = []im.Button{b("交给研发修", "evo-pfix", true), b("知道了", "evo-look", false)}
			case r.Word == scheduler.NoticeEvoEvent && r.Count == 2:
				c.Status = replyError
			case r.Word == scheduler.NoticeEvoEvent && r.Count == 3:
				c.Status = replyWarn
			}
		case scheduler.NoticeMember:
			// 分工提议 (㉛): 换 or 不换.
			if r.Reason != "" {
				c.Title = r.Reason
			}
			if to := map[int]string{1: "Kiro", 2: "Codex", 3: "Claude Code"}[r.Count]; to != "" {
				id := strconv.FormatInt(r.Number, 10)
				c.Buttons = []im.Button{
					{Text: "换成 " + to, Primary: true, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: "mem-ok"}},
					{Text: "不换", Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: "mem-no"}},
				}
			}
		case scheduler.NoticeDelegate:
			// 交给它定的事 (㉗㉘): 改选 or 收回 a decision made; a proposal.
			if r.Reason != "" {
				c.Title = r.Reason
			}
			id := strconv.FormatInt(r.Number, 10)
			b := func(text, option string, primary bool) im.Button {
				return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: option}}
			}
			switch r.Count % 10 {
			case scheduler.DelegateProposal:
				c.Status = replyWarn
				c.Buttons = []im.Button{b("交给它定", "dlg-ok", true), b("还是问我", "dlg-no", false)}
			case scheduler.DelegateUse:
				n, chosen := r.Count/10%10, r.Count/100
				for i := 0; i < n && i < 4; i++ {
					if i != chosen {
						c.Buttons = append(c.Buttons, b("改选 "+string(rune('A'+i)), "dlg-re-0-"+strconv.Itoa(i), false))
					}
				}
				c.Buttons = append(c.Buttons, b("收回", "dlg-back", false))
			case scheduler.DelegateMulti:
				c.Buttons = []im.Button{b("收回", "dlg-back", false)}
			}
		case scheduler.NoticeTeamRetro:
			// 复盘 (⑮): the proposals, all at once; one by one on the computer.
			if r.Reason != "" {
				c.Title = r.Reason
			}
			if r.Count > 0 {
				id := strconv.FormatInt(r.Number, 10)
				c.Buttons = []im.Button{
					{Text: "全部采纳", Primary: true, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: "retro-ok"}},
					{Text: "都不要", Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: "retro-no"}},
				}
			}
		case scheduler.NoticeTeamResult, scheduler.NoticeTeamReply, scheduler.NoticeTeamSupplement:
			if r.Reason != "" {
				c.Title = r.Reason
			}
			if r.Word == scheduler.NoticeTeamSupplement {
				c.Title = "安排补验 · " + c.Title
			}
			id := strconv.FormatInt(r.Number, 10)
			team := func(text, option string, primary bool) im.Button {
				return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: option}}
			}
			switch {
			case r.Word == scheduler.NoticeTeamResult:
				// Green only for a clean pass; orange for an open point,
				// red for 退回 or a failed check.
				c.Status = replyOK
				switch {
				case r.Count&scheduler.TeamProblem != 0:
					c.Status = replyError
				case r.Count&(scheduler.TeamGaps|scheduler.TeamCaution) != 0:
					c.Status = replyWarn
				}
				c.Buttons = []im.Button{team("查看证据", im.OptionEvidence, false)}
				if r.Count&scheduler.TeamGaps != 0 {
					c.Buttons = append(c.Buttons, team("安排补验", im.OptionSupplement, true))
				}
				// The body says to tap the buttons; drawn without them
				// (DingTalk's fallback) it is the notice's own text, which
				// names only what can be done on the computer.
				if r.ButtonText != "" {
					c.Body, c.Plain = noticeBody(r.ButtonText, e), c.Body
				}
			case r.Word == scheduler.NoticeTeamSupplement:
				c.Buttons = []im.Button{team("查看样例与验证步骤", im.OptionSteps, true), team("稍后处理", im.OptionLater, false)}
			}
		case scheduler.NoticeTeamDesign:
			// A need's design version: the buttons name it, so an old
			// card's tap changes nothing.
			if r.Reason != "" {
				c.Body = "**" + e(r.Reason) + "**\n" + c.Body
			}
			id := strconv.FormatInt(r.Number, 10)
			version := r.Count / scheduler.TeamDesignStep
			if r.Count&scheduler.TeamQuestion != 0 {
				c.Title, c.Status = "有问题等你决定", replyWarn
				break
			}
			team := func(text, option string, primary bool) im.Button {
				return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: option + "-v" + strconv.Itoa(version)}}
			}
			approve := "批准设计并开发"
			if r.Count&scheduler.TeamManual != 0 {
				approve = "批准并生成指令"
			}
			c.Buttons = []im.Button{team("查看设计稿", "design", false), team("提出修改", "revise", false), team(approve, "approve", true)}
			if r.Count&scheduler.TeamPlan != 0 {
				c.Title = "方案等你审核"
				c.Buttons = []im.Button{team("看方案要点", "design", false), team("提出修改", "revise", false), team("批准方案", "approve", true)}
			}
			if r.ButtonText != "" {
				c.Body, c.Plain = noticeBody(r.ButtonText, e), c.Body
				if r.Reason != "" {
					c.Body = "**" + e(r.Reason) + "**\n" + c.Body
				}
			}
		case scheduler.NoticeTeamResend:
			// One file of a product version: 重新发送原件 names the version
			// and the file, and sends only it again (no AI).
			if r.Reason != "" {
				c.Body = "**" + e(r.Reason) + "**\n" + c.Body
			}
			id := strconv.FormatInt(r.Number, 10)
			version, file := r.Count/scheduler.TeamDesignStep, r.Count%scheduler.TeamDesignStep
			c.Buttons = []im.Button{
				{Text: "查看成品", Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: "preview-v" + strconv.Itoa(version)}},
				{Text: "重新发送原件", Primary: true, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: "resend-v" + strconv.Itoa(version) + "-" + strconv.Itoa(file)}},
			}
			if r.ButtonText != "" {
				c.Body, c.Plain = noticeBody(r.ButtonText, e), c.Body
				if r.Reason != "" {
					c.Body = "**" + e(r.Reason) + "**\n" + c.Body
				}
			}
		case scheduler.NoticeTeamRelease:
			// A release card: the buttons name the release and its plan
			// digest, so an old card's tap moves nothing. DingTalk shows it
			// as text that says to go back to the computer.
			rel := r.Count >> 32
			d7 := fmt.Sprintf("%07x", (r.Count>>4)&0xfffffff)
			variant := r.Count & 0x7
			c.Title, c.Status = [...]string{"等待你批准发布", "确认发布", "上线验证通过", "线上异常 · 建议回滚", "确认回滚", "应用已回滚", "发布状态"}[min(variant, 6)],
				[...]string{replyWarn, replyInfo, replyOK, replyError, replyError, replyInfo, replyWarn}[min(variant, 6)]
			if r.Reason != "" {
				c.Body = "**" + e(r.Reason) + "**\n" + c.Body
			}
			if r.Chat.Channel == DingTalk {
				break
			}
			id := strconv.FormatInt(r.Number, 10)
			v := "-v" + strconv.Itoa(rel)
			team := func(text, option string, primary bool) im.Button {
				return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: option}}
			}
			switch variant {
			case 0:
				c.Buttons = []im.Button{team("查看发布计划", "relview"+v, true)}
			case 1:
				c.Buttons = []im.Button{team("暂不发布", "relno"+v+"-"+d7, false), team("批准合并并发布", "relok"+v+"-"+d7, true)}
			case 2:
				c.Buttons = []im.Button{team("查看发布报告", "relview"+v, true)}
			case 3:
				c.Buttons = []im.Button{team("查看回滚方案", "relrb"+v, true)}
			case 4:
				c.Buttons = []im.Button{team("人工接管", "relman"+v+"-"+d7, false)}
				if r.Count&0x8 == 0 { // not blocked
					c.Buttons = append(c.Buttons, team("确认回滚", "relok"+v+"-"+d7, true))
				}
			case 5:
				c.Buttons = []im.Button{team("查看恢复报告", "relview"+v, true)}
			default:
				c.Buttons = []im.Button{team("查看状态", "relview"+v, true)}
			}
			if r.ButtonText != "" {
				c.Body, c.Plain = noticeBody(r.ButtonText, e), c.Body
				if r.Reason != "" {
					c.Body = "**" + e(r.Reason) + "**\n" + c.Body
				}
			}
		case scheduler.NoticeTeamAssess:
			// A test loop's result card: the buttons name the check step,
			// so an old card's tap moves nothing. DingTalk shows it as
			// text that says to go back to the computer.
			step := r.Count / scheduler.TeamAssessStep
			variant, options := r.Count%8, (r.Count%scheduler.TeamAssessStep)/8
			c.Title, c.Status = [...]string{"问题已修复", "需要你决定", "建议暂缓 · 需要补验", "暂缓上线", "建议上线"}[min(variant, 4)],
				[...]string{replyOK, replyWarn, replyWarn, replyError, replyOK}[min(variant, 4)]
			if r.Reason != "" {
				c.Body = "**" + e(r.Reason) + "**\n" + c.Body
			}
			if r.Chat.Channel == DingTalk {
				break
			}
			id := strconv.FormatInt(r.Number, 10)
			v := "-v" + strconv.Itoa(step)
			team := func(text, option string, primary bool) im.Button {
				return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: option}}
			}
			switch variant {
			case 0:
				c.Buttons = []im.Button{team("查看修复前后对照", "assess"+v, true)}
			case 1:
				for i := 1; i <= options && i <= 4; i++ {
					c.Buttons = append(c.Buttons, team("选项 "+strconv.Itoa(i), "rule"+v+"-o"+strconv.Itoa(i), i == 1))
				}
			case 2:
				c.Buttons = []im.Button{team("看证据", "assess"+v, false), team("安排补验", "supp"+v, true)}
			case 3:
				c.Buttons = []im.Button{team("看证据", "assess"+v, false), team("交给研发处理", "todev"+v, true)}
			default:
				c.Buttons = []im.Button{team("查看上线评估", "assess"+v, true)}
			}
			if r.ButtonText != "" {
				c.Body, c.Plain = noticeBody(r.ButtonText, e), c.Body
				if r.Reason != "" {
					c.Body = "**" + e(r.Reason) + "**\n" + c.Body
				}
			}
		case scheduler.NoticeTeamProduct:
			// A need's product version: the buttons name it, so an old
			// card's tap changes nothing.
			if r.Reason != "" {
				c.Body = "**" + e(r.Reason) + "**\n" + c.Body
			}
			id := strconv.FormatInt(r.Number, 10)
			version := strconv.Itoa(r.Count / scheduler.TeamDesignStep)
			team := func(text, option string, primary bool) im.Button {
				return im.Button{Text: text, Primary: primary, Callback: im.Callback{Object: im.CallbackTeam, ID: id, Option: option + "-v" + version}}
			}
			c.Buttons = []im.Button{team("查看成品", "preview", false), team("反馈修改", "feedback", false)}
			if r.Count&scheduler.TeamRead != 0 {
				// 只读的活交上来 (17a ⑫): 选做法 or 收下, and 在电脑上看;
				// never 请体验成品.
				c.Title = "交上来了 · 只读"
				if r.Count&scheduler.TeamSolo != 0 {
					c.Title = "调研报告交上来了"
				}
				c.Buttons = []im.Button{team("在电脑上看", "preview", false)}
				switch {
				case r.Count&scheduler.TeamSolo != 0 && r.Count&scheduler.TeamNoPass == 0:
					c.Buttons = append([]im.Button{team("收下报告", "pass", true)}, c.Buttons...)
				case r.Count&scheduler.TeamNoPass == 0:
					c.Buttons = append([]im.Button{team("选做法", "pick", true)}, c.Buttons...)
				}
			} else if r.Count&scheduler.TeamNoPass == 0 {
				pass := "通过体验，交给测试 v" + version
				if r.Count&scheduler.TeamSolo != 0 {
					pass = "看过了，同意合进 main v" + version
				} else if r.Count&scheduler.TeamManual != 0 {
					pass = "通过并生成测试指令 v" + version
				}
				c.Buttons = append(c.Buttons, team(pass, "pass", true))
			} else {
				c.Status = replyWarn
			}
			if r.ButtonText != "" {
				c.Body, c.Plain = noticeBody(r.ButtonText, e), c.Body
				if r.Reason != "" {
					c.Body = "**" + e(r.Reason) + "**\n" + c.Body
				}
			}
		case scheduler.NoticeWorkSiteWrite, scheduler.NoticeWorkSiteWriteProd:
			id := strconv.FormatInt(r.Number, 10)
			c.Buttons = []im.Button{
				{Text: "允许", Callback: im.Callback{Object: im.CallbackWorkSite, ID: id, Option: im.OptionApprove}},
				{Text: "不允许", Primary: true, Callback: im.Callback{Object: im.CallbackWorkSite, ID: id, Option: im.OptionDecline}},
			}
		}
		return c, true
	}
	if t, ok := replyTitles[r.Kind]; ok {
		return textCard(t[0], t[1], replyText(r), e), true
	}
	return im.Card{}, false
}

// textCard is a reply text under a header.
func textCard(title, status, text string, e func(string) string) im.Card {
	return im.Card{Title: title, Status: status, Body: escapeLines(text, e)}
}

// noticeBody escapes a notice's lines but keeps its **bold** labels, which
// the operations writer puts around the labels and figures (kiro-bridge).
func noticeBody(text string, e func(string) string) string {
	ls := strings.Split(strings.TrimSpace(text), "\n")
	for i, l := range ls {
		parts := strings.Split(l, "**")
		for j, part := range parts {
			if j%2 == 1 {
				parts[j] = "**" + e(part) + "**"
			} else {
				parts[j] = e(part)
			}
		}
		ls[i] = strings.Join(parts, "")
	}
	return strings.Join(ls, "\n")
}

func escapeLines(text string, e func(string) string) string {
	ls := strings.Split(strings.TrimSpace(text), "\n")
	for i, l := range ls {
		ls[i] = e(l)
	}
	return strings.Join(ls, "\n")
}

// helpCard is /help with the command or gesture of each 「· X：Y」 line in
// bold.
func helpCard(text string, e func(string) string) im.Card {
	ls := strings.Split(strings.TrimSpace(text), "\n")
	for i, l := range ls {
		item, ok := strings.CutPrefix(l, "· ")
		label, rest, found := strings.Cut(item, "：")
		if ok && found && runeCount(label) <= 16 {
			ls[i] = "· **" + e(label) + "**：" + e(rest)
		} else {
			ls[i] = e(l)
		}
	}
	return im.Card{Title: "用法", Status: replyInfo, Body: strings.Join(ls, "\n")}
}

func runeCount(s string) int { return len([]rune(s)) }

// statusCard is /status: the chat's folder, tasks, intake and its own line
// (R5.12), one bold label per line.
func statusCard(st *task.Status, ch im.ID, e func(string) string) im.Card {
	label := func(k, v string) string { return "**" + k + "**：" + v }
	var ls []string
	if st.Workspace.ID != 0 {
		ls = append(ls, label("文件夹", e(st.Workspace.Name)+lark.Font("grey", "（"+e(folderKinds(st.Workspace))+"）")))
	} else {
		ls = append(ls, label("文件夹", "现在没有可用的文件夹"))
	}
	if st.CurrentTask != 0 {
		ls = append(ls, label("当前任务", fmt.Sprintf("&#35;%d", st.CurrentTask)))
	}
	if len(st.Tasks) == 0 {
		ls = append(ls, label("在做", "没有在做或排队的事"))
	} else {
		var ts []string
		for _, t := range st.Tasks {
			s := fmt.Sprintf("&#35;%d %s", t.Number, roundStates[t.State])
			if name := statusName(t.Executor, t.Name); name != "" {
				s = fmt.Sprintf("&#35;%d（%s）%s", t.Number, e(name), roundStates[t.State])
			}
			if t.Queued > 0 {
				s += fmt.Sprintf("，后面排着 %d 条", t.Queued)
			}
			ts = append(ts, s)
		}
		ls = append(ls, label("在做", strings.Join(ts, "；")))
	}
	status := replyInfo // blue always (kiro-bridge)
	if st.IntakePaused {
		ls = append(ls, label("接单", lark.Font("orange", "已暂停")+"（发 /resume 恢复）"))
	} else {
		ls = append(ls, label("接单", "开着"))
	}
	for _, l := range st.Lines {
		if l.Channel != string(ch) {
			continue
		}
		s := lineStates[l.State]
		if s == "" {
			s = e(l.State)
		}
		if l.State == "active" {
			s = lark.Font("green", s)
		}
		if l.State == "paused" {
			s = lark.Font("orange", s) + "（" + e(pauseTextOf(l.Reason, l.Executor, l.Name)) + "）"
		}
		ls = append(ls, label("线路", channelName(l.Channel)+" · "+e(statusName(l.Executor, l.Name))+" "+s))
	}
	return im.Card{Title: "当前状态", Status: status, Body: strings.Join(ls, "\n")}
}

// sessionsCard is /list: one row per session with 接着做; the workspace's
// name goes into the subtitle when every session is in one workspace, else
// into each row's note, after the session's marks IDE 开着 and Lark; 当前
// is green after the title.
func sessionsCard(l *scheduler.SessionList, e, screen func(string) string) im.Card {
	one := true
	for _, it := range l.Items {
		one = one && it.Workspace == l.Items[0].Workspace
	}
	c := im.Card{Title: "会话列表", Status: replyInfo,
		Footer: "也可以发 /use 编号；原来的会话记录不会被改动"}
	if one {
		c.Subtitle = screen(l.Items[0].Workspace) // plain text: shown as it is
	}
	for _, it := range l.Items {
		note := e(it.When)
		if !one {
			note = e(it.Workspace) + " · " + note
		}
		var marks []string
		for _, m := range it.Marks() {
			if m != "当前" {
				marks = append(marks, e(m))
			}
		}
		if len(marks) > 0 {
			note = strings.Join(marks, " · ") + " · " + note
		}
		text := "**" + strconv.Itoa(it.N) + ". " + e(oneLine(screen(it.Title), 28)) + "**"
		if it.Current {
			text += " " + lark.Font("green", "当前") // the note is all grey
		}
		c.Rows = append(c.Rows, im.CardRow{Text: text, Note: note,
			Button: &im.Button{Text: "接着用", Callback: im.Callback{Object: im.CallbackSession, ID: it.ID}}})
	}
	return c
}

// workspaceRows are /ws's rows: the current workspace marked 当前, the
// others with 切换.
func workspaceRows(list []task.WorkspaceInfo, current int64, e func(string) string) []im.CardRow {
	rows := make([]im.CardRow, 0, len(list))
	for _, w := range list {
		r := im.CardRow{Text: "**" + strconv.FormatInt(w.ID, 10) + ". " + e(w.Name) + "**", Note: e(folderKinds(w))}
		if w.ID == current {
			r.Text += "　" + lark.Font("green", "当前")
		} else {
			r.Button = &im.Button{Text: "切换", Callback: im.Callback{Object: im.CallbackWorkspace, ID: strconv.FormatInt(w.ID, 10)}}
		}
		rows = append(rows, r)
	}
	return rows
}

// fallbackButtons are the 代理断了 notice's buttons: 临时用 each stand-in
// model (the one in use, current, first and marked), then 不换.
func fallbackButtons(models []string, current string) []im.Button {
	if len(models) == 0 {
		return nil
	}
	ordered := make([]string, 0, len(models))
	if current != "" {
		ordered = append(ordered, current)
	}
	for _, m := range models {
		if m != current {
			ordered = append(ordered, m)
		}
	}
	if len(ordered) > 5 {
		ordered = ordered[:5]
	}
	var bs []im.Button
	for _, m := range ordered {
		text := "临时用 " + m
		if m == current {
			text = "正在用 " + m
		}
		bs = append(bs, im.Button{Text: text, Primary: m == current, Callback: im.Callback{Object: im.CallbackProxyModel, ID: m}})
	}
	return append(bs, im.Button{Text: "不换", Callback: im.Callback{Object: im.CallbackProxyModel, ID: "-"}})
}
