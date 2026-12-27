package setup

import (
	"agentrelay/internal/custommodel"
	"context"
	"strconv"

	"agentrelay/internal/task"
)

// Configured is the 「已配置」 view (design: 工作区列表、接单开关、Kiro 的
// 模型和 effort、通知私聊、三项可选功能).
type Configured struct {
	Lines      []LineView  `json:"lines"`
	Workspaces []Workspace `json:"workspaces"`
	Folder     *FolderInfo `json:"folder,omitempty"` // a picked folder waiting for 「添加」
	Picking    bool        `json:"picking"`
	// NoWindow: no AgentRelay.app, so folders are typed in (script mode).
	NoWindow bool `json:"no_window,omitempty"`
	// Home is the owner's home directory, for showing paths as "~/…".
	Home       string     `json:"home,omitempty"`
	Intake     string     `json:"intake"` // open or paused
	Kiro       *ModelView `json:"kiro,omitempty"`
	NotifyChat int64      `json:"notify_chat"`
	Features   Features   `json:"features"`
	// PushTarget is where IDE pushes go, while they are on.
	PushTarget *PushTargetView `json:"push_target,omitempty"`
	// Hooks are the IDE completion push's hook files, one per folder of a
	// Kiro workspace: listed before 开启, and while it is on for folders
	// still to write.
	Hooks     []HookFile    `json:"hooks,omitempty"`
	Missing   []MissingKind `json:"missing,omitempty"`
	Channels  []ChannelOpt  `json:"add_channels,omitempty"`
	Executors []readiness   `json:"executors"`
	// Models are the owner's custom models for the pickers (团队「AI 工具 →
	// 你加的模型」, 引导页): by name, greyed out when not complete, warned
	// (「待连接」) when their check fails. Nil when there are none.
	Models []ModelChoice `json:"models,omitempty"`
	// Custom is 「自定义模型」's configuration (list, tiers, the add
	// dialog's check); nil when this AgentRelay has no custom models.
	Custom *ModelsView `json:"custom,omitempty"`
	Busy   bool        `json:"-"`
}

