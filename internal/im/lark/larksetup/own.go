package larksetup

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/im/lark"
	"agentrelay/internal/setup"
)

// 「用我已经有的 Lark 应用」 (ModeOwn): the owner pastes an app's App ID and
// App Secret, AgentRelay connects with them at once and checks what the
// app's credentials can show (verification/probes.md P47): the
// credentials, the connection, the bot ability and the three scopes. The
// event and callback subscriptions and the publishing cannot be asked;
// they are 「发消息时确认」 and the third screen's first message proves them.

// ModeOwn is the mode of an app the owner already has.
const ModeOwn = "own"

const (
	stepOwn = "lo-own"
	doneOwn = "own"
)

// Scopes the app needs, each with the alternatives that cover it.
var neededScopes = []struct {
	name string
	alt  []string
}{
	{"im:message.p2p_msg:readonly", nil},
	{"im:message:send_as_bot", []string{"im:message"}},
	{"im:resource", nil},
}

var ownLabels = [][2]string{{"cred", "App ID 和 Secret 对得上，是 Lark 国际版的应用"}, {"online", "已经连上 Lark"},
	{"bot", "应用里有机器人"}, {"scopes", "开了 3 个权限"}, {"events", "订阅了收消息和按钮事件"}, {"publish", "已发布，你在可用范围里"}}

func ownStep(app string) setup.Step {
	return setup.Step{ID: stepOwn, Title: "用已有的应用", Heading: "用我已经有的 Lark 应用", Widget: "own",
		Why:  "只要 App ID 和 App Secret。AgentRelay 当场连上并逐项检查，只把缺的列出来。一个应用只能给一个程序用：别的程序（例如以前的桥接）也连着它时，Lark 会把消息随机发给其中一个，AgentRelay 会漏收。",
		Link: &setup.Link{Label: "打开开发者后台", URL: consoleURL(app, "baseinfo")},
		Form: []setup.Field{{Name: "app_id", Label: "App ID", Placeholder: "cli_ 开头"},
			{Name: "app_secret", Label: "App Secret", Placeholder: "贴进来就行，页面不会再显示", Secret: true,
				Keychain: &setup.KeychainRef{Service: lark.KeychainService, Account: pendingAccount}}},
		Check: "再查一次", OK: "已经连上你的应用。",
		Adv: "在 `open.larksuite.com` 用凭据换 `tenant_access_token`（飞书的应用在这里换不到，也不会把凭据发到飞书的域名），再建长连接；机器人能力用 `bot/v3/info` 查，权限用 `application/v6/scopes` 查。事件订阅、回调订阅、发布状态和可用范围用应用凭据查不到，第 3 步收到你的消息时就说明没问题。密钥只存在这台 Mac 上 AgentRelay 的数据目录里。"}
}

// ownView is the step with its state; the caller holds p.mu.
func (p *Provider) ownView() setup.ChannelStep {
	cs := setup.ChannelStep{Step: ownStep(p.st.AppID), Done: p.st.AppID != "" && p.st.Done[doneOwn] != 0}
	d := map[string]any{"app_id": p.st.AppID}
	if p.cfg.OldBridgeApp != "" {
		d["old_bridge"] = p.cfg.OldBridgeApp
		if p.st.AppID == "" || p.st.AppID == p.cfg.OldBridgeApp {
			d["prefill"] = p.cfg.OldBridgeApp
		}
	}
	cs.Data = d
	if p.st.AppID == "" {
		cs.Check = ""
	}
	return cs
}

