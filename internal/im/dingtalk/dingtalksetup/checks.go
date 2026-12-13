package dingtalksetup

import (
	"context"
	"errors"
	"strings"
	"time"

	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/setup"
)

// Check failure codes (Item.Code).
const (
	CodeNoApp          = "no_app"          // no credentials yet: the credential step first
	CodeBadClientID    = "bad_client_id"   // not the shape of a Client ID
	CodeSecretMissing  = "secret_missing"  // the secret is not in the secret file
	CodeKeychain       = "keychain_failed" // the secret could not be stored in the secret file
	CodeCredentials    = "bad_credentials" // the platform refuses the Client ID and Client Secret
	CodeNetwork        = "network"         // the platform did not answer
	CodeConnRefused    = "connection_refused"
	CodeNoPermission   = "no_permission" // the owner cannot create apps yet
	CodeAppNotAnswered = "not_answered"  // the permission step has no answer yet
	CodeBadTemplate    = "bad_template"  // not the shape of a card template ID
)

// onlineWait is how long Submit waits for the new connection.
var onlineWait = 8 * time.Second

// Check is the check function of a step (the check button, 「我已完成，
// 检查一下」 and the poller of waiting items).
func (p *Provider) Check(ctx context.Context, step string) (setup.Result, error) {
	switch step {
	case stepPerm:
		return p.checkPerm(), nil
	case stepApp:
		p.mu.Lock()
		p.confirm(doneApp)
		p.mu.Unlock()
		return setup.Result{Items: []setup.Item{{ID: "app", Label: "应用已创建", Status: setup.Recorded,
			Detail: "还没有凭据，查不了；下一步贴好凭据后检查"}}}, nil
	case stepCred:
		return p.checkCred(ctx), nil
	case stepBot:
		p.mu.Lock()
		p.confirm(doneBot)
		p.mu.Unlock()
		return setup.Result{Items: []setup.Item{
			{ID: "bot", Label: "机器人能力已开启", Status: setup.Recorded, Detail: "用应用凭据查不到；发验证码时由真实消息确认"},
			{ID: "stream", Label: "消息接收模式是 Stream", Status: setup.Recorded, Detail: "查不到；到最后一步收到消息再确认"}}}, nil
	case stepPermset:
		return p.checkReview(donePermset, [][2]string{{"permission", "机器人发消息权限已开通"}},
			"你说权限正在等管理员审批；通过后点「审批通过了」",
			"权限状态用应用凭据查不到，只记录你的确认；「试一下」发卡片时会用到它"), nil
	case stepPub:
		return p.checkReview(donePublish, [][2]string{{"published", "已发布线上版本"}, {"visible", "可见范围包含你"}},
			"你说版本正在等管理员审核；通过后点「审核通过了」",
			"发布状态和可见范围用应用凭据查不到，只记录你的确认；发验证码时用消息里有没有员工 ID 判断"), nil
	case stepCard:
		return p.checkCard(), nil
	case stepCode:
		return p.checkBind(), nil
	}
	return setup.Result{}, setup.ErrUnknownStep
}

// checkCard reports the saved card template or 「先不用按钮」.
func (p *Provider) checkCard() setup.Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.st.CardTemplate != "":
		return setup.Result{Items: []setup.Item{{ID: "template", Label: "模板 ID 已保存", Status: setup.Recorded,
			Detail: "模板和权限用应用凭据查不到；「试一下」时点卡片上的「收到了」确认"}}}
	case p.st.Done[doneCard] != 0:
		return setup.Result{Items: []setup.Item{{ID: "template", Label: "先不用按钮", Status: setup.Recorded,
			Detail: "卡片上没有按钮，长按卡片回复"}}}
	}
	return setup.Result{Items: []setup.Item{{ID: "template", Label: "模板 ID", Status: setup.Todo}}}
}

