package setup

import (
	"strings"

	"agentrelay/internal/appmode"
	"agentrelay/internal/executor/claude"
)

// Stage IDs, in order. The welcome page is not counted as a stage.
const (
	StageWelcome = "welcome"
	StageChat    = "chat"
	StageAI      = "ai"
	StageWS      = "ws"
	StageTest    = "test"
)

var stageNames = map[string]string{
	StageWelcome: "欢迎",
	StageChat:    "连接聊天工具",
	StageAI:      "连接 AI 助手",
	StageWS:      "选工作文件夹",
	StageTest:    "试一下",
}

var stageOrder = []string{StageWelcome, StageChat, StageAI, StageWS, StageTest}

// Built-in step IDs. Channel steps are "<channel>/<id>".
const (
	stepWelcome  = "welcome"
	stepMove     = "w-move"
	stepBG       = "w-bg"
	stepIM       = "im"
	stepAI       = "ai"
	stepInstall  = "ai-inst"
	stepLogin    = "ai-login"
	stepModel    = "ai-model"
	stepPick     = "ws-pick"
	stepRules    = "ws-rule"
	stepRunCheck = "ws-verify"
	stepTest     = "t-first"
	stepDone     = "t-done"
)

// builtin are the texts of the built-in steps, from setup-web-v4.html with
// the changes design made (see the verification record).
var builtin = map[string]Step{
	stepWelcome: {ID: stepWelcome, Title: "欢迎", Heading: "欢迎使用 AgentRelay", Widget: "welcome", Next: "开始", Demo: "overview",
		Why: "装好以后，你在手机的 Lark 或钉钉里发一句话，这台 Mac 上的 AI 助手就会去干活，做完把结果发回手机。",
		How: []string{"准备好手机，装好 Lark 国际版或钉钉", "准备一个 Kiro 账号或 ChatGPT 账号（没有的话，中途可以注册）",
			"留出 15 分钟左右。钉钉可能要等管理员，中途可以关掉页面，进度会保存"}},
	stepMove: {ID: stepMove, Title: "放到「应用程序」", Heading: "把 AgentRelay 放到「应用程序」", Widget: "move", Check: "帮我移过去", Demo: "wMove",
		Why: "公司电脑上的安全软件按固定位置放行，放在「下载」里可能被拦下。",
		How: []string{"点「帮我移过去」", "AgentRelay 会自动重新打开，回到这一页。你的账号不能写「应用程序」时，它会放进你个人的「应用程序」（~/Applications），不用输入密码"},
		OK:  "已移到「应用程序」，并从新位置重新打开。",
		Adv: "移动后从新路径重新启动，Kiro 钩子命令和登录项都改用新位置。页面地址重新生成，进度不丢。"},
	stepBG: {ID: stepBG, Title: "后台运行", Heading: "让 AgentRelay 一直在后台运行", Widget: "bg", Check: "检查后台运行", Demo: "tBg",
		Why: "这样关掉页面、重启电脑以后，手机上派的活照样有人接。",
		How: []string{"第一次打开 AgentRelay 时已经添加了后台项目，右上角的「已添加后台项目」通知不用管它",
			"不要在「系统设置 → 通用 → 登录项」里关掉 AgentRelay，关掉就收不到任务了"},
		OK:  "后台运行已开启。关掉这个页面也没关系。",
		Adv: "后台是当前用户的 LaunchAgent：AgentRelay 把 `~/Library/LaunchAgents/com.agentrelay.agent.plist` 写成应用的实际位置，用 `launchctl` 加载。覆盖安装或移动应用之后，" + appmode.Install() + "，就会改过来。在「登录项」里被关掉时，`agentrelay doctor` 也会提示。"},
	stepIM: {ID: stepIM, Title: "选聊天工具", Heading: "你用哪个聊天工具？", Widget: "channels", Demo: "imCompare",
		Why: "AI 助手会在这个聊天工具里和你私聊。以后可以在「已配置」页面再加另一个。",
		How: []string{"选你手机上常用的那个", "Lark 扫一次码就能建好机器人；钉钉要在电脑浏览器里做几步，还需要组织给你开发者权限",
			"飞书暂不支持，只支持 Lark 国际版"}},
	stepAI: {ID: stepAI, Title: "选 AI 助手", Heading: "让哪个 AI 助手来干活？", Widget: "executors", Check: "重新检测", Demo: "aiCompare",
		Why: "AI 助手装在这台 Mac 上，用你自己的账号。以后可以换，也可以两个聊天工具各用一个。",
		How: []string{"选你有账号的那个", "已经装好、登录好的会标出来，选它最快", "都没有账号？下一步登录时可以现场注册"}},
	stepInstall: {ID: stepInstall, Title: "安装", Widget: "install", Check: "我已装好，重新检测", Demo: "install",
		How: []string{"点「一键安装」，从官网下载并安装", "大约 1 分钟，不用输入电脑密码", "想自己装？点「我自己装」，装好后回来点「重新检测」"}},
	stepLogin: {ID: stepLogin, Title: "登录", Widget: "login", Check: "我已登录，检查一下",
		Why: "在浏览器里登录一次就好。AgentRelay 不会看到你的密码。"},
	stepModel: {ID: stepModel, Title: "选模型", Heading: "选一个模型", Widget: "model", Demo: "aiTest",
		Why: "不确定就用默认的。以后可以在「已配置」页面改。"},
	stepPick: {ID: stepPick, Title: "选文件夹", Heading: "选一个让 AI 干活的文件夹", Widget: "folder", Demo: "wsPick",
		Why: "放着你想让 AI 处理的文件，比如项目、文档、资料。AI 的改动直接写进这个文件夹，没有副本，也不能一键撤回；git 仓库建议先提交手头的改动。同一个文件夹上的几个任务同时改同一个文件时，后写的会覆盖先写的。",
		How: []string{"点「选择文件夹…」", "在弹出的窗口里找到你的文件夹，点「打开」", "如果 macOS 问能不能访问这个文件夹，点「允许」", "等几秒，看下面的检查结果，再点「用这个文件夹」"},
		OK:  "可以用这个文件夹。",
		Adv: "点按钮后由本机服务弹出 macOS 原生的选择面板，浏览器拿不到真实路径。执行器的工作目录就是这个文件夹，不建副本、不建任务分支。文件夹是 git 仓库时，AI 在当前检出的分支上改，可以提交到这个分支；推送和开 PR 先问你，同意后由 AgentRelay 代为推送当前分支，默认分支不推。检测 git 时不直接运行 `/usr/bin/git`（没装命令行开发者工具时它会弹出安装框）。"},
	stepRules: {ID: stepRules, Title: "AI 能做什么", Heading: "看一眼 AI 能做什么", Widget: "rules", Next: "授权这个文件夹", Demo: "wsRule",
		Why: "有的事 AI 直接做，有的会先在手机上问你，有的永远不做。",
		How: []string{"看一下下面三类", "AI 直接改这个文件夹里的文件；做完后卡片列出它用文件工具改了哪些文件（命令改动的文件没有列出）",
			"「先问你」的其他事，AI 会另发一张确认卡片，你点「同意」才做。30 分钟没回，就当不同意", "勾选「我知道了」，点「授权这个文件夹」"},
		Adv: "直接做：读文件；改、新建、删除工作区里的文件；构建、测试、lint；按锁文件安装依赖；在当前分支上提交。先问你：推送、开 PR（代为执行）；丢弃改动、改写历史、切换分支；丢弃工作区以外仓库的改动；发布、部署、改服务器；删除分支或工作区以外的数据；删除工作区本身或它的上级文件夹；新增依赖包；改工作区以外的文件。不做：读写凭据位置；修改 AgentRelay 自身的配置和拦截规则；写工作区里的 .kiro、.codex、.git/config、.git/hooks；推送或改写默认分支；关闭沙箱或跳过审批。"},
	stepRunCheck: {ID: stepRunCheck, Title: "试跑一次", Heading: "试跑一次", Widget: "runcheck", Check: "试跑一次", Demo: "aiTest",
		Why: "AgentRelay 在自己的临时文件夹里让 AI 跑一条只读命令，检查登录有效、安全限制生效。不碰你的文件夹。",
		How: []string{"点「试跑一次」", "等大约 1 分钟，全部打 ✓ 就好了"},
		Adv: "在应用数据目录的一个合成临时仓库里做一次真实运行，AI 直接在里面干活，和正式任务一样，用完删除（这台 Mac 没有可用的 git 时用普通的临时文件夹）。git 仓库和普通文件夹共用这一次验证。"},
	stepTest: {ID: stepTest, Title: "试一下", Heading: "从手机发一条验证消息", Widget: "verify", Check: "我已发送，检查一下", Demo: "firstTask",
		Why:  "这一步把整条线跑一遍：手机 → 这台 Mac → 手机。",
		How:  []string{"打开手机上和 AgentRelay 的私聊", "把下面这串码原样发过去（点「复制」，不要加别的字）", "看手机：会收到一张卡片，很快变成「已验通」", "回到这里确认"},
		Wait: "等你从手机发消息…", OK: "整条线通了。",
		Adv: "验通走正式的接收路径：去重、核对绑定的本人后回复一张验证卡片，再原地更新一次。Lark 的卡片还要点一次「收到了」，证明按钮回调可用。只连上、只发出卡片都不算完成。"},
	stepDone: {ID: stepDone, Title: "完成", Heading: "全部设好了", Widget: "done", Demo: "daily",
		Why: "AgentRelay 会在后台一直运行。关掉这个页面、合上电脑盖再打开，都没关系。",
		How: []string{"想让 AI 干活：直接发一句话，之后发的消息默认接着这个任务做", "想开一个新任务：发 /new，后面跟上要做的事", "想停下来：发「停止」", "忘了怎么用：发「帮助」"}},
}