// submitOwn takes the form: the credentials go where 「填写 App ID 和
// Secret」 puts them, then the whole list is checked.
func (p *Provider) submitOwn(ctx context.Context, values map[string]string) (setup.Result, error) {
	app := strings.TrimSpace(values["app_id"])
	if !validAppID(app) {
		r := chainResult(ownLabels, 0, setup.Fail, "bad_app_id")
		r.Items[0].Fix = &setup.Fix{Title: "App ID 不对", Text: "App ID 以 cli_ 开头，在开发者后台应用的「凭证与基础信息」里复制。"}
		return r, nil
	}
	sec, err := p.secrets.Get(lark.KeychainService, pendingAccount)
	sec = strings.TrimSpace(sec)
	if err != nil || sec == "" {
		r := chainResult(ownLabels, 0, setup.Fail, CodeSecretMissing)
		r.Items[0].Fix = &setup.Fix{Title: "没读到 App Secret", Text: "再贴一次 App Secret，点「连上并检查」。"}
		return r, nil
	}
	switch err := p.ch.CheckCredentials(ctx, app, sec); {
	case errors.Is(err, lark.ErrBadCredentials):
		return badOwnCredentials(app), nil
	case err != nil:
		r := chainResult(ownLabels, 0, setup.Fail, CodeNetwork)
		r.Items[0].Fix = &setup.Fix{Title: "连不上 Lark", Text: "检查网络后再点「连上并检查」。"}
		return r, nil
	}
	if err := p.secrets.Set(lark.KeychainService, app, sec); err != nil {
		r := chainResult(ownLabels, 0, setup.Fail, CodeKeychain)
		r.Items[0].Fix = &setup.Fix{Title: "密钥没能保存", Text: "AgentRelay 的数据目录写不进去（磁盘满了，或者权限被改过）。处理好后再贴一次。"}
		return r, nil
	}
	_ = p.secrets.Delete(lark.KeychainService, pendingAccount)
	p.mu.Lock()
	old := p.st.AppID
	if old != app || p.st.mode() != ModeOwn {
		p.cancelScanLocked()
		p.setApp(ModeOwn, app, "", "")
	}
	p.mu.Unlock()
	if old != "" && old != app {
		p.ch.Release(old)
	}
	if r, busy := p.bridgeBusy(ctx, app); busy {
		return p.ownDone(r), nil
	}
	p.ch.Hold(app, sec)
	p.waitOnline(ctx, app)
	return p.checkOwn(ctx), nil
}

// badOwnCredentials: Lark international refuses them. Which of the two
// reasons cannot be told without sending them to Feishu, which AgentRelay
// does not do, so both are written.
func badOwnCredentials(app string) setup.Result {
	r := chainResult(ownLabels, 0, setup.Fail, CodeCredentials)
	r.Items[0].Fix = &setup.Fix{Title: "Lark 不认这个 App ID 和 App Secret",
		Text: "有两种可能：App Secret 不对，到「凭证与基础信息」重新复制，注意别多复制空格；或者这是飞书的应用（在 open.feishu.cn 建的），AgentRelay 只支持 Lark 国际版，请到 open.larksuite.com 新建一个，或者改成「新建一个机器人」。",
		URL:  consoleURL(app, "baseinfo"), Button: "改成新建一个机器人", Action: "mode_new"}
	return r
}

// waitOnline waits a few seconds for the app's long connection.
func (p *Provider) waitOnline(ctx context.Context, app string) {
	deadline := time.NewTimer(onlineWait)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for !p.ch.Status(app).Online() {
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-tick.C:
		}
	}
}