// ModelChoice is a custom model in a picker.
type ModelChoice struct {
	ID       string `json:"id"` // the internal ID a member or line stores
	Name     string `json:"name"`
	Model    string `json:"model,omitempty"` // the provider's model ID, shown in small print in the console only
	Complete bool   `json:"complete"`
	// Ready: complete and its last checks did not fail; a member on a
	// model that is not ready shows 「待连接」.
	Ready bool   `json:"ready"`
	State string `json:"state"` // 「余额 ¥110.00」「连不上：…」
	// Effort is the model's own thinking effort: a member that sets none
	// shows 「沿用 名字 的设置」; Efforts are the ones it takes.
	Effort  string   `json:"effort,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
}

// LineView is a line in the configured view.
type LineView struct {
	Line
	ChannelName  string     `json:"channel_name"`
	ExecutorName string     `json:"executor_name"`
	ReasonText   string     `json:"reason_text,omitempty"`
	Repair       string     `json:"repair,omitempty"` // login, verify, auto
	RepairResult *Result    `json:"repair_result,omitempty"`
	Repairing    bool       `json:"repairing,omitempty"`
	Switch       *SwitchRun `json:"switch,omitempty"`
	// NoWorkspace: the line's executor has no workspace, so the line takes
	// no task (R2.4).
	NoWorkspace bool `json:"no_workspace,omitempty"`
	// CanReconfigure: the channel offers 「重新配置应用」 (R3.5).
	CanReconfigure bool `json:"can_reconfigure,omitempty"`
	// Offline is why the app's connection is not online, when the channel
	// says (secret_missing, bad_credentials, refused, …).
	Offline string `json:"offline,omitempty"`
	// ReconfigureText: the secret is missing or the platform refuses the
	// app, so the card shows 「重新配置应用」 at once, with this reason.
	ReconfigureText string `json:"reconfigure_text,omitempty"`
	// ReconfigureResult is the credential check of the last same-app
	// 「重新配置应用」.
	ReconfigureResult *Result `json:"reconfigure_result,omitempty"`
	// Customs are the custom models the line can switch to (「换成 名字」,
	// 第 6 版 01), next to 「换成 Kiro」「换成 OpenAI Codex」.
	Customs []CustomChoice `json:"customs,omitempty"`
	// AutoTiers is the line under a line on 按任务自动选 (第 6 版 01): which
	// name each tier uses, 「快速 DeepSeek · 均衡 DeepSeek · 极致 DeepSeek 深度」.
	AutoTiers string `json:"auto_tiers,omitempty"`
}

// SwitchRun is an executor switch in progress or failed.
type SwitchRun struct {
	Draft    int64   `json:"draft"`
	Executor string  `json:"executor"`
	Name     string  `json:"name"`
	Running  bool    `json:"running"`
	Result   *Result `json:"result,omitempty"`
}

// ModelView is Kiro's model and effort.
type ModelView struct {
	Profile int64    `json:"profile"`
	Model   string   `json:"model"`
	Effort  string   `json:"effort"`
	Models  []Model  `json:"models"`
	Efforts []string `json:"efforts"`
}

// Features are the optional features, all off by default.
type Features struct {
	IDEPush     bool `json:"ide_push"`
	DailyStatus bool `json:"daily_status"`
	LarkMenu    bool `json:"lark_menu"`
}

// MissingKind is a live workspace kind an in-use executor has not passed
// the real run for (design: 添加了另一种类型的工作区…时，补做那种类型的验证).
type MissingKind struct {
	Profile  int64   `json:"profile"`
	Executor string  `json:"executor"`
	Name     string  `json:"name"`
	Kind     string  `json:"kind"`
	Label    string  `json:"label"`
	Running  bool    `json:"running"`
	Result   *Result `json:"result,omitempty"`
}

// ChannelOpt is a channel 「添加另一个聊天工具」 can add.
type ChannelOpt struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func channelName(id string) string {
	if id == "lark" {
		return "Lark"
	}
	return "钉钉"
}

func (s *Service) lineView(ctx context.Context, l Line) LineView {
	v := LineView{Line: l, ChannelName: channelName(l.Channel), ExecutorName: s.assistantName(l.Executor, l.ModelRef),
		Customs: s.customChoices()}
	if l.Executor == Custom && l.ModelRef == custommodel.Auto {
		v.AutoTiers = s.autoTiers()
	}
	if l.State == StatePaused {
		v.ReasonText = pauseText[l.Reason]
		if l.Executor == Custom {
			// Said by the model's name (第 6 版: 出错提示也按名字说).
			n := "「" + v.ExecutorName + "」"
			v.ReasonText = map[string]string{
				task.PauseLoginExpired:      n + "的 API key 不对或已失效，换好 key 后再查一次",
				task.PauseConfigCheckFailed: n + "没配完整或试跑没通过，去配置后再查一次",
			}[l.Reason]
		}
		if v.ReasonText == "" {
			v.ReasonText = "需要回到电脑前处理"
		}
		switch {
		case l.Executor == Custom:
			v.Repair = "verify"
		case l.Reason == task.PauseLoginExpired:
			v.Repair = "login"
		case l.Reason == task.PauseDependencyMissing:
			v.Repair = "auto"
		default:
			v.Repair = "verify"
		}
		key := repairKey(l.ID)
		if r, ok := s.lastResult(key); ok {
			r = withFixes(r, l.Executor)
			v.RepairResult = &r
		}
		v.Repairing = s.isRunning(key)
	}
	if d, _ := s.switchDraft(ctx, l.BindingID); d != nil {
		sr := &SwitchRun{Draft: d.ID, Executor: d.Executor, Name: s.assistantName(d.Executor, d.ModelRef), Running: s.isRunning(switchKey(l.BindingID))}
		if d.Executor == Custom {
			sr.Executor = customPrefix + d.ModelRef
		}
		if r, ok := s.lastResult(switchKey(l.BindingID)); ok {
			r = withFixes(r, d.Executor)
			sr.Result = &r
		}
		v.Switch = sr
	}
	if ws, err := s.Workspaces(ctx, l.Executor); err == nil && len(ws) == 0 {
		v.NoWorkspace = true
	}
	if r, ok := s.chans[l.Channel].(Reconfigurable); ok {
		v.CanReconfigure = true
		if online, code := r.Connection(s.bindingApp(ctx, l.BindingID)); !online {
			v.Offline = code
			v.ReconfigureText = reconfigureText(l.Channel, code)
		}
		if res, ok := s.lastResult(reconfKey(l.ID)); ok {
			v.ReconfigureResult = &res
		}
	}
	return v
}

func repairKey(lineID int64) string    { return "line/" + strconv.FormatInt(lineID, 10) }
func switchKey(bindingID int64) string { return "switch/" + strconv.FormatInt(bindingID, 10) }
func kindKey(profileID int64) string   { return "verify/" + strconv.FormatInt(profileID, 10) }

func (s *Service) configured(ctx context.Context, lines []Line) (*Configured, error) {
	c := &Configured{Intake: "open", Home: s.cfg.Home, Models: s.modelChoices()}
	if s.cfg.Models != nil && s.cfg.Models.Store != nil {
		if mv, err := s.ModelsView(ctx); err == nil {
			c.Custom = &mv
			c.Busy = c.Busy || mv.Adding || mv.Rechecking
		}
	}
	_ = s.db.QueryRowContext(ctx, `SELECT state FROM intake_state WHERE id=1`).Scan(&c.Intake)
	seen := map[int64]bool{}
	for _, l := range lines {
		lv := s.lineView(ctx, l)
		c.Busy = c.Busy || lv.Repairing || (lv.Switch != nil && lv.Switch.Running)
		c.Lines = append(c.Lines, lv)
		if seen[l.ProfileID] || l.ProfileID == 0 {
			continue
		}
		seen[l.ProfileID] = true
		if _, missing := s.kindsVerified(ctx, l.ProfileID); len(missing) > 0 {
			for _, k := range missing {
				m := MissingKind{Profile: l.ProfileID, Executor: l.Executor, Name: displayName(l.Executor), Kind: k, Label: runLabel,
					Running: s.isRunning(kindKey(l.ProfileID))}
				if r, ok := s.lastResult(kindKey(l.ProfileID)); ok {
					r = withFixes(r, l.Executor)
					m.Result = &r
				}
				c.Busy = c.Busy || m.Running
				c.Missing = append(c.Missing, m)
			}
		}
		if l.Executor == Kiro && c.Kiro == nil {
			p, err := s.profile(ctx, l.ProfileID)
			if err == nil {
				// The list lives in memory only, so after a restart (or
				// with the three-screen wizard, which has no model step) it
				// is empty and the page offers nothing but 「默认」. Load it
				// once; the page refreshes while it loads.
				key := strconv.FormatInt(p.ID, 10)
				s.mu.Lock()
				models, cached := s.models[key]
				s.mu.Unlock()
				if !cached && p.Login == "passed" {
					prof := *p
					s.goCheck("models/"+key, func(ctx context.Context) { s.fetchModels(ctx, prof) })
				}
				c.Busy = c.Busy || s.isRunning("models/"+key)
				c.Kiro = &ModelView{Profile: p.ID, Model: p.Model, Effort: p.Effort, Models: models, Efforts: Efforts}
			}
		}
	}
	var err error
	if c.Workspaces, err = s.Workspaces(ctx, ""); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.folder != nil {
		f := *s.folder
		f.Result = withFixes(f.Result, "") // the reason and what to do, as on 「选文件夹」
		c.Folder = &f
	}
	s.mu.Unlock()
	c.NoWindow = s.headless()
	c.Picking = s.isRunning(stepPick)
	c.Busy = c.Busy || c.Picking
	st := s.Settings()
	c.NotifyChat = st.NotifyBinding
	c.Features = Features{IDEPush: st.IDEPush, DailyStatus: st.DailyStatus, LarkMenu: st.LarkMenu}
	if st.IDEPush {
		c.PushTarget = s.pushTarget(ctx)
	}
	if s.cfg.Hooks != nil {
		if c.Hooks, err = s.cfg.Hooks.Plan(ctx); err != nil {
			s.logf("hook files: %v", err)
			c.Hooks = nil
		}
	}
	for _, id := range s.order {
		if l, _ := s.effectiveFor(ctx, id); l == nil {
			c.Channels = append(c.Channels, ChannelOpt{ID: id, Name: channelName(id)})
		}
	}
	for _, ex := range Executors {
		r := readiness{Executor: ex, Name: displayName(ex)}
		if d, ok := s.lastDetection(ex); ok {
			r.Found = d.Best()
			if r.Found != nil && r.Found.Verified {
				r.LoggedIn, _ = s.loginKnown(ex, r.Found.RealPath)
			}
		}
		r.Ready = r.Found != nil && r.Found.Verified && r.LoggedIn
		_ = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM executor_profile WHERE executor=? AND git_run_check='passed')`, ex).
			Scan(&r.Verified)
		for _, l := range lines {
			r.InLine = r.InLine || l.Executor == ex
		}
		r.Verifying = s.isRunning(execVerifyKey(ex))
		if res, ok := s.lastResult(execVerifyKey(ex)); ok {
			res = withFixes(res, ex)
			r.VerifyResult = &res
		}
		c.Busy = c.Busy || r.Verifying
		c.Executors = append(c.Executors, r)
	}
	if s.isRunning(stepAI) {
		c.Busy = true
	}
	return c, nil
}

