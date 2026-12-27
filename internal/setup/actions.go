package setup

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"agentrelay/internal/ops"
	"agentrelay/internal/task"
)

var errNoGUI = errors.New("setup: the GUI process is not available")

// ActionRequest is a POST from the page.
type ActionRequest struct {
	Action string            `json:"action"`
	Step   string            `json:"step,omitempty"`
	Value  string            `json:"value,omitempty"`
	Args   map[string]string `json:"args,omitempty"`
}

// checkFunc returns the check function of a step key.
func (s *Service) checkFunc(key string) (func(ctx context.Context) Result, bool) {
	switch key {
	case stepMove:
		return s.checkMove, true
	case stepBG:
		return s.checkBG, true
	case stepAI:
		return s.checkAI, true
	case stepInstall:
		return s.checkInstall, true
	case stepLogin:
		return s.checkLogin, true
	case stepRunCheck:
		return s.checkRunCheck, true
	case stepTest:
		return s.checkTest, true
	}
	if channel, id, ok := splitChannelKey(key); ok && s.chans[channel] != nil {
		p := s.chans[channel]
		return func(ctx context.Context) Result {
			r, err := p.Check(ctx, id)
			if err != nil {
				s.logf("channel check %s: %v", key, err)
				return Result{Items: []Item{{ID: "check", Label: "检查", Status: Fail, Code: "verify_failed"}}}
			}
			return r
		}, true
	}
	return nil, false
}

// Check starts a step's check function in the background (the check
// button and the poller). It records the result and, when a waiting check
// changed, posts a notification if the owner allowed them.
func (s *Service) Check(key string) error {
	fn, ok := s.checkFunc(key)
	if !ok {
		return ErrWorkspace{"这一步没有检查"}
	}
	ex := s.flow().Executor
	cli := s.bestCLI(ex)
	s.goCheck(key, func(ctx context.Context) {
		prev, had := s.lastResult(key)
		r := fn(ctx)
		r.At = s.nowMs()
		record := s.record
		switch {
		case key == stepLogin:
			record = func(key string, r Result) error { return s.recordForCLI(key, ex, cli, r) }
		case executorStep(key):
			record = func(key string, r Result) error { return s.recordFor(key, ex, r) }
		}
		if err := record(key, r); err != nil {
			s.logf("record %s: %v", key, err)
		}
		s.reconfigured(ctx, key, r)
		if had && prev.Waiting() && !r.same(prev) {
			s.notifyChange(ctx, key, r)
		}
	})
	return nil
}

// Do runs a page action.
func (s *Service) Do(ctx context.Context, a ActionRequest) error {
	switch a.Action {
	case "check":
		return s.Check(a.Step)
	case "opened":
		return s.state.update(func(p *persisted) {
			if p.Opened == nil {
				p.Opened = map[string]int64{}
			}
			p.Opened[a.Step] = s.nowMs()
		})
	case "ack":
		switch a.Step {
		case stepWelcome, stepRules:
			return s.ack(a.Step)
		case stepModel:
			return s.saveModel(ctx, a.Args["model"], a.Args["effort"])
		}
		return ErrWorkspace{"这一步不用确认"}
	case "choose":
		return s.choose(ctx, a.Step, a.Value)
	case "act":
		return s.act(ctx, a)
	case "notify":
		return s.requestNotifications(ctx)
	case "flow":
		return s.flowAction(ctx, a)
	case "settings":
		return s.settings(ctx, a.Args)
	case "workspace":
		return s.workspaceAction(ctx, a.Args)
	case "models":
		return s.ChangeModel(ctx, modelChangeOf(a.Args))
	case "line":
		return s.lineAction(ctx, a.Args)
	case "approve", "stop_task", "perm", "console_setting", "test_notify", "doctor", "health_recheck", "wt", "stop_bridge":
		return s.consoleAction(ctx, a)
	}
	return ErrWorkspace{"不认识的操作"}
}

