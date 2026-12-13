package dingtalksetup

import (
	"agentrelay/internal/appmode"
	"context"
	"strings"

	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/setup"
)

// Step IDs, in order (setup-web-v4.html FLOWS.dt).
const (
	stepPerm    = "dt-perm"
	stepApp     = "dt-app"
	stepCred    = "dt-cred"
	stepBot     = "dt-bot"
	stepPermset = "dt-permset"
	stepPub     = "dt-pub"
	stepCard    = "dt-card"
	stepCode    = "dt-code"
)

// Done keys of confirmations and reviews.
const (
	doneApp     = "app"
	doneBot     = "bot"
	donePermset = "permset"
	donePublish = "publish"
	doneCard    = "card"
)

// key is setup's record key of a step.
func key(step string) string { return string(dingtalk.ID) + "/" + step }

// Developer console pages. The console's app pages have an internal app
// number in their address that the Client ID does not give, so the links
// open the app list and the text says which page to go to.
const (
	consoleHome  = "https://open-dev.dingtalk.com"
	consoleApps  = "https://open-dev.dingtalk.com/fe/app"
	cardPlatform = "https://open-dev.dingtalk.com/fe/card"
)

// pendingAccount is the secret file account the setup page writes a pasted
// Client Secret to; once accepted it moves to the app's account.
const pendingAccount = "pending"

// PendingRef is the secret reference of the pending account (the
// background moves it out of the keychain with the bindings' secrets).
const PendingRef = dingtalk.KeychainService + "/" + pendingAccount

// adminNote is the text the owner forwards to the DingTalk administrator.
const adminNote = "我想在钉钉里用一个只有我能看到的机器人，让它在我自己的 Mac 上帮我处理代码。需要：\n" +
	"1. 给我开「应用开发」权限，或者帮我建一个企业内部应用；\n" +
	"2. 应用加上「机器人」能力，消息接收模式选 Stream；\n" +
	"3. 开通机器人发消息的权限（企业内机器人发送消息权限）；\n" +
	"4. 发布时可见范围只选我一个人。\n" +
	"不需要回调地址，也不需要通讯录和群聊权限。"

func permStep() setup.Step {
	return setup.Step{ID: stepPerm, Title: "确认权限", Heading: "你能在钉钉里创建应用吗？",
		Why:  "钉钉的机器人要在组织的开发者后台里建，需要管理员给你开权限。",
		Link: &setup.Link{Label: "打开钉钉开发者后台看看", URL: consoleHome},
		How: []string{"点下面的按钮，在电脑浏览器里打开钉钉开发者后台", "用手机钉钉扫码登录",
			"能看到「应用开发」菜单和「创建应用」按钮，就说明有权限", "回到这里选一项"},
		Adv: "开发者权限用应用凭据查不到（这时还没有应用），这里只记录你的回答。"}
}

func appStep() setup.Step {
	return setup.Step{ID: stepApp, Title: "创建应用", Heading: "创建一个钉钉应用",
		Why:   "这个应用只给你自己用，名称可以随便起。",
		Link:  &setup.Link{Label: "打开钉钉开发者后台", URL: consoleApps},
		How:   []string{"点下面的按钮打开开发者后台", "依次点「应用开发」→「钉钉应用」→「创建应用」", "名称填 `AgentRelay`，描述随便写", "点「保存」，停在应用页面，下一步要用"},
		Check: "我已创建，下一步", OK: "应用已创建。",
		Adv: "还没有凭据，查不了。下一步贴好凭据后会检查。"}
}

func credStep() setup.Step {
	return setup.Step{ID: stepCred, Title: "贴凭据", Heading: "把 Client ID 和 Client Secret 贴过来",
		Why:  "贴好后，这台 Mac 就能连上钉钉，后面每一步都能帮你检查。凭据只贴这一次。",
		Link: &setup.Link{Label: "打开开发者后台", URL: consoleApps},
		How:  []string{"在应用左侧点「凭证与基础信息」", "复制 Client ID，贴到下面第一个框", "复制 Client Secret，贴到第二个框", "点「保存」"},
		Form: []setup.Field{{Name: "client_id", Label: "Client ID", Placeholder: "ding 开头"},
			{Name: "client_secret", Label: "Client Secret", Placeholder: "粘贴后不会显示", Secret: true,
				Keychain: &setup.KeychainRef{Service: dingtalk.KeychainService, Account: pendingAccount}}},
		Check: "重新检查", OK: "凭据已保存，和钉钉连上了。",
		Adv: "用凭据换取 access token 检查凭据，再用钉钉官方 Go SDK 的 Stream 模式建立出站连接（假凭据时网关返回 `authFailed`「鉴权失败」）。Client Secret 只存在这台 Mac 上 AgentRelay 的数据目录里（`secrets.json`，只有你能读）。"}
}