// execVerifyKey is the record of an executor's 试跑 from the console's
// 「AI 助手」 (verifyExecutor).
func execVerifyKey(ex string) string { return "verify-executor/" + ex }

// verifyExecutor is 「试跑一次」 on the console's 「AI 助手」: the real-run
// verification of an executor no line runs, so 「/codex 内容」 in a chat
// can use it (task.Store.Submit picks its verified profile). No line
// changes.
func (s *Service) verifyExecutor(ctx context.Context, ex string) error {
	if !validExecutor(ex) {
		return ErrWorkspace{"没有这个 AI 助手"}
	}
	if s.isRunning(execVerifyKey(ex)) {
		return nil
	}
	d, ok := s.lastDetection(ex)
	if !ok {
		d = s.Detect(ctx, ex)
	}
	b := d.Best()
	if b == nil || !b.Verified {
		return ErrWorkspace{"先装好 " + displayName(ex)}
	}
	if l := s.CheckLogin(ctx, ex, b.RealPath); !l.LoggedIn {
		s.rememberLogin(ex, b.RealPath, l)
		return ErrWorkspace{"先登录 " + displayName(ex)}
	}
	if kinds, err := s.runKinds(ctx); err != nil {
		return err
	} else if len(kinds) == 0 {
		return ErrWorkspace{"先添加一个文件夹，再试跑"}
	}
	pid, err := s.ensureProfile(ctx, ex, b.RealPath, b.Version)
	if err != nil {
		return err
	}
	_ = s.setLoginState(ctx, pid, true)
	_ = s.forget(execVerifyKey(ex))
	s.goCheck(execVerifyKey(ex), func(ctx context.Context) {
		results, _ := s.verifyAll(ctx, pid, true)
		r := combineKinds(results)
		r.At = s.nowMs()
		_ = s.record(execVerifyKey(ex), r)
	})
	return nil
}