// loginText are the per-executor texts of 「登录」.
var loginText = map[string]Step{
	Kiro: {Heading: "登录你的 Kiro 账号",
		How: []string{"点「在浏览器里登录 Kiro」", "在打开的页面选登录方式：Google、GitHub、AWS Builder ID 或公司账号", "看到「登录成功」后，回到这个页面", "点「我已登录，检查一下」"},
		Adv: "登录由官方 `kiro-cli login` 完成。AgentRelay 和这台 Mac 上的 kiro-cli 共用同一份登录（kiro-cli 3.8.2 的 `KIRO_HOME` 不隔离登录）。用 Kiro IDE 的登录时，先备份 kiro-cli 的登录库，不覆盖更新的登录，不输出令牌。"},
	Codex: {Heading: "用 ChatGPT 账号登录",
		How: []string{"点「用 ChatGPT 账号登录」", "在打开的页面登录 ChatGPT，点「继续」", "看到「登录成功」后，回到这个页面", "点「我已登录，检查一下」"},
		Adv: "登录由官方 `codex login` 完成，和这台 Mac 上的 codex 共用 `~/.codex` 的登录。AgentRelay 不需要你的 OpenAI 账号密码。"},
	Claude: {Heading: "登录你的 Claude 账号",
		How: []string{"点「在浏览器里登录 Claude」", "在打开的页面登录 Claude（Pro、Max、Team 或 Enterprise 账号），点「授权」", "看到登录成功后，回到这个页面", "点「我已登录，检查一下」"},
		Adv: "登录由官方 `claude auth login` 完成，和这台 Mac 上的 Claude Code 共用同一份登录（存在登录钥匙串里）。AgentRelay 不需要你的 Claude 账号密码。"},
}

