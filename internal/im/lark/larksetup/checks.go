package larksetup

import (
	"context"
	"errors"
	"time"

	"agentrelay/internal/im/lark"
	"agentrelay/internal/secret"
	"agentrelay/internal/setup"
)

// Check is the check function of a step (the check button, 「我已完成，
// 检查一下」 and the poller of waiting items).
func (p *Provider) Check(ctx context.Context, step string) (setup.Result, error) {
	switch step {
	case stepScan:
		return p.checkScan(ctx), nil
	case stepPublishScan, stepPublish:
		return p.checkPublish(), nil
	case stepCodeScan, stepCode:
		return p.checkBind(), nil
	case stepApp:
		p.mu.Lock()
		p.confirm(doneApp)
		p.mu.Unlock()
		return setup.Result{Items: []setup.Item{{ID: "app", Label: "应用已准备好", Status: setup.Recorded,
			Detail: "凭据还没贴，查不了；下一步检查（P26）"}}}, nil
	case stepCred:
		return p.checkCred(ctx), nil
	case stepEvent:
		return p.checkEvent(ctx), nil
	case stepMenu:
		return p.checkMenu(), nil
	}
	return setup.Result{}, setup.ErrUnknownStep
}

var scanLabels = [][2]string{{"created", "机器人已创建"}, {"brand", "是 Lark 国际版，不是飞书"}, {"keychain", "密钥已存进钥匙串"},
	{"online", "和 Lark 的连接已建立"}}

// checkScan starts the device registration when none is running (the
// first click, or after a failure was shown), reports a running one as
// waiting and an ended one's outcome; once the app exists it checks the
// secret and the connection.
func (p *Provider) checkScan(ctx context.Context) setup.Result {
	p.mu.Lock()
	scanned := p.st.mode() == ModeScan && p.st.AppID != ""
	sc := p.scan
	start := !scanned && (sc == nil || sc.done && (sc.code == "" || sc.reported))
	p.mu.Unlock()
	if scanned {
		return p.checkApp(ctx, scanLabels, 2)
	}
	if start {
		p.startScan(ctx)
	}
	p.mu.Lock()
	sc = p.scan
	scanned = p.st.mode() == ModeScan && p.st.AppID != ""
	if !scanned && sc != nil && sc.done && sc.code != "" {
		sc.reported = true
		r := scanFailure(sc.code, sc.detail)
		p.mu.Unlock()
		return r
	}
	p.mu.Unlock()
	if scanned {
		return p.checkApp(ctx, scanLabels, 2)
	}
	r := chainResult(scanLabels, 0, setup.Waiting, "")
	p.mu.Lock()
	stuck := sc == nil || sc.image == "" && time.Since(sc.started) >= qrWait
	if stuck && sc != nil {
		// The accounts domain does not answer the registration's begin:
		// stop it, so the next check starts anew.
		sc.cancel()
		sc.done, sc.code, sc.reported = true, CodeNetwork, true
	}
	p.mu.Unlock()
	if stuck {
		r = chainResult(scanLabels, 0, setup.Fail, CodeNetwork)
		r.Items[0].Fix = &setup.Fix{Title: "二维码没有生成", Text: "连不上 Lark 的授权服务。检查网络后点「重新检查」。"}
		r.Items[0].Detail = "registration begin did not answer in time"
	}
	return r
}