// switchExecutor is 「换成 …」 on a line: a draft with the same binding and
// the other executor's profile, verified for every live kind, then
// switched in atomically. The line keeps serving until then.
func (s *Service) switchExecutor(ctx context.Context, bindingID int64, ex string) error {
	d, ok := s.lastDetection(ex)
	if !ok {
		d = s.Detect(ctx, ex)
	}
	b := d.Best()
	if b == nil || !b.Verified {
		return ErrWorkspace{"先装好 " + displayName(ex)}
	}
	if l := s.CheckLogin(ctx, ex, b.RealPath); !l.LoggedIn {
		s.rememberLogin(ex, b.RealPath, l)
		return ErrWorkspace{"先登录 " + displayName(ex)}
	}
	pid, err := s.ensureProfile(ctx, ex, b.RealPath, b.Version)
	if err != nil {
		return err
	}
	_ = s.setLoginState(ctx, pid, true)
	draft, err := s.StartSwitch(ctx, bindingID, pid)
	if err != nil {
		return err
	}
	_ = s.forget(switchKey(bindingID))
	s.goCheck(switchKey(bindingID), func(ctx context.Context) {
		results, all := s.verifyAll(ctx, pid, false)
		r := combineKinds(results)
		r.At = s.nowMs()
		if all {
			if err := s.activate(ctx, draft); err != nil {
				s.logf("switch line: %v", err)
				r.Items = append(r.Items, Item{ID: "switch", Label: "切换", Status: Fail, Code: "run_failed"})
			}
		} else {
			_, _ = s.setLineState(ctx, draft, StateDraft, StateVerifying)
		}
		_ = s.record(switchKey(bindingID), r)
	})
	return nil
}

