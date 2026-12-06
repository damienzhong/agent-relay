package setup

import (
	"context"
	"time"
)

func (s *Service) viewWelcome() StepView {
	v := s.base(stepWelcome, StageWelcome)
	v.Done = s.acked(stepWelcome)
	v.CanNext = true // 「开始」 records the welcome
	return v
}

// guiCache keeps GUI answers for a few seconds: the page refreshes often
// and every answer is a round trip to the GUI process.
type guiCache struct {
	at     time.Time
	app    AppStatus
	appErr error
}

const guiCacheFor = 5 * time.Second

func (s *Service) appStatus(ctx context.Context) (AppStatus, error) {
	s.mu.Lock()
	c := s.gui
	s.mu.Unlock()
	if c != nil && s.now().Sub(c.at) < guiCacheFor {
		return c.app, c.appErr
	}
	if s.cfg.GUI == nil {
		return AppStatus{}, errNoGUI
	}
	st, err := s.cfg.GUI.AppStatus(ctx)
	s.mu.Lock()
	s.gui = &guiCache{at: s.now(), app: st, appErr: err}
	s.mu.Unlock()
	return st, err
}

func (s *Service) viewMove(ctx context.Context) StepView {
	v := s.base(stepMove, StageWelcome)
	st, err := s.appStatus(ctx)
	var skip bool
	s.state.read(func(p *persisted) { skip = p.Settings.SkipMove })
	v.Data = st
	switch {
	case err != nil:
		v.Skipped = "现在检查不了应用的位置，可以先继续。"
	case st.InApplications:
		v.Skipped = "AgentRelay 已经在「应用程序」里了。"
	case skip && !st.Translocated:
		v.Skipped = "你选了先不移。公司电脑上不移，可能被安全软件拦下；以后再双击打开这一页还可以移。"
	}
	if !st.Translocated {
		v.Actions = []Action{{ID: "skipmove", Label: "先不移，继续"}}
	}
	v.Done = v.Result != nil && v.Result.Passed()
	return finish(v)
}

var moveLabels = [][2]string{{"moved", "已移到「应用程序」"}, {"relaunched", "已从新位置重新打开"}}

func (s *Service) checkMove(ctx context.Context) Result {
	if s.cfg.GUI == nil {
		return Result{Items: chain(moveLabels, 0, Fail, "gui_unavailable")}
	}
	m, err := s.cfg.GUI.MoveApp(ctx)
	s.mu.Lock()
	s.gui = nil
	s.mu.Unlock()
	switch {
	case err != nil:
		return Result{Items: chain(moveLabels, 0, Fail, "move_failed")}
	case !m.Moved && m.Code == "cancelled":
		return Result{Items: chain(moveLabels, 0, Fail, "move_cancelled")}
	case !m.Moved && m.Code == "no_permission":
		return Result{Items: chain(moveLabels, 0, Fail, "move_no_permission")}
	case !m.Moved:
		return Result{Items: chain(moveLabels, 0, Fail, "move_failed")}
	case !m.Relaunched:
		return Result{Items: chain(moveLabels, 1, Fail, "move_failed")}
	}
	r := Result{Items: chain(moveLabels, 2, Pass, "")}
	r.Items[0].Detail = m.Dest
	return r
}

func (s *Service) viewBG(ctx context.Context) StepView {
	v := s.base(stepBG, StageWelcome)
	if v.Result == nil && !v.Running {
		_ = s.Check(stepBG)
		v.Running = true
	}
	v.Done = v.Result != nil && v.Result.Passed()
	return finish(v)
}

var bgLabels = [][2]string{{"login_item", "已添加为后台项目，「登录项」里是打开的"}}

func (s *Service) checkBG(ctx context.Context) Result {
	if s.cfg.GUI == nil {
		return Result{Items: chain(bgLabels, 0, Fail, "gui_unavailable")}
	}
	st, err := s.cfg.GUI.LoginItem(ctx)
	switch {
	case err != nil:
		return Result{Items: chain(bgLabels, 0, Fail, "gui_unavailable")}
	case st == LoginItemEnabled:
		return Result{Items: chain(bgLabels, 1, Pass, "")}
	case st == LoginItemRequiresApproval:
		return Result{Items: chain(bgLabels, 0, Fail, "login_item_disabled")}
	}
	return Result{Items: chain(bgLabels, 0, Fail, "login_item_missing")}
}

func (s *Service) viewIM(ctx context.Context, f Flow) StepView {
	v := s.base(stepIM, StageChat)
	type choice struct {
		ID string `json:"id"`
		Choice
		On bool `json:"on"`
	}
	var cs []choice
	for _, id := range s.order {
		if f.Adding && f.Channel != id {
			if l, _ := s.effectiveFor(ctx, id); l != nil {
				continue // 「添加另一个聊天工具」 offers the channels without a line
			}
		}
		cs = append(cs, choice{ID: id, Choice: s.chans[id].Choice(), On: f.Channel == id})
	}
	v.Data = map[string]any{"choices": cs}
	v.Done = f.Channel != ""
	return finish(v)
}
