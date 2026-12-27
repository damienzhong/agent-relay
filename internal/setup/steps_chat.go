package setup

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"
)

// WidgetBind marks the channel step where the owner sends the one-time
// code; setup shows the candidate there and stores the binding on 「是我」.
const WidgetBind = "bind"

// viewChannel returns the provider's steps with setup's state.
func (s *Service) viewChannel(ctx context.Context, channel string) ([]StepView, error) {
	p := s.chans[channel]
	if p == nil {
		return nil, fmt.Errorf("setup: no channel %q", channel)
	}
	steps, err := p.Steps(ctx)
	if err != nil {
		return nil, err
	}
	// 「重新配置应用」 binds a new app even though the channel has a line.
	bound := s.flow().Reconfigure == 0 && s.channelBound(ctx, channel)
	var out []StepView
	for _, cs := range steps {
		v := StepView{Step: cs.Step, Key: channelKey(channel, cs.ID), Stage: StageChat, Done: cs.Done, Skipped: cs.Skipped, Data: cs.Data,
			Optional: cs.Optional}
		v.Form = maskForm(cs.Form, s.maskedValues(v.Key))
		s.fill(&v, "")
		if cs.Widget == WidgetBind {
			v.Done = bound
			if bound {
				// The code is used up; a fresh one the provider shows is
				// not for sending.
				v.Data = nil
				if v.OK == "" {
					v.OK = "已绑定本人。只有你发的消息会被处理。"
				}
			} else if c, err := p.Candidate(ctx); err == nil && c != nil {
				v.Data = map[string]any{"step": cs.Data, "candidate": c}
			}
		}
		out = append(out, finish(v))
	}
	return out, nil
}

// maskForm drops the secret references from the page's copy of a form.
func maskForm(fs []Field, saved map[string]string) []Field {
	out := make([]Field, len(fs))
	for i, f := range fs {
		f.Keychain = nil
		f.Saved = saved[f.Name]
		out[i] = f
	}
	return out
}

// channelBound reports whether the channel has a stored binding: a channel
// draft or a line.
func (s *Service) channelBound(ctx context.Context, channel string) bool {
	if d, _ := s.channelDraft(ctx, channel); d != nil {
		return true
	}
	l, _ := s.effectiveFor(ctx, channel)
	return l != nil
}

// confirmBinding is 「是我」: the candidate becomes a binding row and a
// draft line in one transaction, then the provider sends the welcome text.
func (s *Service) confirmBinding(ctx context.Context, channel string) error {
	p := s.chans[channel]
	c, err := p.Candidate(ctx)
	if err != nil {
		return err
	}
	if c == nil {
		return errors.New("setup: no binding candidate")
	}
	if f := s.flow(); f.Reconfigure != 0 && f.Channel == channel {
		return s.replaceLine(ctx, p, c.Binding, f.Reconfigure)
	}
	var profileID int64
	if prof, _ := s.wizardProfile(ctx); prof != nil {
		profileID = prof.ID
	}
	bindingID, _, err := s.storeBinding(ctx, channel, c.Binding, profileID)
	if err != nil {
		return err
	}
	if err := s.setFlow(func(f *Flow) { f.Adding = false }); err != nil {
		return err
	}
	return p.Bound(ctx, bindingID)
}

