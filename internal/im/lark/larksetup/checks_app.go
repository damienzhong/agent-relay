package larksetup

import (
	"context"
	"errors"
	"strings"
	"time"

	"agentrelay/internal/im/lark"
	"agentrelay/internal/setup"
)

var credLabels = [][2]string{{"cred", "凭据有效"}, {"brand", "是 Lark 国际版"}, {"bot", "已添加机器人能力"}, {"scopes", "三项权限已开通"},
	{"online", "和 Lark 的连接已建立，保持在线"}}

// onlineWait is how long Submit waits for the new connection.
var onlineWait = 8 * time.Second

// checkCred is the credential step's check: the credentials, the brand
// (they work on open.larksuite.com), the bot ability and the scopes (asked
// with the app's credentials, P47) and the connection.
func (p *Provider) checkCred(ctx context.Context) setup.Result {
	p.mu.Lock()
	app, existing := p.st.AppID, p.st.mode() == ModeExisting
	p.mu.Unlock()
	if !existing || app == "" {
		r := chainResult(credLabels, 0, setup.Fail, CodeNoApp)
		r.Items[0].Fix = &setup.Fix{Title: "还没有凭据", Text: "在上面填 App ID 和 App Secret，点「保存」。"}
		return r
	}
	r := p.checkApp(ctx, credLabels, 0)
	if r.Items[1].Status != setup.Pass {
		return r
	}
	sec, err := p.secrets.Get(lark.KeychainService, app)
	if err != nil || sec == "" {
		return r
	}
	r.Items[2] = p.botItem(ctx, app, sec, credLabels[2], "重新检查")
	r.Items[3] = p.scopesItem(ctx, app, sec, credLabels[3], "重新检查")
	return r
}

// validAppID reports whether s looks like a Lark App ID.
func validAppID(s string) bool {
	if !strings.HasPrefix(s, "cli_") || len(s) < 8 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

// Submit takes the credential form: the App ID, and the App Secret the
// page has just written to the secret file's pending account. The credentials
// are checked on the Lark international domain, the secret moves to the
// app's account, the app becomes the one being configured and its long
// connection starts; the result waits a few seconds for 「连接在线」.
func (p *Provider) Submit(ctx context.Context, step string, values, _ map[string]string) (setup.Result, error) {
	if step == stepOwn {
		return p.submitOwn(ctx, values)
	}
	if step != stepCred {
		return setup.Result{}, setup.ErrUnknownStep
	}
	app := strings.TrimSpace(values["app_id"])
	if !validAppID(app) {
		r := chainResult(credLabels, 0, setup.Fail, "bad_app_id")
		r.Items[0].Fix = &setup.Fix{Title: "App ID 不对", Text: "App ID 以 cli_ 开头，在「凭证与基础信息」里复制。"}
		return r, nil
	}
	sec, err := p.secrets.Get(lark.KeychainService, pendingAccount)
	sec = strings.TrimSpace(sec)
	if err != nil || sec == "" {
		r := chainResult(credLabels, 0, setup.Fail, CodeSecretMissing)
		r.Items[0].Fix = &setup.Fix{Title: "没读到 App Secret", Text: "再贴一次 App Secret，点「保存」。"}
		return r, nil
	}
	switch err := p.ch.CheckCredentials(ctx, app, sec); {
	case errors.Is(err, lark.ErrBadCredentials):
		r := chainResult(credLabels, 0, setup.Fail, CodeCredentials)
		r.Items[0].Fix = &setup.Fix{Title: "App ID 或 App Secret 不对",
			Text: "回到「凭证与基础信息」重新复制，注意不要多复制空格。飞书的应用在这里用不了，一期只支持 Lark 国际版。"}
		return r, nil
	case err != nil:
		r := chainResult(credLabels, 0, setup.Fail, CodeNetwork)
		r.Items[0].Fix = &setup.Fix{Title: "连不上 Lark", Text: "检查网络后再点「保存」。"}
		return r, nil
	}
	if err := p.secrets.Set(lark.KeychainService, app, sec); err != nil {
		r := chainResult(credLabels, 0, setup.Fail, CodeKeychain)
		r.Items[0].Fix = &setup.Fix{Title: "密钥没能保存", Text: "AgentRelay 的数据目录写不进去（磁盘满了，或者权限被改过）。处理好后再贴一次。"}
		return r, nil
	}
	_ = p.secrets.Delete(lark.KeychainService, pendingAccount)
	p.mu.Lock()
	if p.st.AppID != app || p.st.mode() != ModeExisting {
		p.cancelScanLocked()
		p.setApp(ModeExisting, app, "", "")
	}
	p.mu.Unlock()
	p.ch.Hold(app, sec)
	deadline := time.NewTimer(onlineWait)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for !p.ch.Status(app).Online() {
		select {
		case <-ctx.Done():
			return p.checkCred(ctx), nil
		case <-deadline.C:
			return p.checkCred(ctx), nil
		case <-tick.C:
		}
	}
	return p.checkCred(ctx), nil
}

var eventLabels = [][2]string{{"online", "连接在线"}, {"subscribed", "事件和回调已订阅"}}

// checkEvent: the connection must be online (the platform checks it when
// the subscription is saved); the subscription itself is recorded (P26).
func (p *Provider) checkEvent(ctx context.Context) setup.Result {
	p.mu.Lock()
	app := p.st.AppID
	p.mu.Unlock()
	if app == "" {
		r := chainResult(eventLabels, 0, setup.Fail, CodeNoApp)
		r.Items[0].Fix = &setup.Fix{Title: "还没有连接", Text: "先在上一步贴好凭据。", Jump: key(stepCred)}
		return r
	}
	st := p.ch.Status(app)
	if !st.Online() {
		code := CodeNotOnline
		if st.State == lark.StateFailed && st.Code == lark.ConnBadCredentials {
			code = CodeCredentials
		}
		r := chainResult(eventLabels, 0, setup.Fail, code)
		r.Items[0].Fix = &setup.Fix{Title: "保存失败：Lark 没检测到连接",
			Text: "保持这个页面打开，等「连接在线」显示 ✓ 后，回 Lark 再点一次「保存」。", Jump: key(stepCred)}
		return r
	}
	p.mu.Lock()
	p.confirm(doneEvent)
	p.mu.Unlock()
	r := chainResult(eventLabels, 1, setup.Recorded, "")
	r.Items[1].Detail = "订阅情况用应用凭据查不到，只记录你的确认；到验证码那一步收到消息就说明订阅好了"
	return r
}

// checkPublish records the owner's confirmation (the version state cannot
// be asked, P47), or waits while the owner said it is under review.
func (p *Provider) checkPublish() setup.Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.st.Review != 0 && p.st.Done[donePublish] == 0 {
		return setup.Result{Items: []setup.Item{{ID: "published", Label: "已经发布，可以使用", Status: setup.Waiting,
			Detail: "你说版本正在等管理员审核；通过后点「审核通过了」"}}}
	}
	p.confirm(donePublish)
	return setup.Result{Items: []setup.Item{{ID: "published", Label: "已经发布，可以使用", Status: setup.Recorded,
		Detail: "发布状态用应用凭据查不到，只记录你的确认；发验证码时收到消息就说明能用了"}}}
}