func (s *Service) choose(ctx context.Context, step, value string) error {
	switch step {
	case stepIM:
		if s.chans[value] == nil {
			return ErrWorkspace{"没有这个聊天工具"}
		}
		return s.setFlow(func(f *Flow) { f.Channel = value })
	case stepAI:
		if ref, ok := strings.CutPrefix(value, customPrefix); ok {
			if err := s.chooseCustom(ref); err != nil {
				return err
			}
			_, _ = s.wizardProfile(ctx)
			return nil
		}
		if !validExecutor(value) {
			return ErrWorkspace{"没有这个 AI 助手"}
		}
		if err := s.setFlow(func(f *Flow) { f.Executor, f.ModelRef = value, "" }); err != nil {
			return err
		}
		_, _ = s.wizardProfile(ctx)
		return nil
	}
	return ErrWorkspace{"这一步不用选"}
}

// act runs a step's extra button or a failure's fix button.
func (s *Service) act(ctx context.Context, a ActionRequest) error {
	switch a.Value {
	case "open_login_items", "open_files_settings", "open_notifications":
		if s.cfg.GUI == nil {
			return errNoGUI
		}
		pane := map[string]SettingsPane{"open_login_items": PaneLoginItems, "open_files_settings": PaneFilesAndFolders,
			"open_notifications": PaneNotifications}[a.Value]
		return s.cfg.GUI.OpenSettings(ctx, pane)
	}
	switch a.Step {
	case stepEnv:
		return s.envAct(ctx, a)
	case stepMove:
		if a.Value == "skipmove" {
			return s.state.update(func(p *persisted) { p.Settings.SkipMove = true })
		}
	case stepInstall:
		switch a.Value {
		case "install":
			ex := s.flow().Executor
			s.goCheck(stepInstall, func(ctx context.Context) {
				s.installing.Store(true)
				defer s.installing.Store(false)
				r := s.install(ctx)
				r.At = s.nowMs()
				_ = s.recordFor(stepInstall, ex, r)
			})
			return nil
		case "pick":
			return s.pickExecutable(ctx)
		}
	case stepLogin:
		return s.loginAction(ctx, a.Value)
	case stepPick:
		switch a.Value {
		case "pick":
			return s.pickFolder(s.flow().Executor, 0)
		case "pickpath": // script mode: the folder's full path typed in
			return s.pathFolder(s.flow().Executor, a.Args["path"], 0)
		case "add":
			return s.addPending(ctx, a.Args["name"], a.Args["branch"])
		case "cancel":
			s.cancelPending()
			return nil
		}
	case stepTest:
		switch a.Value {
		case "yes", "no": // the first message: 「是我」 / 「不是我」 on the page
			ch := s.flow().Channel
			if _, ok := s.chans[ch].(FirstContact); !ok {
				return ErrWorkspace{"不认识的操作"}
			}
			if a.Value == "no" {
				return s.chans[ch].Reject(ctx)
			}
			bindMu.Lock()
			defer bindMu.Unlock()
			return s.confirmBinding(ctx, ch)
		case "seen":
			return s.seen(ctx)
		case "not_seen":
			s.notSeen(ctx)
			return nil
		case "restart":
			s.restartTrial(ctx)
			return nil
		case "retry":
			return s.retryTrial(ctx)
		}
	case stepDone:
		if a.Value == "finish" {
			return s.setFlow(func(f *Flow) { *f = Flow{} })
		}
	}
	if channel, id, ok := splitChannelKey(a.Step); ok && s.chans[channel] != nil {
		switch a.Value {
		case "yes":
			return s.confirmBinding(ctx, channel)
		case "no":
			if err := s.chans[channel].Reject(ctx); err != nil {
				return err
			}
			// The rejected code's results are gone with it: the step waits
			// for the new code (watchPhone checks it again).
			return s.forget(a.Step)
		}
		return s.chans[channel].Act(ctx, id, a.Value)
	}
	return ErrWorkspace{"不认识的操作"}
}

func (s *Service) pickExecutable(ctx context.Context) error {
	if s.cfg.GUI == nil {
		return errNoGUI
	}
	ex := s.flow().Executor
	s.goCheck(stepInstall, func(ctx context.Context) {
		path, err := s.cfg.GUI.PickExecutable(ctx)
		if err != nil {
			return
		}
		_ = s.state.update(func(p *persisted) {
			if p.Chosen == nil {
				p.Chosen = map[string]string{}
			}
			if p.Chosen[ex] != path && p.Flow.Executor == ex {
				// The login result was the other program's; the step
				// checks again for this one.
				delete(p.Records, stepLogin)
			}
			p.Chosen[ex] = path
		})
		r := s.checkInstall(ctx)
		r.At = s.nowMs()
		_ = s.recordFor(stepInstall, ex, r)
		if ex == s.flow().Executor {
			// A login check that ran on the program found before is gone
			// with it (recordForCLI drops one that ends after this).
			_ = s.forget(stepLogin)
		}
	})
	return nil
}