// repairLine re-runs the check behind a paused line's reason; a pass
// resumes it (design「线路暂停」).
func (s *Service) repairLine(ctx context.Context, lineID int64) error {
	l, err := s.lineByID(ctx, lineID)
	if err != nil || l == nil || !l.Effective {
		return ErrWorkspace{"没有这条线路"}
	}
	if l.State != StatePaused || l.Reason == task.PauseDependencyMissing {
		return nil
	}
	s.goCheck(repairKey(lineID), func(ctx context.Context) {
		var r Result
		// A custom model has no login: 「再查一次」 tries it again with the key
		// the owner changed (the real run covers the key).
		if l.Reason == task.PauseLoginExpired && l.Executor != Custom {
			p, err := s.profile(ctx, l.ProfileID)
			label := [][2]string{{"login", "已登录"}}
			if err != nil {
				r = Result{Items: chain(label, 0, Fail, "profile_missing")}
			} else if st := s.CheckLogin(ctx, p.Executor, p.CLIPath); !st.LoggedIn {
				_ = s.setLoginState(ctx, p.ID, false)
				r = Result{Items: chain(label, 0, Fail, st.Code)}
			} else {
				_ = s.setLoginState(ctx, p.ID, true)
				s.resumeLines(ctx, p.ID, task.PauseLoginExpired)
				r = Result{Items: chain(label, 1, Pass, ""), Note: st.Account}
			}
		} else {
			results, _ := s.verifyAll(ctx, l.ProfileID, true)
			r = combineKinds(results)
		}
		r.At = s.nowMs()
		_ = s.record(repairKey(lineID), r)
	})
	return nil
}

// verifyMissing runs the real run for the kinds a profile lacks.
func (s *Service) verifyMissing(profileID int64) {
	s.goCheck(kindKey(profileID), func(ctx context.Context) {
		results, _ := s.verifyAll(ctx, profileID, false)
		r := combineKinds(results)
		r.At = s.nowMs()
		_ = s.record(kindKey(profileID), r)
	})
}

// modelChoices are the custom models for the pickers.
func (s *Service) modelChoices() []ModelChoice {
	m := s.cfg.Models
	if m == nil || m.Store == nil {
		return nil
	}
	st, err := m.Store.Load()
	if err != nil || len(st.Models) == 0 {
		return nil
	}
	states := map[string]custommodel.State{}
	if m.Monitor != nil {
		for _, x := range m.Monitor.States() {
			states[x.ID] = x
		}
	}
	var out []ModelChoice
	for _, x := range st.Models {
		c := ModelChoice{ID: x.ID, Name: x.Name, Model: x.Model, Complete: m.Store.Complete(x), Effort: x.Effort, Efforts: x.Caps.Efforts}
		state, ok := states[x.ID]
		if !ok {
			state = custommodel.State{Complete: c.Complete}
		}
		c.State = state.Text()
		c.Ready = c.Complete && state.Err == nil && (state.Balance == nil || state.Balance.Available)
		out = append(out, c)
	}
	auto := ModelChoice{ID: custommodel.Auto, Name: custommodel.AutoName, Complete: m.Store.AutoComplete(), State: s.autoTiers()}
	auto.Ready = auto.Complete
	return append(out, auto)
}