func botStep() setup.Step {
	return setup.Step{ID: stepBot, Title: "添加机器人", Heading: "给应用加上机器人",
		Why:  "机器人的名称、图标、简介都要填。图标和预览图已经准备好了。",
		Link: &setup.Link{Label: "打开开发者后台", URL: consoleApps},
		How: []string{"先点「下载图标和预览图」，两张图会放进「下载」里的「AgentRelay 钉钉素材」文件夹", "打开「应用能力」→「机器人」", "名称填 `AgentRelay`，简介填 `代码助手`（不超过 10 个字）",
			"图标和消息预览图：上传刚下载的两张图", "「消息接收模式」选「Stream 模式」，点「发布」"},
		Check: "我已完成，检查一下", OK: "机器人已添加。",
		Actions: []setup.Action{{ID: "icons", Label: "下载图标和预览图"}},
		Adv: "图标 `" + Assets[0] + "`（240×240）和消息预览图 `" + Assets[1] + "` 在 AgentRelay.app 的资源里。" +
			"机器人能力和消息接收模式用应用凭据查不到，这里只记录你的确认；发验证码时收到消息就说明都对了。"}
}

func permsetStep() setup.Step {
	return setup.Step{ID: stepPermset, Title: "开通权限", Heading: "开通机器人发消息的权限",
		Why:  "有了这个权限，机器人才能给你发任务卡片。",
		Link: &setup.Link{Label: "打开开发者后台", URL: consoleApps},
		How: []string{"打开「开发配置」→「权限管理」", "搜索「机器人」", "找到「企业内机器人发送消息权限」，点「立即开通」",
			"如果提示要审批，提交后点「已提交，等审批」，审批通过后回来点「审批通过了」"},
		Check: "我已开通，检查一下", Pend: "权限正在审批。", OK: "权限已开通。",
		Adv: "权限状态用应用凭据查不到，这里只记录你的确认；「试一下」发卡片时会真的用到它，发不出去会指回这一步。"}
}

func publishStep() setup.Step {
	return setup.Step{ID: stepPub, Title: "发布", Heading: "发布应用，只让自己看到",
		Why:  "必须先发布，钉钉才会告诉我们发消息的人是谁，才能确认是你本人。",
		Link: &setup.Link{Label: "打开开发者后台", URL: consoleApps},
		How: []string{"打开「应用发布」→「版本管理与发布」", "点「创建新版本」，版本号填 `1.0.0`", "勾选「机器人」",
			"「应用可见范围」选「部分员工」，只选你自己", "点「保存」，再点「直接发布」"},
		Check: "我已发布，检查一下", Pend: "版本正在等管理员审核。", OK: "已发布。",
		Adv: "发布状态和可见范围用应用凭据查不到，这里只记录你的确认。未发布时消息里没有 `senderStaffId`（钉钉文档），发验证码时用它判断。"}
}

func cardStep() setup.Step {
	return setup.Step{ID: stepCard, Title: "卡片按钮", Heading: "让卡片带上按钮（可选）",
		Why:  "带按钮的卡片可以直接点「同意」「不同意」「停止」。不做这一步也能用：卡片上没有按钮，长按卡片回复「同意」「停止」。",
		Link: &setup.Link{Label: "打开钉钉卡片平台", URL: cardPlatform},
		How: []string{"先点「显示卡片模板」，文件会放进「下载」里的「AgentRelay 钉钉素材」文件夹，找到 `agentrelay-card.json`", "在开发者后台「开放能力」→「卡片平台」点「新建模板」，类型选「消息卡片」，关联刚才的应用",
			"进入模板后点右上角「更多」→「导入」，选这个文件，点「保存」并「发布」", "回到模板列表，复制模板 ID（以 `.schema` 结尾），贴到下面",
			"在开发者后台「权限管理」搜索「互动卡片」，开通「互动卡片实例写权限」"},
		Form:  []setup.Field{{Name: "template_id", Label: "模板 ID", Placeholder: "以 .schema 结尾"}},
		Check: "保存", OK: "模板 ID 已保存，「试一下」时点卡片上的按钮确认。",
		Actions: []setup.Action{{ID: "template", Label: "显示卡片模板"}, {ID: "card_skip", Label: "先不用按钮"}},
		Adv: "带按钮的卡片是钉钉的互动卡片高级版，按钮回调走同一条 Stream 连接。模板 ID 和权限用应用凭据查不到，这里只核对格式；" +
			"「试一下」时验通卡片带「收到了」按钮，点了才算通过。按钮卡片发不出去时（模板 ID 不对、权限没开），AgentRelay 自动改发不带按钮的卡片。"}
}