func (s *Service) loginAction(ctx context.Context, v string) error {
	p, err := s.wizardProfile(ctx)
	if err != nil {
		return err
	}
	if p == nil {
		return ErrWorkspace{"先装好 AI 助手"}
	}
	switch v {
	case "login":
		if err := s.StartLogin(p.Executor, p.CLIPath); err != nil {
			s.logf("start login: %v", err)
			_ = s.record(stepLogin, Result{At: s.nowMs(), Items: chain([][2]string{{"login", "已登录"}}, 0, Fail, "login_start_failed")})
			return nil
		}
		return s.forget(stepLogin)
	case "use_ide", "ide_off":
		if p.Executor != Kiro || s.cfg.IDELogin == nil {
			return ErrWorkspace{"这台 Mac 上用不了 Kiro IDE 的登录"}
		}
		if err := s.state.update(func(st *persisted) { st.Settings.KiroIDELogin = v == "use_ide" }); err != nil {
			return err
		}
		if v == "use_ide" {
			return s.Check(stepLogin)
		}
		return nil
	}
	return ErrWorkspace{"不认识的操作"}
}

// requestNotifications is 「提醒我」: only now does the GUI process ask
// macOS for permission.
func (s *Service) requestNotifications(ctx context.Context) error {
	if s.cfg.GUI == nil {
		return errNoGUI
	}
	granted, err := s.cfg.GUI.RequestNotifications(ctx)
	if err != nil {
		return err
	}
	return s.state.update(func(p *persisted) { p.Notify = NotifyState{Asked: true, Granted: granted} })
}

func (s *Service) flowAction(ctx context.Context, a ActionRequest) error {
	switch a.Value {
	case "add_channel":
		ch := a.Args["channel"]
		if ch != "" && s.chans[ch] == nil {
			return ErrWorkspace{"没有这个聊天工具"}
		}
		return s.setFlow(func(f *Flow) { *f = Flow{Adding: true, Channel: ch} })
	case "setup_executor":
		ex := a.Args["executor"]
		if !validExecutor(ex) {
			return ErrWorkspace{"没有这个 AI 助手"}
		}
		return s.setFlow(func(f *Flow) { *f = Flow{ExecutorOnly: true, Executor: ex} })
	case "back":
		lines, err := s.Lines(ctx)
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			return ErrWorkspace{"还没有配置完成的线路"}
		}
		return s.setFlow(func(f *Flow) { *f = Flow{} })
	}
	return ErrWorkspace{"不认识的操作"}
}

func (s *Service) settings(ctx context.Context, args map[string]string) error {
	if v, ok := args["ide_push"]; ok && v == "1" && s.cfg.Hooks != nil {
		if err := s.writeHooks(ctx, args["confirm_hooks"] == "1"); err != nil {
			return err
		}
	}
	if v, ok := args["intake"]; ok {
		if v != "open" && v != "paused" {
			return ErrWorkspace{"接单开关只有开和关"}
		}
		if _, err := s.tasks.SetIntake(ctx, task.IntakeInput{Paused: v == "paused", Source: task.IntakeFromSetup}); err != nil {
			return err
		}
	}
	if pid, ok := args["profile"]; ok {
		id, err := strconv.ParseInt(pid, 10, 64)
		if err != nil {
			return ErrWorkspace{"没有这个配置"}
		}
		if err := s.SetModel(ctx, id, args["model"], args["effort"]); err != nil {
			return err
		}
	}
	if v, ok := args["refresh_models"]; ok {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return ErrWorkspace{"没有这个配置"}
		}
		p, err := s.profile(ctx, id)
		if err != nil {
			return err
		}
		s.goCheck("models/"+v, func(ctx context.Context) {
			models, err := s.ListModels(ctx, p.CLIPath)
			if err != nil {
				s.logf("list models: %v", err)
				return
			}
			s.mu.Lock()
			s.models[v] = models
			s.mu.Unlock()
		})
	}
	var bad bool
	err := s.state.update(func(p *persisted) {
		if v, ok := args["notify_chat"]; ok {
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil || !s.hasEffective(ctx, id) {
				bad = true
				return
			}
			p.Settings.NotifyBinding = id
		}
		if v, ok := args["quiet"]; ok {
			if _, _, _, good := ops.ParseQuiet(v); !good {
				bad = true
				return
			}
			p.Settings.Quiet = v
		}
		for name, dst := range map[string]*bool{"ide_push": &p.Settings.IDEPush, "daily_status": &p.Settings.DailyStatus,
			"lark_menu": &p.Settings.LarkMenu} {
			if v, ok := args[name]; ok {
				*dst = v == "1"
			}
		}
	})
	if bad {
		return ErrWorkspace{"没有这个私聊"}
	}
	if err == nil && args["ide_push"] == "0" && s.cfg.Hooks != nil {
		// 关闭: only what AgentRelay wrote goes.
		if rerr := s.cfg.Hooks.Remove(ctx); rerr != nil {
			s.logf("remove hook files: %v", rerr)
			return ErrWorkspace{"IDE 完成推送已关闭，但有钩子文件没删掉，再点一次关闭试试"}
		}
	}
	return err
}

