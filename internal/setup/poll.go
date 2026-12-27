package setup

import (
	"context"
	"time"
)

// pollLoop runs the waiting checks of the current wizard every
// PollInterval (design: 等待类检查由后台每 30 秒执行一次), so a page that was
// closed still learns about an admin's approval or a message from the
// phone.
func (s *Service) pollLoop() {
	defer s.wg.Done()
	t := time.NewTicker(s.cfg.PollInterval)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.pollOnce(s.ctx)
		}
	}
}

// pollOnce starts the check of every step of the current wizard whose
// last result is waiting.
func (s *Service) pollOnce(ctx context.Context) {
	for _, key := range s.waitingKeys(ctx) {
		_ = s.Check(key)
	}
}

// waitingKeys are the steps of the current flow with a waiting result.
func (s *Service) waitingKeys(ctx context.Context) []string {
	f := s.flow()
	var keys []string
	if f.Channel != "" && s.chans[f.Channel] != nil {
		if steps, err := s.chans[f.Channel].Steps(ctx); err == nil {
			for _, st := range steps {
				keys = append(keys, channelKey(f.Channel, st.ID))
			}
		}
		keys = append(keys, stepTest)
	}
	var out []string
	for _, k := range keys {
		if r, ok := s.lastResult(k); ok && r.Waiting() {
			out = append(out, k)
		}
	}
	return out
}

// notifyChange posts a notification about a waiting check that changed,
// when the owner clicked 「提醒我」 and macOS allowed it.
func (s *Service) notifyChange(ctx context.Context, key string, r Result) {
	var ns NotifyState
	s.state.read(func(p *persisted) { ns = p.Notify })
	if !ns.Granted || s.cfg.GUI == nil {
		return
	}
	body := "有新进展了，点这里回到这一步。"
	switch {
	case r.Passed():
		body = "这一步通过了，点这里继续。"
	case r.Failure() != nil:
		body = "这一步没通过，点这里看原因。"
	}
	title := "AgentRelay"
	if st, ok := builtin[key]; ok {
		title += " · " + st.Title
	} else if channel, _, ok := splitChannelKey(key); ok {
		title += " · " + channelName(channel)
	}
	if err := s.cfg.GUI.Notify(ctx, Notification{Title: title, Body: body, Step: key}); err != nil {
		s.logf("notify: %v", err)
	}
}

// Resume runs the local checks again when the page is opened with a new
// ticket (design: 恢复时检查前一步的凭据、授权和实际连接): the background
// item, both executors, the flow executor's install and login, and every
// channel step of the flow that passed before, so something that broke
// while the page was closed shows up as the earliest failure.
func (s *Service) Resume() {
	if _, ok := s.lastResult(stepBG); ok {
		_ = s.Check(stepBG)
	}
	_ = s.Check(stepAI)
	f := s.flow()
	if f.Executor != "" && f.Executor != Custom {
		_ = s.Check(stepInstall)
		if _, ok := s.lastResult(stepLogin); ok {
			_ = s.Check(stepLogin)
		}
	}
	if p := s.chans[f.Channel]; p != nil {
		if steps, err := p.Steps(s.ctx); err == nil {
			for _, st := range steps {
				key := channelKey(f.Channel, st.ID)
				if r, ok := s.lastResult(key); ok && st.Check != "" && r.Passed() {
					_ = s.Check(key)
				}
			}
		}
	}
}