// habitsText is the R2.7 note on 「选模型」.
var habitsText = map[string]string{
	Kiro:   "Kiro 会用上你的 steering 和 skills（每次开工前从 `~/.kiro` 复制一份）。默认的「和 IDE 一样」里，手机任务和 Kiro IDE 共用会话记录，`~/.kiro` 里配置的 MCP 服务器也能用；严格模式下这两样都不共用。",
	Codex:  "Codex 会用上你的 `AGENTS.md`（来自 `~/.codex`）。你配置的 MCP 服务器在手机任务里不可用，因为它们不在沙箱里运行。首期只用 Codex 的默认模型。",
	Claude: "Claude Code 会用上项目里的 `CLAUDE.md`。你在 `~/.claude` 里的设置、钩子、插件和 MCP 服务器在手机任务里都不用：AI 只有读文件、改文件和跑命令这几样工具，命令在 Claude Code 的沙箱里跑（开了完全权限时不套沙箱）。",
}

// reasons tells the owner what a failure code means and how to fix it.
// Channel providers put their own Fix on their items.
var reasons = map[string]Fix{
	"move_no_permission":     {Title: "你的账号不能往「应用程序」里放东西", Text: "请管理员帮你把 AgentRelay 拖进「应用程序」，或者先不移。公司电脑上不移，可能被安全软件拦下。"},
	"move_failed":            {Title: "没有移动成功", Text: "点「重新检查」再试一次；不行的话，点「先不移，继续」接着配置。公司电脑上不移，可能被安全软件拦下。"},
	"move_required":          {Title: "必须先移过去", Text: "AgentRelay 正从 macOS 的临时位置运行，重启后后台和安全检查都会找不到它。请点「帮我移过去」。"},
	"login_item_disabled":    {Title: "后台运行被关掉了", Text: "点「打开登录项设置」，在「允许在后台」里找到 AgentRelay，打开开关，再回来检查。", Button: "打开登录项设置", Action: "open_login_items"},
	"login_item_missing":     {Title: "后台项目还没添加", Text: "退出 AgentRelay，然后" + appmode.Open() + "。"},
	"gui_unavailable":        {Title: "AgentRelay 的窗口进程没在运行", Text: "退出 AgentRelay，然后" + appmode.Open() + "。"},
	"not_found":              {Title: "没找到", Text: "点「一键安装」，或者自己装好后点「重新检测」。装在别的地方的话，点「选择可执行文件…」指给我。"},
	"version_unverified":     {Title: "你装的 Kiro 版本太旧", Text: "AgentRelay 需要 3.8.2 或更新的版本。点「一键安装」装一份，放在 AgentRelay 自己的目录，不影响你已有的那份。"},
	"version_unreadable":     {Title: "读不出版本", Text: "这个文件好像不是 AI 助手的命令行程序。换一个，或者点「一键安装」。"},
	"install_not_offered":    {Title: "这个版本还不能一键安装", Text: "点「我自己装」，装好后点「重新检测」。"},
	"download_failed":        {Title: "下载没成功", Text: "检查网络后再试。公司网络拦了官网的话，点「我自己装」。"},
	"hash_mismatch":          {Title: "下载的文件和官方发布的不一样", Text: "为了安全，没有安装。稍后再试；一直这样的话，点「我自己装」。"},
	"unpack_failed":          {Title: "没装好", Text: "再试一次；还是不行，点「我自己装」。"},
	"install_failed":         {Title: "没装好", Text: "再试一次；还是不行，点「我自己装」。"},
	"version_mismatch":       {Title: "装好的版本不对", Text: "下载的程序报的版本和预期的不一样，没有使用它。点「我自己装」。"},
	"not_logged_in":          {Title: "没检测到登录", Text: "回到登录页面完成登录。页面关掉了，就再点一次登录按钮。"},
	"cli_failed":             {Title: "检查登录时出错", Text: "再检查一次；还是不行，点「复制诊断信息」发给帮你安装的人。"},
	"login_start_failed":     {Title: "没能打开登录页面", Text: "再点一次登录按钮；还是不行，点「复制诊断信息」发给帮你安装的人。"},
	"ide_not_logged_in":      {Title: "Kiro IDE 没有登录", Text: "先在 Kiro IDE 里登录，或者改用浏览器登录。"},
	"ide_unsupported":        {Title: "只支持用公司账号（IAM Identity Center）登录的 Kiro IDE", Text: "改用浏览器登录。"},
	"ide_sync_failed":        {Title: "没能用上 Kiro IDE 的登录", Text: "改用浏览器登录。"},
	"folder_not_readable":    {Title: "打不开这个文件夹", Text: "你的账号没有读这个文件夹的权限，可能是别人的文件夹。换一个文件夹，或者在 Finder 里给自己「读与写」权限后再选。"},
	"folder_not_writable":    {Title: "这个文件夹不能写入", Text: "可能是只读的磁盘，或者别人的文件夹。换一个文件夹。"},
	"folder_access_denied":   {Title: "后台运行时 macOS 拦下了访问", Text: "点「打开系统设置」，在「隐私与安全性 → 文件与文件夹」里打开 AgentRelay 的开关，再回来检查。", Button: "打开系统设置", Action: "open_files_settings"},
	"folder_unreadable":      {Title: "读不完这个文件夹", Text: "里面有读不了的东西。换一个文件夹，或者检查访问权限。"},
	"verifier_missing":       {Title: "试跑功能没有准备好", Text: "退出 AgentRelay，然后" + appmode.Open() + "。"},
	"git_missing":            {Title: "这台 Mac 上没有可用的 git", Text: "装上命令行开发者工具后再试；不装也能用，这个文件夹按普通文件夹处理，推送和开 PR 不做。"},
	"verify_dir":             {Title: "建不了临时文件夹", Text: "检查磁盘空间后再试。"},
	"verify_failed":          {Title: "试跑没能开始", Text: "再试一次；还是不行，点「复制诊断信息」发给帮你安装的人。"},
	"profile_missing":        {Title: "还没选好 AI 助手", Text: "回到「连接 AI 助手」。", Jump: stepAI},
	"login_expired":          {Title: "登录已过期", Text: "回到「登录」重新登录。", Jump: stepLogin},
	"unauthorized":           {Title: "登录已过期", Text: "回到「登录」重新登录。", Jump: stepLogin},
	"kiro_missing":           {Title: "找不到 Kiro", Text: "回到「安装」重新检测。", Jump: stepInstall},
	"codex_missing":          {Title: "找不到 Codex", Text: "回到「安装」重新检测。", Jump: stepInstall},
	"claude_missing":         {Title: "找不到 Claude Code", Text: "回到「安装」重新检测。", Jump: stepInstall},
	"guard_selfcheck_failed": {Title: "安全检查没通过", Text: "AI 的动作没法先经过 AgentRelay，所以不会接任务。点「复制诊断信息」发给帮你安装的人。"},
	"engine_unverified":      {Title: "Kiro 没有用新版引擎", Text: "这个版本的 Kiro 不会接任务。点「复制诊断信息」发给帮你安装的人。"},
	"sandbox_inactive":       {Title: "安全限制没生效", Text: "Kiro 的沙箱没有开启，所以不会接任务。点「复制诊断信息」发给帮你安装的人。"},
	"config_changed":         {Title: "配置被改动了", Text: "再试跑一次；还是不行，点「复制诊断信息」。"},
	"no_guard_request":       {Title: "安全限制没生效", Text: "AI 运行的命令没有先经过 AgentRelay，所以不会接任务。点「复制诊断信息」发给帮你安装的人。"},
	"invalid_model":          {Title: "这个模型在你的账号下用不了", Text: "换回「默认」再试一次。", Jump: stepModel},
	"config_mismatch":        {Title: "Codex 的配置没核对上", Text: "你的 Codex 配置里有 AgentRelay 关不掉的设置。点「复制诊断信息」发给帮你安装的人。"},
	"app_server_start":       {Title: "Codex 没能启动", Text: "再试一次；还是不行，点「复制诊断信息」。"},
	"sandbox_mismatch":       {Title: "Codex 的沙箱和预期不一样", Text: "Codex 不会接任务。点「复制诊断信息」发给帮你安装的人。"},
	"no_approval_request":    {Title: "没能停下来等确认", Text: "Codex 不会接任务。点「复制诊断信息」发给帮你安装的人。"},
	"usage_limit":            {Title: "账号的用量到上限了", Text: "等用量恢复后再试跑。"},
	"network_blocked":        {Title: "连不上 AI 服务", Text: "请求在到达 AI 服务之前被拦下了，通常是没走代理。AgentRelay 用的是 macOS 的系统代理：在代理软件里打开「设置为系统代理」，再试一次。"},
	"turn_failed":            {Title: "试跑没有完成", Text: "AI 助手报了错。再试一次；还是不行，点「复制诊断信息」。"},
	"claude_start":           {Title: "Claude Code 没能启动", Text: "再试一次；还是不行，点「复制诊断信息」。"},
	"claude_exited":          {Title: "Claude Code 中途退出了", Text: "再试一次；还是不行，点「复制诊断信息」。"},
	"protocol_error":         {Title: "Claude Code 的回应看不懂", Text: "可能是 Claude Code 升级后改了格式。点「复制诊断信息」发给帮你安装的人。"},
	"run_failed":             {Title: "试跑没有完成", Text: "再试一次；还是不行，点「复制诊断信息」。"},
}

