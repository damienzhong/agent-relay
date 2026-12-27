package setup

import (
	"context"
	"strings"
)

// StepView is a step with its state, as the page gets it.
type StepView struct {
	Step
	Key     string  `json:"key"`
	Stage   string  `json:"stage"`
	Done    bool    `json:"done"`
	Skipped string  `json:"skipped,omitempty"`
	Opened  bool    `json:"opened,omitempty"`
	Running bool    `json:"running,omitempty"`
	Result  *Result `json:"result,omitempty"`
	Data    any     `json:"data,omitempty"`
	// CanNext enables 「继续」: done, skipped, or a step without a check
	// that is not blocked.
	CanNext bool   `json:"can_next"`
	Block   string `json:"block,omitempty"` // why 「继续」 is disabled
	// Optional: the screen's 「下一步」 does not wait for it.
	Optional bool `json:"optional,omitempty"`
	// follow: the page refreshes now and then to follow something on the
	// phone (the first task).
	follow bool
}

// StageView is one stage with its steps. More: a choice is still open and
// the stage's later steps appear after it (「选好后显示后面的步骤」).
type StageView struct {
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	Steps []StepView `json:"steps"`
	Done  bool       `json:"done"`
	More  bool       `json:"more,omitempty"`
}

// View is everything the page renders.
type View struct {
	Mode    string      `json:"mode"` // "wizard" or "configured"
	CSRF    string      `json:"csrf,omitempty"`
	Flow    Flow        `json:"flow"`
	Stages  []StageView `json:"stages,omitempty"`
	Resume  string      `json:"resume,omitempty"` // the earliest step that has not passed
	Busy    bool        `json:"busy"`             // a check is running: refresh soon
	Waiting bool        `json:"waiting"`          // a check waits for someone: refresh now and then
	Notify  NotifyState `json:"notify"`
	// Appearance is 外观 (Settings.Appearance): system, light or dark.
	Appearance string      `json:"appearance"`
	Configured *Configured `json:"configured,omitempty"`
	// Banner: problems with this Mac shown above the wizard.
	Banner []Banner `json:"banner,omitempty"`
}

// View builds the page state. Nothing stores the current step: Resume is
// the first step, in stage order, that cannot be passed yet (R1.2: 未完成时
// 继续最早未验证的一步).
func (s *Service) View(ctx context.Context) (View, error) {
	f := s.flow()
	v := View{Flow: f}
	s.state.read(func(p *persisted) { v.Notify, v.Appearance = p.Notify, appearanceShown(p.Settings.Appearance) })
	lines, err := s.Lines(ctx)
	if err != nil {
		return v, err
	}
	if len(lines) > 0 && f.Channel == "" && !f.Adding && !f.ExecutorOnly {
		v.Mode = "configured"
		c, err := s.configured(ctx, lines)
		if err != nil {
			return v, err
		}
		v.Configured = c
		v.Busy = c.Busy
		return v, nil
	}
	v.Mode = "wizard"
	order := wizardOrder
	if f.ExecutorOnly {
		order = []string{StageAI}
	}
	if f.Reconfigure != 0 {
		order = []string{StageChat}
	}
	for _, st := range order {
		steps, more, err := s.stageSteps(ctx, st, f)
		if err != nil {
			return v, err
		}
		sv := StageView{ID: st, Name: stageNames[st], Steps: steps, More: more, Done: !more}
		if f.Reconfigure != 0 {
			sv.Name = "重新配置应用"
		}
		for i := range steps {
			step := &steps[i]
			passed := step.Done || step.Skipped != "" || step.Optional
			if !passed && step.Key != stepDone {
				sv.Done = false
			}
			if v.Resume == "" && !passed {
				v.Resume = step.Key
				if s.watchPhone(step) {
					v.Waiting = true
				}
			}
			if step.Running {
				v.Busy = true
			}
			if step.follow {
				v.Waiting = true
			}
			if step.Result != nil && step.Result.Waiting() {
				v.Waiting = true
			}
			s.liveRecheck(*step)
		}
		v.Stages = append(v.Stages, sv)
		if more && v.Resume == "" && len(steps) > 0 {
			v.Resume = steps[len(steps)-1].Key
		}
	}
	if s.anyLoginRunning() {
		v.Waiting = true
	}
	if s.isRunning(addKey) || s.isRunning(recheckKey) {
		v.Busy = true
	}
	if v.Resume == "" {
		last := v.Stages[len(v.Stages)-1]
		v.Resume = last.Steps[len(last.Steps)-1].Key
	}
	if !f.ExecutorOnly && f.Reconfigure == 0 {
		v.Banner, _ = s.banners(ctx)
		for _, b := range v.Banner {
			if b.Code == "moving" {
				v.Busy = true
			}
		}
	}
	return v, nil
}