func scanFailure(code, detail string) setup.Result {
	at := 0
	fix := &setup.Fix{}
	switch code {
	case CodeQRExpired:
		fix.Title, fix.Text = "二维码已过期", "10 分钟内没有确认。点「重新检查」会生成新的二维码，再扫一次。"
	case CodeScanDenied:
		fix.Title, fix.Text = "你在手机上拒绝了创建", "点「重新检查」重新扫码。如果手机上提示公司不允许成员创建应用，请联系 Lark 管理员，或者改为创建或选择应用。"
		fix.Button, fix.Action = "改为创建或选择应用", "existing"
	case CodeWrongBrand:
		at = 1
		fix.Title, fix.Text = "这是飞书账号", "一期只支持 Lark 国际版。请用 Lark 账号重新扫码（点「重新检查」）。刚建的飞书应用可以在飞书开发者后台删掉。"
	case CodeKeychain:
		at = 2
		fix.Title, fix.Text = "密钥没能存进钥匙串", "先在「钥匙串访问」里删掉服务名为 agentrelay.lark 的旧条目，再点「重新检查」重新扫码。"
	case CodeNetwork:
		fix.Title, fix.Text = "连不上 Lark", "检查网络后点「重新检查」，会生成新的二维码。"
	default:
		fix.Title, fix.Text = "没能创建机器人", "点「重新检查」再扫一次，或者改为创建或选择应用。"
		fix.Button, fix.Action = "改为创建或选择应用", "existing"
	}
	r := chainResult(scanLabels, at, setup.Fail, code)
	r.Items[at].Fix, r.Items[at].Detail = fix, detail
	return r
}

// checkApp checks the app being configured: its secret in the keychain,
// the credentials on the Lark international domain and the long
// connection. labels are the step's items; the keychain item is at
// keychainAt, the connection last.
func (p *Provider) checkApp(ctx context.Context, labels [][2]string, keychainAt int) setup.Result {
	p.mu.Lock()
	app := p.st.AppID
	p.mu.Unlock()
	sec, err := p.secrets.Get(lark.KeychainService, app)
	if err != nil || sec == "" {
		code, text := CodeSecretMissing, "钥匙串里没有这个机器人的密钥了。重新扫码，或改为创建或选择应用贴上凭据。"
		if errors.Is(err, secret.ErrAccessDenied) {
			code, text = CodeSecretLocked, "钥匙串里的密钥是别的程序写的（例如重新构建前的开发包）。先在「钥匙串访问」里删掉服务名为 agentrelay.lark 的条目，再重新扫码或贴凭据。"
		}
		r := chainResult(labels, keychainAt, setup.Fail, code)
		r.Items[keychainAt].Fix = &setup.Fix{Title: "读不到密钥", Text: text}
		return r
	}
	p.ch.Hold(app, sec)
	st := p.ch.Status(app)
	if !st.Online() {
		switch err := p.ch.CheckCredentials(ctx, app, sec); {
		case errors.Is(err, lark.ErrBadCredentials):
			r := chainResult(labels, 0, setup.Fail, CodeCredentials)
			r.Items[0].Fix = &setup.Fix{Title: "凭据不能用了", Text: "Lark 不认这个 App ID 和 App Secret（应用被删了，或者密钥重置过）。重新扫码，或改为创建或选择应用贴上新的凭据。"}
			return r
		case err != nil:
			r := chainResult(labels, len(labels)-1, setup.Fail, CodeNetwork)
			r.Items[len(labels)-1].Fix = &setup.Fix{Title: "连不上 Lark", Text: "检查网络后点「重新检查」。"}
			return r
		}
	}
	last := len(labels) - 1
	r := chainResult(labels, last, setup.Pass, "")
	r.Items[0].Detail = "App ID " + app
	switch {
	case st.Online():
	case st.State == lark.StateFailed && st.Code == lark.ConnBadCredentials:
		r.Items[last].Status, r.Items[last].Code = setup.Fail, CodeCredentials
		r.Items[last].Fix = &setup.Fix{Title: "Lark 不接受这个应用的连接", Text: "凭据不对，或应用被停用了。检查开发者后台里的应用状态后点「重新检查」。"}
	case st.State == lark.StateFailed && st.Code == lark.ConnRefused:
		r.Items[last].Status, r.Items[last].Code = setup.Fail, CodeConnRefused
		r.Items[last].Fix = &setup.Fix{Title: "Lark 拒绝了长连接", Text: "检查应用已添加机器人能力、版本已发布，然后点「重新检查」。"}
	default:
		r.Items[last].Status = setup.Waiting
		r.Items[last].Detail = "正在连接 Lark（" + st.State + " " + st.Code + "）"
	}
	return r
}