// withFixes fills in Fix for failed items that have none.
func withFixes(r Result, exec string) Result {
	out := r
	out.Items = append([]Item(nil), r.Items...)
	for i := range out.Items {
		it := &out.Items[i]
		if it.Status != Fail || it.Fix != nil {
			continue
		}
		f, ok := claudeReasons[it.Code]
		if exec != Claude || !ok {
			f, ok = reasons[it.Code]
		}
		if !ok {
			f = Fix{Title: "没通过", Text: "再检查一次；还是不行，点「复制诊断信息」发给帮你安装的人。"}
		}
		if exec != "" {
			f.Title = strings.ReplaceAll(f.Title, "没找到", "没找到 "+displayName(exec))
		}
		it.Fix = &f
	}
	return out
}

// claudeReasons are the reasons whose words differ for Claude Code.
var claudeReasons = map[string]Fix{
	"version_unverified":  {Title: "这个版本的 Claude Code 还没经过验证", Text: "AgentRelay 需要 " + claude.MinVersion + " 或同一系列更新的版本。Claude Code 会自己升级；跨了大版本的话，等 AgentRelay 更新后再用。"},
	"config_mismatch":     {Title: "Claude Code 的配置没核对上", Text: "启动后的工具、沙箱或确认方式和 AgentRelay 要求的不一样，所以不会接任务。点「复制诊断信息」发给帮你安装的人。"},
	"no_approval_request": {Title: "AI 的动作没有先经过 AgentRelay", Text: "Claude Code 不会接任务。点「复制诊断信息」发给帮你安装的人。"},
}

// pauseText is the reason of a paused line in everyday words.
var pauseText = map[string]string{
	"login_expired":          "AI 助手的登录过期了",
	"version_unverified":     "AI 助手的版本太旧",
	"guard_selfcheck_failed": "安全检查没通过",
	"config_check_failed":    "配置检查没通过",
	"dependency_missing":     "缺少需要的程序（可能被安全软件隔离了）",
}
