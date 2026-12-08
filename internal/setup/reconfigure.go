package setup

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
)

// 「重新配置应用」 (R3.5, design「密钥文件和重新配置应用」): a line's channel
// shows only its credential step. Saving the line's own app again updates
// its secret, the channel reconnects with it, and the page is back at
// 「已配置」: binding, tasks and chat state stay. Another app goes on
// through the rest of the channel's steps; its 「是我」 replaces the line's
// binding with the new one (the old binding row and its tasks stay, without
// a line). Until then, and when the owner goes back, the line is untouched.

func reconfKey(lineID int64) string { return "reconf/" + strconv.FormatInt(lineID, 10) }

// credStep is the channel's credential step: the one whose form has a
// secret field.
func credStep(steps []ChannelStep) (ChannelStep, bool) {
	for _, cs := range steps {
		for _, f := range cs.Form {
			if f.Secret {
				return cs, true
			}
		}
	}
	return ChannelStep{}, false
}

// bindingApp is the app ID of a binding.
func (s *Service) bindingApp(ctx context.Context, bindingID int64) string {
	var app string
	if err := s.db.QueryRowContext(ctx, `SELECT app_id FROM binding WHERE id=?`, bindingID).Scan(&app); err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.logf("binding %d: %v", bindingID, err)
	}
	return app
}

// startReconfigure is 「重新配置应用」 on an effective line.
func (s *Service) startReconfigure(ctx context.Context, lineID int64) error {
	l, err := s.lineByID(ctx, lineID)
	if err != nil || l == nil || !l.Effective {
		return ErrWorkspace{"没有这条线路"}
	}
	r, ok := s.chans[l.Channel].(Reconfigurable)
	if !ok {
		return ErrWorkspace{"这个聊天工具不能在这里重新配置"}
	}
	if err := r.Reconfigure(ctx); err != nil {
		return err
	}
	// The channel's steps start over on the page: no earlier result or
	// masked secret is shown.
	prefix := l.Channel + "/"
	if err := s.state.update(func(p *persisted) {
		for k := range p.Records {
			if strings.HasPrefix(k, prefix) || k == reconfKey(lineID) {
				delete(p.Records, k)
			}
		}
		for k := range p.Opened {
			if strings.HasPrefix(k, prefix) {
				delete(p.Opened, k)
			}
		}
		for k := range p.Masked {
			if strings.HasPrefix(k, prefix) {
				delete(p.Masked, k)
			}
		}
	}); err != nil {
		return err
	}
	return s.setFlow(func(f *Flow) { *f = Flow{Channel: l.Channel, Reconfigure: lineID} })
}

// viewReconfigure is the stage of 「重新配置应用」: the credential step, and
// once another app's credentials were accepted the channel's steps after
// it.
func (s *Service) viewReconfigure(ctx context.Context, f Flow) ([]StepView, error) {
	steps, err := s.viewChannel(ctx, f.Channel)
	if err != nil {
		return nil, err
	}
	at := -1
	for i, v := range steps {
		for _, fl := range v.Form {
			if fl.Secret && at < 0 {
				at = i
			}
		}
	}
	if at < 0 {
		return nil, nil
	}
	cred := &steps[at]
	idLabel := "App ID"
	for _, fl := range cred.Form {
		if !fl.Secret {
			idLabel = fl.Label
			break
		}
	}
	cred.Why = "还是原来那个应用（" + idLabel + " 不变）时，只换密钥并重新连接，绑定、任务和私聊都不变，保存后回到「已配置」。" +
		"换了一个应用时，接着走完后面几步，发验证码确认后新的应用替换原来的；走完之前，原来的照旧可用。"
	entered, same := false, false
	if r, ok := s.chans[f.Channel].(Reconfigurable); ok {
		if l, _ := s.lineByID(ctx, f.Reconfigure); l != nil {
			entered, same = r.Entered(s.bindingApp(ctx, l.BindingID))
		}
	}
	if !entered || same {
		// The line's own app finishes by itself once the check passes
		// (reconfigured); there is nothing to continue to.
		cred.Done = false
		*cred = finish(*cred)
		return steps[at : at+1], nil
	}
	return steps[at:], nil
}

// reconfigured finishes 「重新配置应用」 for the line's own app: once its
// credential step passed (the secret is in the secret file and the
// channel connected with it), the flow ends and the line shows the result.
// Called after every recorded result of a channel step.
func (s *Service) reconfigured(ctx context.Context, key string, res Result) {
	f := s.flow()
	if f.Reconfigure == 0 || !res.Passed() {
		return
	}
	channel, id, ok := splitChannelKey(key)
	if !ok || channel != f.Channel {
		return
	}
	p := s.chans[channel]
	r, ok := p.(Reconfigurable)
	if !ok {
		return
	}
	steps, err := p.Steps(ctx)
	if err != nil {
		return
	}
	if cs, ok := credStep(steps); !ok || cs.ID != id {
		return
	}
	l, err := s.lineByID(ctx, f.Reconfigure)
	if err != nil || l == nil || !l.Effective {
		return
	}
	if _, same := r.Entered(s.bindingApp(ctx, l.BindingID)); !same {
		return
	}
	_ = s.record(reconfKey(l.ID), res)
	_ = s.setFlow(func(fl *Flow) {
		if fl.Reconfigure == f.Reconfigure {
			*fl = Flow{}
		}
	})
}

// replaceLine is 「是我」 in 「重新配置应用」 with another app: the new binding
// gets the line's executor and replaces the line's binding at once; the old
// binding row, its tasks and its chat state stay as history.
func (s *Service) replaceLine(ctx context.Context, p ChannelProvider, rec BindingRecord, lineID int64) error {
	old, err := s.lineByID(ctx, lineID)
	if err != nil || old == nil || !old.Effective || old.Channel != p.ID() {
		return ErrWorkspace{"原来的线路已经不在了，回到「已配置」重新开始"}
	}
	bindingID, draft, err := s.storeBinding(ctx, old.Channel, rec, old.ProfileID)
	if err != nil {
		return err
	}
	if err := s.activate(ctx, draft); err != nil {
		return err
	}
	if err := s.state.update(func(st *persisted) {
		if st.Settings.NotifyBinding == old.BindingID {
			st.Settings.NotifyBinding = bindingID
		}
		if st.FirstLine == old.BindingID {
			st.FirstLine = bindingID
		}
		st.Flow = Flow{}
	}); err != nil {
		return err
	}
	return p.Bound(ctx, bindingID)
}

// reconfigureText says why a line's card shows 「重新配置应用」 at once: the
// app's secret is not in the secret file, or the platform refuses its
// credentials or connection. "" when the connection is fine or has another
// problem.
func reconfigureText(channel, code string) string {
	// "Lark" takes spaces in Chinese text, "钉钉" none.
	pre, post, cred := " Lark", "Lark ", "App ID 和 App Secret"
	if channel == "dingtalk" {
		pre, post, cred = "钉钉", "钉钉", "Client ID 和 Client Secret"
	}
	switch code {
	case "secret_missing":
		return "这台 Mac 上没有这条线路的应用密钥（可能是升级前存在钥匙串里、现在读不出来），连不上" + pre + "。点「重新配置应用」，再贴一次 " + cred + "。"
	case "bad_credentials":
		return post + "不认这个应用的凭据（密钥可能在开发者后台重置过）。点「重新配置应用」，贴上现在的 " + cred + "。"
	case "refused":
		return post + "拒绝了这个应用的连接。先在开发者后台看看应用状态；凭据换过的话，点「重新配置应用」重新贴。"
	}
	return ""
}
