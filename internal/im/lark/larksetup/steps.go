package larksetup

import (
	"agentrelay/internal/im/lark"
	"agentrelay/internal/setup"
)

// Step IDs. The scan path: stepScan, stepPublishScan, stepCodeScan; an
// existing app: stepApp, stepCred, stepEvent, stepPublish, stepCode. The
// bot menu step (stepMenu) closes both when the menu is on.
const (
	stepScan        = "lk-scan"
	stepPublishScan = "lk-pub"
	stepCodeScan    = "lk-code"
	stepApp         = "lm-app"
	stepCred        = "lm-cred"
	stepEvent       = "lm-event"
	stepPublish     = "lm-pub"
	stepCode        = "lm-code"
	stepMenu        = "menu"
)

// Done keys of confirmations.
const (
	doneApp     = "app"
	doneEvent   = "event"
	donePublish = "publish"
	doneMenu    = "menu"
)

// key is setup's record key of a step.
func key(step string) string { return string(lark.ID) + "/" + step }

// consoleURL is the developer console, or a page of app's.
func consoleURL(app, page string) string {
	if app == "" {
		return "https://open.larksuite.com/app"
	}
	if page == "" {
		return "https://open.larksuite.com/app/" + app
	}
	return "https://open.larksuite.com/app/" + app + "/" + page
}

const scopeList = "`im:message.p2p_msg:readonly` `im:message:send_as_bot` `im:resource`"

func scanStep() setup.Step {
	return setup.Step{ID: stepScan, Title: "扫码创建机器人", Heading: "用手机 Lark 扫这个码",
		Why: "扫码后，Lark 会为你建一个只有你能用的机器人，你不用复制任何密钥。",
		How: []string{"点「显示二维码」", "打开手机上的 Lark，点右上角的「+」，选「扫一扫」", "对准二维码",
			"手机上会显示「创建 Lark CLI 应用」，这是 Lark 建应用的通用页面。名字可以改成 AgentRelay，点「创建」"},
		Pend: "等你在手机上点「创建」…", OK: "机器人已创建。", Widget: "qr",
		Adv: "Lark 官方 SDK 的设备授权流程（`registration.RegisterApp`），做法和官方 lark-cli 一样：从 `accounts.feishu.cn` 开始授权（那里只交换一次性的设备码），二维码打开 Lark 的 `open.larksuite.com/page/cli` 创建页；确认扫码的是 Lark 账号后改到 `accounts.larksuite.com` 查询结果，每 5 秒一次，密钥只从 Lark 的域名返回。" +
			"创建页用的是 Lark CLI 的权限模板，包含需要的 " + scopeList + "。只接受 Lark 国际版：按返回的 `tenant_brand` 判断，凭据还要能在 `open.larksuite.com` 上用。密钥只存在这台 Mac 上 AgentRelay 的数据目录里（`secrets.json`，只有你能读）。"}
}

func publishStep(id, app string, scanPath bool) setup.Step {
	s := setup.Step{ID: id, Title: "发布", Heading: "发布应用，只给自己用",
		Why:  "权限和事件的改动，要发布新版本后才生效。",
		Link: &setup.Link{Label: "打开「版本管理与发布」", URL: consoleURL(app, "version")},
		How: []string{"打开「版本管理与发布」", "点「创建版本」，版本号填 `1.0.0`", "「可用范围」选「仅自己」", "点「保存并申请线上发布」",
			"回到这里，点「我已发布，检查一下」；要等管理员审核的，点「已提交，等管理员审核」"},
		Check: "我已发布，检查一下", Pend: "已提交，正在等管理员审核。审核通过后点「审核通过了」。", OK: "已发布。",
		Adv: "发布状态用应用凭据查不到，这里只记录你的确认；发验证码时收不到消息，多半是还没发布。"}
	if scanPath {
		s.Title, s.Sub, s.Heading = "发布机器人", "如果公司要求", "把机器人发布给自己"
		s.Why = "有的公司要求新机器人先发布、经管理员同意后才能用。只发布给你自己，别人看不到。不确定的话，可以先点「不需要发布」，发验证码时收不到再回来。"
	}
	return s
}

func codeStep(id string, scanPath bool) setup.Step {
	how := []string{"在手机 Lark 搜索你的机器人名称", "打开和它的私聊", "发送下面这串文字（可以复制后发到手机上）"}
	if scanPath {
		how[0] = "在手机 Lark 搜索刚才扫码建的机器人（名字是你在创建页上填的）"
	}
	return setup.Step{ID: id, Title: "在手机上发验证码", Heading: "在 Lark 私聊里发这串验证码",
		Why: "用来确认是你本人在用这个机器人。", How: how, Widget: setup.WidgetBind, Check: "我已发送，检查一下",
		Pend: "还没收到你的验证码", OK: "收到验证码。",
		Adv: "核对同一个 App、同一个租户、会话类型 `p2p`、10 分钟内、只用一次" +
			map[bool]string{true: "，发送人的 `open_id` 还要等于扫码返回的扫码人（扫码没有返回时只用验证码和「是我」）。", false: "。"}[scanPath]}
}