// writeHooks writes the hook file of every workspace the plan lists, except
// those where another file has the name. design: 开启前引导页列出要写的每个
// 文件夹和文件，本人确认后才写 — without confirmed it refuses when there is a
// file to write.
func (s *Service) writeHooks(ctx context.Context, confirmed bool) error {
	plans, err := s.cfg.Hooks.Plan(ctx)
	if err != nil {
		return err
	}
	var ids []int64
	for _, p := range plans {
		if p.State != HookConflict {
			ids = append(ids, p.FolderID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if !confirmed {
		return ErrWorkspace{"先看一下要写入的文件，再点「确认写入并开启」"}
	}
	if _, err := s.cfg.Hooks.Write(ctx, ids...); err != nil {
		s.logf("write hook files: %v", err)
		return ErrWorkspace{"钩子文件没写成功，IDE 完成推送没有开启"}
	}
	return nil
}

func (s *Service) workspaceAction(ctx context.Context, args map[string]string) error {
	id, _ := strconv.ParseInt(args["id"], 10, 64)
	switch args["op"] {
	case "pick": // a new workspace of args executor, or (id) one more folder of a Kiro workspace
		return s.pickFolder(args["executor"], id)
	case "path": // the same, the folder's full path typed in (script mode, no window)
		return s.pathFolder(args["executor"], args["path"], id)
	case "add":
		return s.addPending(ctx, args["name"], args["branch"])
	case "cancel":
		s.cancelPending()
		return nil
	case "rename":
		return s.RenameWorkspace(ctx, id, args["name"])
	case "remove":
		return s.RemoveWorkspace(ctx, id)
	case "remove_folder":
		folder, _ := strconv.ParseInt(args["folder"], 10, 64)
		return s.RemoveFolder(ctx, id, folder)
	case "trust_config":
		return s.TrustConfig(ctx, id, args["path"], args["sha256"])
	case "untrust_config":
		return s.UntrustConfig(ctx, id, args["path"])
	}
	return ErrWorkspace{"不认识的操作"}
}

func (s *Service) lineAction(ctx context.Context, args map[string]string) error {
	id, _ := strconv.ParseInt(args["id"], 10, 64)
	switch args["op"] {
	case "switch":
		if ref, ok := strings.CutPrefix(args["executor"], customPrefix); ok {
			return s.switchCustom(ctx, id, ref)
		}
		return s.switchExecutor(ctx, id, args["executor"])
	case "cancel_switch":
		d, err := s.switchDraft(ctx, id)
		if err != nil || d == nil {
			return err
		}
		_ = s.forget(switchKey(id))
		return s.CancelDraft(ctx, d.ID)
	case "repair":
		return s.repairLine(ctx, id)
	case "reconfigure":
		return s.startReconfigure(ctx, id)
	case "verify":
		s.verifyMissing(id)
		return nil
	case "verify_executor":
		return s.verifyExecutor(ctx, args["executor"])
	case "detect":
		return s.Check(stepAI)
	}
	return ErrWorkspace{"不认识的操作"}
}