// checkOwn checks the app: credentials and connection (checkApp), the bot,
// the scopes; the subscriptions and the publishing are Later.
func (p *Provider) checkOwn(ctx context.Context) setup.Result {
	p.mu.Lock()
	app := p.st.AppID
	p.mu.Unlock()
	if app == "" {
		r := chainResult(ownLabels, 0, setup.Fail, CodeNoApp)
		r.Items[0].Fix = &setup.Fix{Title: "还没有凭据", Text: "在上面填 App ID 和 App Secret，点「连上并检查」。"}
		return r
	}
	sec, err := p.secrets.Get(lark.KeychainService, app)
	if err != nil || sec == "" {
		r := chainResult(ownLabels, 0, setup.Fail, CodeSecretMissing)
		r.Items[0].Fix = &setup.Fix{Title: "读不到密钥", Text: "这台 Mac 上没有这个应用的密钥了，再贴一次 App Secret。"}
		return p.ownDone(r)
	}
	if r, busy := p.bridgeBusy(ctx, app); busy {
		return p.ownDone(r)
	}
	if !p.ch.Status(app).Online() {
		// Not connected yet (for example the earlier bridge just
		// stopped): connect and wait a little, as Submit does.
		p.ch.Hold(app, sec)
		p.waitOnline(ctx, app)
	}
	r := setup.Result{}
	base := p.checkApp(ctx, [][2]string{ownLabels[0], ownLabels[1]}, 0)
	r.Items = append(r.Items, base.Items...)
	if f := base.Failure(); f != nil {
		if f.Code == CodeCredentials {
			return p.ownDone(badOwnCredentials(app))
		}
		r.Items = append(r.Items, chainResult(ownLabels[2:], 0, setup.Todo, "").Items...)
		for i := 2; i < len(r.Items); i++ {
			r.Items[i].Status = setup.Todo
		}
		return p.ownDone(r)
	}
	bot := p.botItem(ctx, app, sec, ownLabels[2], "再查一次")
	scopes := p.scopesItem(ctx, app, sec, ownLabels[3], "再查一次")
	events := setup.Item{ID: ownLabels[4][0], Label: ownLabels[4][1], Status: setup.Later,
		Detail: "用应用凭据查不到；要订阅 `im.message.receive_v1` 和回调 `card.action.trigger`（长连接）"}
	publish := setup.Item{ID: ownLabels[5][0], Label: ownLabels[5][1], Status: setup.Later, Detail: "用应用凭据查不到"}
	r.Items = append(r.Items, bot, scopes, events, publish)
	if p.cfg.OldBridgeApp != "" && p.cfg.OldBridgeApp == app {
		r.Note = "old_bridge"
		r.Items = append(r.Items, p.bridgeItem(ctx))
	}
	return p.ownDone(r)
}

// bridgeLabel is the item of the earlier bridge, listed when its App ID is
// the one being used.
var bridgeLabel = [2]string{"old_bridge", "以前的桥接已经停了，没有别的程序连着这个应用"}

// bridgeBusy: the app is the earlier bridge's and the bridge runs. The
// connection is let go (Lark would share the messages between the two,
// P48) and the result asks to stop the bridge or create a new bot.
func (p *Provider) bridgeBusy(ctx context.Context, app string) (setup.Result, bool) {
	if p.cfg.OldBridgeApp == "" || p.cfg.OldBridgeApp != app || p.cfg.OldBridgeRunning == nil {
		return setup.Result{}, false
	}
	proc, err := p.cfg.OldBridgeRunning(ctx)
	if err != nil || !proc.Running {
		return setup.Result{}, false
	}
	p.ch.Release(app)
	r := chainResult(ownLabels, -1, setup.Todo, "")
	r.Note = "old_bridge"
	r.Items = append([]setup.Item{busyItem(proc)}, r.Items...)
	return r, true
}

func busyItem(proc setup.OldBridgeProc) setup.Item {
	it := setup.Item{ID: bridgeLabel[0], Label: bridgeLabel[1], Status: setup.Fail, Code: "old_bridge_running"}
	it.Fix = &setup.Fix{Title: "以前的桥接还开着",
		Text:   "它也连着这个应用，两边同时连着时 Lark 会把消息随机分给其中一个，AgentRelay 会漏收。二选一：在「终端」里运行下面这条命令停掉以前的桥接，再点「再查一次」；或者不停它，改成新建一个机器人。",
		Button: "改成新建一个机器人", Action: "mode_new"}
	if proc.Stop != "" {
		it.Fix.Copy = []string{proc.Stop}
	}
	return it
}