func codeStep() setup.Step {
	return setup.Step{ID: stepCode, Title: "在手机上发验证码", Heading: "在钉钉里给机器人发这串验证码",
		Why:    "钉钉不会让机器人先给你发消息，所以要你先发一条。",
		How:    []string{"打开手机钉钉，搜索 `AgentRelay`", "切到「功能」标签，点进去", "发送下面这串文字"},
		Widget: setup.WidgetBind, Check: "我已发送，检查一下", Wait: "等你在手机上发送验证码…", Pend: "还没收到你的验证码", OK: "收到验证码。",
		Adv: "核对同一个应用（Stream 连接的 Client ID 和消息的 robotCode）、会话类型 `conversationType` 为 `1`（单聊）、有 `senderCorpId` 和 `senderStaffId`、" +
			"10 分钟内、只用一次；不看昵称、头像或消息里写的内容。确认后，只有这个组织、这个员工 ID、这个单聊的消息会被处理。"}
}

// Steps returns the steps with their state. It only reads memory.
func (p *Provider) Steps(context.Context) ([]setup.ChannelStep, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	app := p.st.AppID
	done := func(k string) bool { return p.st.Done[k] != 0 }

	perm := setup.ChannelStep{Step: permStep(), Done: p.st.Perm == permYes}
	perm.Actions = []setup.Action{{ID: "perm_yes", Label: "能，我看到了「创建应用」", Kind: "pri"}, {ID: "perm_no", Label: "不能，或者不确定"}}
	if p.st.Perm == permNo {
		perm.Data = map[string]any{"code": adminNote,
			"hint": "复制这段话发给管理员。进度已保存：管理员开好权限后，" + appmode.Open() + "，会回到这一步，点「能，我看到了「创建应用」」继续。"}
	}
	out := []setup.ChannelStep{perm,
		{Step: appStep(), Done: done(doneApp) || app != ""},
		{Step: credStep(), Done: app != ""},
		{Step: botStep(), Done: done(doneBot)},
		p.reviewView(permsetStep(), donePermset, "已提交，等审批", "审批通过了"),
		p.reviewView(publishStep(), donePublish, "已提交，等管理员审核", "审核通过了"),
		p.cardView(),
		p.codeView(),
	}
	return out, nil
}

// reviewView is a step that may wait for an administrator; the caller
// holds p.mu.
func (p *Provider) reviewView(s setup.Step, done, wait, approved string) setup.ChannelStep {
	cs := setup.ChannelStep{Step: s, Done: p.st.Done[done] != 0}
	switch {
	case cs.Done:
	case p.st.Review[done] != 0:
		cs.Actions = []setup.Action{{ID: "approved", Label: approved, Kind: "pri"}}
	default:
		cs.Actions = []setup.Action{{ID: "review", Label: wait}}
	}
	return cs
}

// cardView is 「卡片按钮」: done with a template ID or 「先不用按钮」. The
// caller holds p.mu.
func (p *Provider) cardView() setup.ChannelStep {
	cs := setup.ChannelStep{Step: cardStep(), Done: p.st.CardTemplate != "" || p.st.Done[doneCard] != 0}
	if p.st.CardTemplate == "" && p.st.Done[doneCard] != 0 {
		cs.Skipped = "先不用按钮：卡片上没有按钮，长按卡片回复。想加按钮时，贴上模板 ID 保存。"
	}
	if p.st.CardTemplate != "" {
		cs.Data = map[string]any{"hint": "已保存的模板 ID：" + p.st.CardTemplate}
	}
	return cs
}

// codeView is the binding step with the current code; the caller holds
// p.mu.
func (p *Provider) codeView() setup.ChannelStep {
	cs := setup.ChannelStep{Step: codeStep()}
	if p.st.AppID == "" {
		cs.Data = map[string]any{"hint": "先完成前面的步骤，贴好凭据。"}
		return cs
	}
	c := p.codeFor(p.st.AppID)
	hint := []string{"只能用一次，10 分钟内有效。"}
	if p.voided {
		hint = append(hint, "刚才的验证码已作废，这是新的。")
	}
	cs.Data = map[string]any{"code": codeWord + " " + c.code, "hint": strings.Join(hint, "")}
	return cs
}