// stageSteps returns a stage's steps for the flow.
func (s *Service) stageSteps(ctx context.Context, stage string, f Flow) ([]StepView, bool, error) {
	switch stage {
	case StageEnv:
		return []StepView{s.viewEnv(ctx, f)}, false, nil
	case StageTry:
		t := s.viewTest(ctx, f)
		t.Stage = StageTry
		d := s.base(stepDone, StageTry)
		sum := s.doneSummary(ctx, f)
		d.Data = sum
		if ft, ok := sum["first"].(*FirstTask); ok && ft.State != "done" && ft.State != "not_done" && ft.State != "needs_owner" {
			d.follow = true // the page follows the first task
		}
		return []StepView{t, d}, false, nil
	case StageWelcome:
		return []StepView{s.viewWelcome(), s.viewMove(ctx), s.viewBG(ctx)}, false, nil
	case StageChat:
		if f.Reconfigure != 0 {
			steps, err := s.viewReconfigure(ctx, f)
			return steps, false, err
		}
		if f.Channel == "" {
			return nil, true, nil
		}
		steps, err := s.chatScreen(ctx, f)
		return steps, false, err
	case StageAI:
		out := []StepView{s.viewAI(ctx, f)}
		if f.Executor == "" {
			return out, true, nil
		}
		p, _ := s.wizardProfile(ctx)
		return append(out, s.viewInstall(ctx, f.Executor), s.viewLogin(ctx, f.Executor, p), s.viewModel(ctx, f.Executor, p)), false, nil
	case StageWS:
		p, _ := s.wizardProfile(ctx)
		return []StepView{s.viewPick(ctx), s.viewRules(), s.viewRunCheck(ctx, p)}, false, nil
	case StageTest:
		t := s.viewTest(ctx, f)
		d := s.base(stepDone, StageTest)
		d.Data = s.doneSummary(ctx, f)
		return []StepView{t, d}, false, nil
	}
	return nil, false, nil
}

// base is a built-in step with its recorded result, link mark and running
// state.
func (s *Service) base(key, stage string) StepView {
	v := StepView{Step: builtin[key], Key: key, Stage: stage}
	// The AI helper of the flow words the fixes of its steps (Claude
	// Code's own reasons, 「没找到 Kiro」).
	s.fill(&v, s.flow().Executor)
	return v
}

func (s *Service) fill(v *StepView, exec string) {
	if r, ok := s.lastResult(v.Key); ok {
		r = withFixes(r, exec)
		v.Result = &r
	}
	s.state.read(func(p *persisted) { _, v.Opened = p.Opened[v.Key] })
	v.Running = s.isRunning(v.Key)
}

// finish sets CanNext from Done, Skipped and Block.
func finish(v StepView) StepView {
	v.CanNext = (v.Done || v.Skipped != "") && v.Block == ""
	return v
}

// channelKey is the record key of a channel step.
func channelKey(channel, id string) string { return channel + "/" + id }

func splitChannelKey(key string) (channel, id string, ok bool) {
	channel, id, ok = strings.Cut(key, "/")
	if !ok || (channel != "lark" && channel != "dingtalk") {
		return "", "", false
	}
	return channel, id, true
}

// liveRecheck runs the check of a step that waits for the phone again
// while the page is open, so the page shows each link as it happens; with
// the page closed the 30-second poller does it.
func (s *Service) liveRecheck(v StepView) {
	if v.Running || v.Result == nil || !v.Result.Waiting() {
		return
	}
	if _, _, ok := splitChannelKey(v.Key); !ok && v.Key != stepTest {
		return
	}
	if s.nowMs()-v.Result.At >= liveRecheckMs {
		_ = s.Check(v.Key)
	}
}

const liveRecheckMs = 3000

// watchPhone keeps the step to do watching when it waits for the phone
// (the code that binds the owner, 「试一下」), as its text promises
// (「页面会自动发现，不用点任何按钮」): its first check starts as soon as it
// shows, and after a failure the owner fixes by sending again (the right
// account, the current code), so it is checked again without a button.
// Failures with a fix button or a step to go back to wait for the owner.
// It reports whether the page should keep refreshing.
func (s *Service) watchPhone(v *StepView) bool {
	if v.Done || v.Block != "" {
		return false
	}
	if _, _, ok := splitChannelKey(v.Key); !(ok && v.Widget == WidgetBind) && v.Key != stepTest {
		return false
	}
	switch {
	case v.Running:
		return true
	case v.Result == nil:
		if s.Check(v.Key) == nil {
			v.Running = true
		}
		return true
	case v.Result.Waiting():
		return true // liveRecheck checks it again
	}
	for _, it := range v.Result.Items {
		if it.Status == Fail && it.Fix != nil && (it.Fix.Action != "" || it.Fix.Jump != "") {
			return false
		}
	}
	if !v.Result.Passed() {
		if s.nowMs()-v.Result.At >= liveRecheckMs {
			_ = s.Check(v.Key)
		}
		return true
	}
	return false
}