// bridgeItem is the earlier bridge's item once the checks ran: stopped, or
// Later when it could not be told.
func (p *Provider) bridgeItem(ctx context.Context) setup.Item {
	it := setup.Item{ID: bridgeLabel[0], Label: bridgeLabel[1], Status: setup.Pass}
	if p.cfg.OldBridgeRunning == nil {
		it.Status, it.Detail = setup.Later, "请确认以前的桥接已经停了"
		return it
	}
	switch proc, err := p.cfg.OldBridgeRunning(ctx); {
	case err != nil:
		it.Status, it.Detail = setup.Later, "没查到以前的桥接是不是还开着，请确认它已经停了"
	case proc.Running:
		return busyItem(proc)
	}
	return it
}

// botItem asks the platform for the app's bot (bot/v3/info, P47); again
// is the step's check button for the fix.
func (p *Provider) botItem(ctx context.Context, app, sec string, label [2]string, again string) setup.Item {
	bot := setup.Item{ID: label[0], Label: label[1], Status: setup.Pass}
	switch b, err := p.ch.AppBot(ctx, app, sec); {
	case errors.Is(err, lark.ErrNoBot), err == nil && !b.Active:
		bot.Status, bot.Code = setup.Fail, "no_bot"
		bot.Fix = &setup.Fix{Title: "应用里还没有机器人", Text: "在开发者后台打开这个应用，在「添加应用能力」里加上「机器人」，再发布一个新版本。",
			URL: consoleURL(app, "")}
	case err != nil:
		bot.Status, bot.Code = setup.Fail, CodeNetwork
		bot.Fix = &setup.Fix{Title: "没查到机器人", Text: "连 Lark 时出错了，点「" + again + "」。"}
	default:
		bot.Detail = "机器人名字：" + b.Name
		p.mu.Lock()
		if p.botNames == nil {
			p.botNames = map[string]string{}
		}
		p.botNames[app] = b.Name
		p.mu.Unlock()
	}
	return bot
}

// scopesItem asks the platform for the app's scopes (application/v6/scopes,
// P47) and lists the missing ones; a failed query is Later.
func (p *Provider) scopesItem(ctx context.Context, app, sec string, label [2]string, again string) setup.Item {
	scopes := setup.Item{ID: label[0], Label: label[1], Status: setup.Pass}
	granted, err := p.ch.AppScopes(ctx, app, sec)
	if err != nil {
		scopes.Status, scopes.Code = setup.Later, ""
		scopes.Detail = "权限列表没查到（" + err.Error() + "），发消息时确认"
		return scopes
	}
	var missing []string
	for _, n := range neededScopes {
		ok := granted[n.name]
		for _, a := range n.alt {
			ok = ok || granted[a]
		}
		if !ok {
			missing = append(missing, n.name)
		}
	}
	if len(missing) > 0 {
		scopes.Status, scopes.Code = setup.Fail, "scopes_missing"
		scopes.Label = label[1] + "（还差 " + strconv.Itoa(len(missing)) + " 个）"
		scopes.Fix = &setup.Fix{Title: "还差 " + strconv.Itoa(len(missing)) + " 个权限",
			Text: "到「权限管理」搜索开通下面的权限，再在「版本管理与发布」发布一个新版本，然后点「" + again + "」。", URL: consoleURL(app, "auth"), Copy: missing}
	}
	return scopes
}

// ownDone records whether the list has no failure.
func (p *Provider) ownDone(r setup.Result) setup.Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	online := false
	for _, it := range r.Items {
		online = online || it.ID == "online" && it.Status == setup.Pass
	}
	if r.Failure() == nil && p.st.AppID != "" && online {
		if p.st.Done[doneOwn] == 0 {
			p.confirm(doneOwn)
		}
	} else if p.st.Done[doneOwn] != 0 {
		delete(p.st.Done, doneOwn)
		p.save()
	}
	return r
}
