package larksetup

import (
	"context"
	"fmt"
	"math"

	"agentrelay/internal/setup"
)

// Steps returns the steps of the current mode with their state. It only
// reads memory: the QR code and the one-time code are made by Check and
// here, never fetched.
func (p *Provider) Steps(context.Context) ([]setup.ChannelStep, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	app := p.st.AppID
	done := func(k string) bool { return p.st.Done[k] != 0 }
	var out []setup.ChannelStep
	if p.st.mode() == ModeOwn {
		out = append(out, p.ownView())
		out = append(out, p.codeView(stepCode, false))
	} else if p.st.mode() == ModeScan {
		scanned := app != ""
		s := scanStep()
		cs := setup.ChannelStep{Step: s, Done: scanned}
		switch sc := p.scan; {
		case scanned:
			cs.Check = "重新检查"
			cs.Actions = []setup.Action{{ID: "rescan", Label: "重新扫码，换一个新机器人", Kind: "link"}}
		case sc != nil && !sc.done && sc.image != "":
			cs.Check = "我已确认，检查一下"
			expires := "马上就过期了，过期后点「重新检查」换一个"
			if left := int(math.Ceil(sc.expires.Sub(p.now()).Minutes())); left >= 1 {
				expires = fmt.Sprintf("%d 分钟内有效", left)
			}
			cs.Data = map[string]any{"image": sc.image, "url": sc.url, "title": "用手机 Lark 扫码，或在手机上打开链接",
				"expires": expires}
			cs.Actions = []setup.Action{{ID: "regen", Label: "重新生成二维码"}, {ID: "existing", Label: "改为创建或选择应用", Kind: "link"}}
		default:
			cs.Check = "显示二维码"
			cs.Actions = []setup.Action{{ID: "existing", Label: "改为创建或选择应用", Kind: "link"}}
		}
		out = append(out, cs)
		pub := p.publishView(stepPublishScan, true)
		pub.Optional = true
		out = append(out, pub)
		out = append(out, p.codeView(stepCodeScan, true))
	} else {
		a := setup.ChannelStep{Step: appStep(), Done: done(doneApp) || app != ""}
		a.Actions = []setup.Action{{ID: "done", Label: "我已完成，下一步", Kind: "pri"}, {ID: "scan", Label: "改用扫码创建", Kind: "link"}}
		out = append(out, a)
		out = append(out, setup.ChannelStep{Step: credStep(app), Done: app != ""})
		out = append(out, setup.ChannelStep{Step: eventStep(app), Done: done(doneEvent)})
		out = append(out, p.publishView(stepPublish, false))
		out = append(out, p.codeView(stepCode, false))
	}
	m := setup.ChannelStep{Step: menuStep(app), Done: done(doneMenu)}
	if !p.menuOn() {
		m.Skipped = "没有开启机器人菜单（可以在「已配置」里开启）"
	}
	return append(out, m), nil
}

// publishView is a publish step; the caller holds p.mu.
func (p *Provider) publishView(id string, scanPath bool) setup.ChannelStep {
	cs := setup.ChannelStep{Step: publishStep(id, p.st.AppID, scanPath), Done: p.st.Done[donePublish] != 0}
	switch {
	case cs.Done:
	case p.st.Review != 0:
		cs.Actions = []setup.Action{{ID: "approved", Label: "审核通过了", Kind: "pri"}}
	default:
		cs.Actions = []setup.Action{{ID: "review", Label: "已提交，等管理员审核"}}
		if scanPath {
			cs.Actions = append(cs.Actions, setup.Action{ID: "skip", Label: "不需要发布，下一步"})
		}
	}
	return cs
}

// codeView is the binding step with the current code; the caller holds
// p.mu.
func (p *Provider) codeView(id string, scanPath bool) setup.ChannelStep {
	cs := setup.ChannelStep{Step: codeStep(id, scanPath)}
	if p.st.AppID == "" {
		cs.Data = map[string]any{"hint": "先完成前面的步骤，建好机器人。"}
		return cs
	}
	c := p.codeFor(p.st.AppID)
	hint := "只能用一次，10 分钟内有效。"
	if p.voided {
		hint += "刚才的验证码已作废，这是新的。"
	}
	cs.Data = map[string]any{"code": codeWord + " " + c.code, "hint": hint}
	return cs
}