// Credentials receives a channel step's form (POST only). Secret fields go
// to the secret file at the field's KeychainRef and only their last 4
// characters are kept; the provider gets the masked values.
func (s *Service) Credentials(ctx context.Context, key string, values map[string]string) error {
	channel, id, ok := splitChannelKey(key)
	if !ok || s.chans[channel] == nil {
		return ErrWorkspace{"没有这一步"}
	}
	p := s.chans[channel]
	steps, err := p.Steps(ctx)
	if err != nil {
		return err
	}
	var form []Field
	for _, cs := range steps {
		if cs.ID == id {
			form = cs.Form
		}
	}
	if len(form) == 0 {
		return ErrWorkspace{"这一步不需要填写"}
	}
	plain, masked := map[string]string{}, map[string]string{}
	for name := range values {
		known := false
		for _, f := range form {
			known = known || f.Name == name
		}
		if !known {
			return ErrWorkspace{"表单里没有这一项"}
		}
	}
	for _, f := range form {
		v := values[f.Name]
		if v == "" || !utf8.ValidString(v) || len(v) > 4096 {
			return ErrWorkspace{"「" + f.Label + "」没有填"}
		}
		if !f.Secret {
			plain[f.Name] = v
			continue
		}
		if f.Keychain == nil || s.cfg.Secrets == nil {
			return errors.New("setup: no secret store for a secret field")
		}
		if err := s.cfg.Secrets.Set(f.Keychain.Service, f.Keychain.Account, v); err != nil {
			s.logf("secret write for %s failed", key)
			return ErrWorkspace{"密钥没能保存，再试一次"}
		}
		masked[f.Name] = mask(v)
	}
	if err := s.state.update(func(st *persisted) {
		if st.Masked == nil {
			st.Masked = map[string]string{}
		}
		for name, m := range masked {
			st.Masked[key+"/"+name] = m
		}
	}); err != nil {
		return err
	}
	r, err := p.Submit(ctx, id, plain, masked)
	if err != nil {
		return err
	}
	r.At = s.nowMs()
	if err := s.record(key, r); err != nil {
		return err
	}
	s.reconfigured(ctx, key, r)
	return nil
}

// mask keeps the last 4 characters of a secret of 8 or more characters
// and nothing of a shorter one.
func mask(v string) string {
	r := []rune(v)
	if len(r) < 8 {
		return "••••"
	}
	return "••••" + string(r[len(r)-4:])
}

// maskedValues are the masked secrets of a channel step for the page.
func (s *Service) maskedValues(key string) map[string]string {
	out := map[string]string{}
	s.state.read(func(p *persisted) {
		for k, v := range p.Masked {
			if len(k) > len(key)+1 && k[:len(key)+1] == key+"/" {
				out[k[len(key)+1:]] = v
			}
		}
	})
	return out
}

// chatScreen is the second screen 「连上 Lark / 钉钉」: the channel's steps
// (a FirstContact channel binds on the third screen, so without its
// one-time code step) and below them the AI helper's install, login and
// real-run check. The install starts by itself when the helper is missing
// and AgentRelay can install it, the check runs by itself in the
// background once the helper is logged in (R2.6), and the screen's
// 「下一步」 does not wait for it (R2.7): the first task does.
func (s *Service) chatScreen(ctx context.Context, f Flow) ([]StepView, error) {
	steps, err := s.viewChannel(ctx, f.Channel)
	if err != nil {
		return nil, err
	}
	_, first := s.chans[f.Channel].(FirstContact)
	var out []StepView
	for _, v := range steps {
		if first && v.Widget == WidgetBind {
			continue
		}
		out = append(out, v)
	}
	if f.Executor == "" {
		return out, nil
	}
	p, _ := s.wizardProfile(ctx)
	if f.Executor == Custom {
		// No CLI to install or log in: the key was checked when the model
		// was added; the real run proves the rest.
		rc := s.viewRunCheck(ctx, p)
		rc.Stage, rc.Optional = StageChat, true
		if p != nil && p.Login == "passed" && !rc.Done && !rc.Running && rc.Block == "" && rc.Result == nil {
			if s.Check(stepRunCheck) == nil {
				rc.Running = true
			}
		}
		return append(out, rc), nil
	}
	inst := s.viewInstall(ctx, f.Executor)
	inst.Stage = StageChat
	if _, offered := s.installSource(f.Executor); offered && !inst.Done && !inst.Running && inst.Result != nil &&
		inst.Result.Failure() != nil && inst.Result.Failure().Code == "not_found" && !s.acked("autoinstall/"+f.Executor) {
		if s.ack("autoinstall/"+f.Executor) == nil && s.act(ctx, ActionRequest{Action: "act", Step: stepInstall, Value: "install"}) == nil {
			inst.Running = true
		}
	}
	login := s.viewLogin(ctx, f.Executor, p)
	login.Stage = StageChat
	rc := s.viewRunCheck(ctx, p)
	rc.Stage, rc.Optional = StageChat, true
	if p != nil && p.Login == "passed" && !rc.Done && !rc.Running && rc.Block == "" && rc.Result == nil {
		if s.Check(stepRunCheck) == nil {
			rc.Running = true
		}
	}
	return append(out, inst, login, rc), nil
}