// checkMenu: the configuration is recorded; a menu click of a bound owner
// seen since is shown too (P25: the template cannot carry the menu).
func (p *Provider) checkMenu() setup.Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.confirm(doneMenu)
	click := setup.Item{ID: "click", Label: "收到你在菜单里的点击", Status: setup.Recorded,
		Detail: "还没收到点击；菜单发布后几分钟才出现，点一下「状态」就能看到回复"}
	if !p.menuSeen.IsZero() {
		click.Status, click.Detail = setup.Pass, "收到时间 "+p.menuSeen.In(p.loc).Format("15:04:05")
	}
	return setup.Result{Items: []setup.Item{{ID: "configured", Label: "菜单已配置", Status: setup.Recorded}, click}}
}

// cancelScanLocked stops a registration in progress; the caller holds p.mu.
func (p *Provider) cancelScanLocked() {
	if p.scan != nil && p.scan.cancel != nil {
		p.scan.cancel()
	}
	p.scan = nil
}

// Act runs a step's extra buttons: switching between the scan and an
// existing app, a new QR code, a new scan, and the publish confirmations.
func (p *Provider) Act(ctx context.Context, step, action string) error {
	switch {
	case action == "mode_new" || action == "mode_own":
		// The page's choice 「新建一个机器人」 / 「用我已经有的 Lark 应用」.
		mode := ModeScan
		if action == "mode_own" {
			mode = ModeOwn
		}
		p.mu.Lock()
		cur := p.st.mode()
		if cur == mode || (mode == ModeScan && cur == ModeExisting) {
			p.mu.Unlock()
			return nil // 手动创建 is part of 「新建一个机器人」
		}
		p.cancelScanLocked()
		old := p.st.AppID
		p.setApp(mode, "", "", "")
		p.mu.Unlock()
		if old != "" {
			p.ch.Release(old)
		}
		return nil
	case action == "existing" && step == stepScan, action == "existing" && step == stepCodeScan:
		p.mu.Lock()
		p.cancelScanLocked()
		old := p.st.AppID
		p.setApp(ModeExisting, "", "", "")
		p.mu.Unlock()
		if old != "" {
			p.ch.Release(old)
		}
		return nil
	case action == "scan" && step == stepApp:
		p.mu.Lock()
		old := p.st.AppID
		p.setApp(ModeScan, "", "", "")
		p.mu.Unlock()
		if old != "" {
			p.ch.Release(old)
		}
		return nil
	case action == "stop_bridge" && step == stepOwn:
		// 「帮我停掉旧桥接」: stop it, then the page's 「再查一次」 connects.
		if p.cfg.StopOldBridge == nil {
			return setup.ErrWorkspace{Reason: "停不了以前的桥接，在「终端」里运行页面上的命令"}
		}
		if err := p.cfg.StopOldBridge(ctx); err != nil {
			p.logf("stop the earlier bridge: %v", err)
			return setup.ErrWorkspace{Reason: "没能停掉以前的桥接，在「终端」里运行页面上的命令"}
		}
		return nil
	case action == "regen" && step == stepScan:
		p.startScan(ctx)
		return nil
	case action == "rescan" && step == stepScan:
		p.mu.Lock()
		old := p.st.AppID
		p.cancelScanLocked()
		p.setApp(ModeScan, "", "", "")
		p.mu.Unlock()
		if old != "" {
			p.ch.Release(old)
		}
		return nil
	case action == "done" && step == stepApp:
		p.mu.Lock()
		p.confirm(doneApp)
		p.mu.Unlock()
		return nil
	case action == "skip" && step == stepPublishScan, action == "approved" && (step == stepPublishScan || step == stepPublish):
		p.mu.Lock()
		p.confirm(donePublish)
		p.mu.Unlock()
		return nil
	case action == "review" && (step == stepPublishScan || step == stepPublish):
		p.mu.Lock()
		p.st.Review = p.now().UnixMilli()
		p.save()
		p.mu.Unlock()
		return nil
	}
	return errors.New("larksetup: unknown action")
}