// setTemplate saves the card template ("" for 「先不用按钮」) and gives it
// to the app's bindings already stored, so a change after binding takes
// effect with the next card.
func (p *Provider) setTemplate(ctx context.Context, tmpl string) error {
	p.mu.Lock()
	p.st.CardTemplate = tmpl
	p.confirm(doneCard)
	app := p.st.AppID
	p.mu.Unlock()
	if app == "" {
		return nil
	}
	_, err := p.cfg.DB.ExecContext(ctx, `UPDATE binding SET card_template_id = ? WHERE channel = ?
		AND (app_id = ? OR substr(app_id, 1, length(?) + 1) = ? || '/')`, tmpl, string(dingtalk.ID), app, app, app)
	return err
}

// validTemplate reports whether s has the shape of a card template ID:
// one word ending in .schema.
func validTemplate(s string) bool {
	return len(s) > len(".schema") && len(s) <= 128 && strings.HasSuffix(s, ".schema") && !strings.ContainsAny(s, " \t\r\n/")
}

// checkPerm reports the answer to the permission question.
func (p *Provider) checkPerm() setup.Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	it := setup.Item{ID: "permission", Label: "你有开发者权限", Status: setup.Recorded, Detail: "只记录你的回答"}
	switch p.st.Perm {
	case permNo:
		it.Status, it.Code = setup.Fail, CodeNoPermission
		it.Fix = &setup.Fix{Title: "还没有开发者权限", Text: "把上面这段话复制给钉钉管理员。管理员开好权限后，回到这一步点「能，我看到了「创建应用」」。"}
	case "":
		it.Status, it.Code = setup.Fail, CodeAppNotAnswered
		it.Fix = &setup.Fix{Title: "先选一项", Text: "在开发者后台看看有没有「创建应用」，再回来选。"}
	}
	return setup.Result{Items: []setup.Item{it}}
}

// checkReview records the owner's confirmation of a step the platform
// cannot be asked about, or waits while the owner said it is with an
// administrator.
func (p *Provider) checkReview(done string, labels [][2]string, waiting, recorded string) setup.Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.st.Review[done] != 0 && p.st.Done[done] == 0 {
		r := chainResult(labels, 0, setup.Waiting, "")
		r.Items[0].Detail = waiting
		return r
	}
	p.confirm(done)
	r := chainResult(labels, len(labels), setup.Pass, "")
	for i := range r.Items {
		r.Items[i].Status, r.Items[i].Detail = setup.Recorded, recorded
	}
	return r
}

var credLabels = [][2]string{{"cred", "凭据有效"}, {"online", "和钉钉的连接已建立"}}