func appStep() setup.Step {
	return setup.Step{ID: stepApp, Title: "创建或选择应用", Heading: "在 Lark 开发者后台创建或选择应用",
		Why:  "用你已有的应用，或者新建一个。需要开三项权限。这个应用只给 AgentRelay 用：别的程序（例如以前的桥接）也连着它时，Lark 把每条消息和每次点按钮随机发给其中一个，AgentRelay 会漏收。",
		Link: &setup.Link{Label: "打开 Lark 开发者后台", URL: consoleURL("", "")},
		How: []string{"点下面的按钮，打开开发者后台", "新建「企业自建应用」，已有的可以跳过", "在「添加应用能力」里添加「机器人」",
			"在「权限管理」搜索并开通：" + scopeList, "回到这里，点「我已完成，下一步」"},
		Adv: "这时还没有应用凭据，查不了。下一步贴好凭据后，用 `bot/v3/info` 查机器人能力、`application/v6/scopes` 查权限，再检查连接。"}
}

func credStep(app string) setup.Step {
	return setup.Step{ID: stepCred, Title: "填写 App ID 和 Secret", Heading: "把应用凭据贴过来",
		Why:  "在「凭证与基础信息」里复制两项，贴到下面。贴好后，AgentRelay 会和 Lark 建立连接，下一步要用到它。",
		Link: &setup.Link{Label: "打开「凭证与基础信息」", URL: consoleURL(app, "baseinfo")},
		How:  []string{"打开应用的「凭证与基础信息」", "复制 App ID，贴到下面第一个框", "复制 App Secret，贴到第二个框", "点「保存」"},
		Form: []setup.Field{{Name: "app_id", Label: "App ID", Placeholder: "cli_ 开头"},
			{Name: "app_secret", Label: "App Secret", Placeholder: "粘贴后不会显示", Secret: true,
				Keychain: &setup.KeychainRef{Service: lark.KeychainService, Account: pendingAccount}}},
		Check: "重新检查", OK: "凭据已保存，连接在线。",
		Adv: "用凭据在 `open.larksuite.com` 换取 `tenant_access_token`（飞书的应用在这里换不到），再用官方 SDK 建立长连接。"}
}

func eventStep(app string) setup.Step {
	return setup.Step{ID: stepEvent, Title: "保存事件订阅", Heading: "让机器人能收到你的消息",
		Why:  "保存时 Lark 会检查这台 Mac 是否在线，所以做这一步时别关掉这个页面；上一步要先显示「连接在线」。",
		Link: &setup.Link{Label: "打开「事件与回调」", URL: consoleURL(app, "event")},
		How: []string{"打开「事件与回调」", "订阅方式选「使用长连接接收事件」", "点「添加事件」，添加 `im.message.receive_v1`",
			"切到「回调配置」，订阅方式也选长连接，添加 `card.action.trigger`", "点「保存」", "回到这里，点「我已保存，检查一下」"},
		Check: "我已保存，检查一下", OK: "事件订阅已保存。",
		Adv: "事件和回调订阅用应用凭据查不到，这里只记录你的确认；发验证码时收到消息就说明订阅好了。"}
}

func menuStep(app string) setup.Step {
	return setup.Step{ID: stepMenu, Title: "机器人菜单", Sub: "可选", Heading: "在开放平台配置机器人菜单",
		Why:  "菜单里点一下，等于发 /list、/status 或 /new。菜单要在开发者后台手动配一次。",
		Link: &setup.Link{Label: "打开应用设置", URL: consoleURL(app, "")},
		How: []string{"在开发者后台打开「机器人」，找到「机器人自定义菜单」", "添加三项，响应动作选「推送事件」：「列出会话」事件 `list`、「状态」事件 `status`、「新任务」事件 `new`",
			"在「事件与回调」添加事件 `application.bot.menu_v6`", "发布新版本（菜单要等几分钟才在手机上出现）", "在手机上点一下菜单里的「状态」，再回来检查"},
		Check: "我已配置，检查一下", OK: "菜单已配置。",
		Adv: "只认绑定本人的菜单点击。"}
}

// pendingAccount is the secret file account the setup page writes a pasted
// App Secret to; once accepted it moves to the app's account.
const pendingAccount = "pending"

// PendingRef is the secret reference of the pending account (the
// background moves it out of the keychain with the bindings' secrets).
const PendingRef = lark.KeychainService + "/" + pendingAccount