// checkCred checks the app being configured: its secret in the secret file,
// the credentials (an access token, and the gateway's authFailed when the
// Stream connection is refused) and the Stream connection, reported apart.
func (p *Provider) checkCred(ctx context.Context) setup.Result {
	p.mu.Lock()
	app := p.st.AppID
	p.mu.Unlock()
	if app == "" {
		r := chainResult(credLabels, 0, setup.Fail, CodeNoApp)
		r.Items[0].Fix = &setup.Fix{Title: "还没有凭据", Text: "在上面填 Client ID 和 Client Secret，点「保存」。"}
		return r
	}
	sec, err := p.secrets.Get(dingtalk.KeychainService, app)
	if err != nil || sec == "" {
		r := chainResult(credLabels, 0, setup.Fail, CodeSecretMissing)
		r.Items[0].Fix = &setup.Fix{Title: "读不到 Client Secret", Text: "这台 Mac 上没有这个应用的 Client Secret 了。再贴一次 Client ID 和 Client Secret。"}
		return r
	}
	p.ch.Hold(app, sec)
	st := p.ch.Status(app)
	if st.State == dingtalk.StateFailed && st.Code == dingtalk.ConnBadCredentials {
		r := chainResult(credLabels, 0, setup.Fail, CodeCredentials)
		r.Items[0].Fix = &setup.Fix{Title: "Client ID 或 Client Secret 不对", Text: "钉钉返回「鉴权失败」。回到「凭证与基础信息」重新复制，注意不要带空格。"}
		r.Items[0].Detail = "Stream 网关返回 authFailed"
		return r
	}
	if !st.Online() {
		switch err := p.ch.CheckCredentials(ctx, app, sec); {
		case errors.Is(err, dingtalk.ErrBadCredentials):
			r := chainResult(credLabels, 0, setup.Fail, CodeCredentials)
			r.Items[0].Fix = &setup.Fix{Title: "Client ID 或 Client Secret 不对", Text: "钉钉不认这组凭据（应用被删了，或者 Client Secret 重置过）。回到「凭证与基础信息」重新复制。"}
			return r
		case err != nil:
			r := chainResult(credLabels, 1, setup.Fail, CodeNetwork)
			r.Items[1].Fix = &setup.Fix{Title: "连不上钉钉", Text: "检查网络后点「重新检查」。"}
			return r
		}
	}
	r := chainResult(credLabels, 1, setup.Pass, "")
	r.Items[0].Detail = "Client ID " + app
	last := &r.Items[1]
	switch {
	case st.Online():
	case st.State == dingtalk.StateFailed && (st.Code == dingtalk.ConnRefused || st.Code == dingtalk.ConnServer):
		last.Status, last.Code = setup.Fail, CodeConnRefused
		last.Fix = &setup.Fix{Title: "钉钉没有接受 Stream 连接", Text: "检查开发者后台里应用的状态，稍后点「重新检查」。"}
		last.Detail = "Stream 网关：" + st.Code
	case st.State == dingtalk.StateFailed && st.Code == dingtalk.ConnNetwork:
		last.Status, last.Code = setup.Fail, CodeNetwork
		last.Fix = &setup.Fix{Title: "连不上钉钉的 Stream 网关", Text: "检查网络（公司电脑可能需要放行 api.dingtalk.com 和 wss-open-connection.dingtalk.com）后点「重新检查」。"}
	default:
		last.Status = setup.Waiting
		last.Detail = "正在连接钉钉（" + st.State + " " + st.Code + "）"
	}
	return r
}

// validClientID reports whether s looks like a Client ID: letters, digits,
// '_' and '-', 8 to 64 of them (internal apps' start with "ding").
func validClientID(s string) bool {
	if len(s) < 8 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// Submit takes the credential form: the Client ID, and the Client Secret
// the page has just written to the secret file's pending account. The
// credentials are checked with an access token request, the secret moves
// to the app's account, the app becomes the one being configured and its
// Stream connection starts; the result waits a few seconds for it.
func (p *Provider) Submit(ctx context.Context, step string, values, _ map[string]string) (setup.Result, error) {
	if step == stepCard {
		tmpl := strings.TrimSpace(values["template_id"])
		if !validTemplate(tmpl) {
			return setup.Result{Items: []setup.Item{{ID: "template", Label: "模板 ID", Status: setup.Fail, Code: CodeBadTemplate,
				Fix: &setup.Fix{Title: "模板 ID 不对", Text: "在卡片平台的模板列表里复制模板 ID，它以 .schema 结尾。"}}}}, nil
		}
		if err := p.setTemplate(ctx, tmpl); err != nil {
			return setup.Result{}, err
		}
		return p.checkCard(), nil
	}
	if step != stepCred {
		return setup.Result{}, setup.ErrUnknownStep
	}
	app := strings.TrimSpace(values["client_id"])
	if !validClientID(app) {
		r := chainResult(credLabels, 0, setup.Fail, CodeBadClientID)
		r.Items[0].Fix = &setup.Fix{Title: "Client ID 不对", Text: "Client ID 一般以 ding 开头，在「凭证与基础信息」里复制。"}
		return r, nil
	}
	sec, err := p.secrets.Get(dingtalk.KeychainService, pendingAccount)
	sec = strings.TrimSpace(sec)
	if err != nil || sec == "" {
		r := chainResult(credLabels, 0, setup.Fail, CodeSecretMissing)
		r.Items[0].Fix = &setup.Fix{Title: "没读到 Client Secret", Text: "再贴一次 Client Secret，点「保存」。"}
		return r, nil
	}
	switch err := p.ch.CheckCredentials(ctx, app, sec); {
	case errors.Is(err, dingtalk.ErrBadCredentials):
		r := chainResult(credLabels, 0, setup.Fail, CodeCredentials)
		r.Items[0].Fix = &setup.Fix{Title: "Client ID 或 Client Secret 不对", Text: "回到「凭证与基础信息」重新复制，注意不要带空格。"}
		return r, nil
	case err != nil:
		r := chainResult(credLabels, 0, setup.Fail, CodeNetwork)
		r.Items[0].Fix = &setup.Fix{Title: "连不上钉钉", Text: "检查网络后再点「保存」。"}
		return r, nil
	}
	if err := p.secrets.Set(dingtalk.KeychainService, app, sec); err != nil {
		r := chainResult(credLabels, 0, setup.Fail, CodeKeychain)
		r.Items[0].Fix = &setup.Fix{Title: "Client Secret 没能保存", Text: "AgentRelay 的数据目录写不进去（磁盘满了，或者权限被改过）。处理好后再贴一次。"}
		return r, nil
	}
	_ = p.secrets.Delete(dingtalk.KeychainService, pendingAccount)
	p.mu.Lock()
	old := p.st.AppID
	if old != app {
		p.setApp(app)
	}
	p.mu.Unlock()
	if old != "" && old != app {
		p.ch.Release(old)
	}
	p.ch.Hold(app, sec)
	deadline := time.NewTimer(onlineWait)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		st := p.ch.Status(app)
		if st.Online() || st.State == dingtalk.StateFailed {
			break
		}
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

// reveal puts files where the owner can pick them (Config.RevealAssets). The
// reason of a failure reaches the page: the owner has to be told what to do
// instead, a bare 「没有成功」 says nothing.
func (p *Provider) reveal(ctx context.Context, files []string, where string) error {
	if p.cfg.RevealAssets == nil {
		return setup.ErrWorkspace{Reason: "这个版本没法替你打开它们：" + where + "。"}
	}
	if err := p.cfg.RevealAssets(ctx, files); err != nil {
		return setup.ErrWorkspace{Reason: err.Error()}
	}
	return nil
}

// Act runs a step's extra buttons: the permission answer, showing the icon
// and preview image, and the waiting-for-an-administrator marks.
func (p *Provider) Act(ctx context.Context, step, action string) error {
	switch {
	case step == stepPerm && (action == "perm_yes" || action == "perm_no"):
		p.mu.Lock()
		defer p.mu.Unlock()
		p.st.Perm = map[string]string{"perm_yes": permYes, "perm_no": permNo}[action]
		p.save()
		return nil
	case step == stepBot && action == "icons":
		return p.reveal(ctx, Assets, "图标和预览图在 AgentRelay.app 的资源里（"+strings.Join(Assets, "、")+"）")
	case step == stepCard && action == "template":
		return p.reveal(ctx, []string{TemplateJSON, TemplateFile}, "卡片模板在 AgentRelay.app 的资源里（"+TemplateJSON+"）")
	case step == stepCard && action == "card_skip":
		return p.setTemplate(ctx, "")
	case (step == stepPermset || step == stepPub) && action == "review":
		p.mu.Lock()
		defer p.mu.Unlock()
		p.review(map[string]string{stepPermset: donePermset, stepPub: donePublish}[step])
		return nil
	case (step == stepPermset || step == stepPub) && action == "approved":
		p.mu.Lock()
		defer p.mu.Unlock()
		p.confirm(map[string]string{stepPermset: donePermset, stepPub: donePublish}[step])
		return nil
	}
	return errors.New("dingtalksetup: unknown action")
}
