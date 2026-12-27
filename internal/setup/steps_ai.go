package setup

import (
	"context"
	"strconv"
	"strings"

	"agentrelay/internal/kiroauth"
)

// viewAI is 「选 AI 助手」: both executors with what was found.
func (s *Service) viewAI(ctx context.Context, f Flow) StepView {
	v := s.base(stepAI, StageAI)
	var execs []readiness
	known := true
	for _, ex := range Executors {
		r := readiness{Executor: ex, Name: displayName(ex)}
		if d, ok := s.lastDetection(ex); ok {
			r.Found = d.Best()
			if r.Found != nil && r.Found.Verified {
				r.LoggedIn, _ = s.loginKnown(ex, r.Found.RealPath)
			}
			r.Ready = r.Found != nil && r.Found.Verified && r.LoggedIn
		} else {
			known = false
		}
		execs = append(execs, r)
	}
	if !known && !v.Running {
		_ = s.Check(stepAI)
		v.Running = true
	}
	v.Data = map[string]any{"executors": execs, "chosen": f.Executor}
	v.Done = f.Executor != ""
	return finish(v)
}

// checkAI detects both executors and their logins. When the owner has
// not chosen yet and exactly one is installed and logged in, it is chosen
// (R2.1); with two the owner chooses, with none the next steps install.
func (s *Service) checkAI(ctx context.Context) Result {
	var ready []string
	var items []Item
	for _, ex := range Executors {
		r := s.readyState(ctx, ex)
		it := Item{ID: ex, Label: displayName(ex), Status: Pass}
		switch {
		case r.Ready:
			it.Detail = "已装好并登录：" + r.Found.Version
			ready = append(ready, ex)
		case r.Found != nil && r.Found.Verified:
			it.Detail = "已装好，还没登录"
		case r.Found != nil:
			it.Detail = "装的版本没经过验证：" + r.Found.Version
		default:
			it.Detail = "本机没装"
		}
		items = append(items, it)
	}
	if len(ready) == 1 {
		_ = s.setFlow(func(f *Flow) {
			if f.Executor == "" {
				f.Executor = ready[0]
			}
		})
	}
	return Result{Items: items}
}

// wizardProfile is the executor profile of the flow's executor: the best
// verified CLI of the latest detection, or the newest profile before any
// detection ran. The channel draft is pointed at it.
func (s *Service) wizardProfile(ctx context.Context) (*profile, error) {
	f := s.flow()
	if f.Executor == "" {
		return nil, nil
	}
	var p *profile
	if f.Executor == Custom {
		id, err := s.ensureCustomProfile(ctx, f.ModelRef)
		if err != nil {
			return nil, err
		}
		_ = s.setLoginState(ctx, id, s.customComplete(f.ModelRef))
		if p, err = s.profile(ctx, id); err != nil {
			return nil, err
		}
	} else if d, ok := s.lastDetection(f.Executor); ok {
		b := d.Best()
		if b == nil || !b.Verified {
			return nil, nil
		}
		id, err := s.ensureProfile(ctx, f.Executor, b.RealPath, b.Version)
		if err != nil {
			return nil, err
		}
		if p, err = s.profile(ctx, id); err != nil {
			return nil, err
		}
	} else {
		var err error
		if p, err = s.latestProfile(ctx, f.Executor); err != nil || p == nil {
			return nil, err
		}
	}
	if f.Channel != "" {
		if d, _ := s.channelDraft(ctx, f.Channel); d != nil && d.ProfileID != p.ID {
			_ = s.setDraftExecutor(ctx, d.ID, p.ID)
		}
	}
	return p, nil
}

func (s *Service) viewInstall(ctx context.Context, ex string) StepView {
	v := s.base(stepInstall, StageAI)
	name, ver := displayName(ex), verifiedVersion(ex)
	v.Heading = "安装 " + name
	v.Why = "AgentRelay 通过 " + name + " 让 AI 干活。已经装过的话这一步会自动跳过。"
	_, offered := s.installSource(ex)
	if !offered {
		// No 「一键安装」 button: the texts must not send the owner to it.
		v.How = []string{"点「我自己装」，在新标签页打开官方的安装说明，按说明装好", "装好后回到这里，点「我已装好，重新检测」",
			"装在别的地方的话，点「选择可执行文件…」指给我"}
	}
	if v.Result != nil {
		r := *v.Result
		if !offered {
			r = selfInstallFixes(r, name, ver)
		}
		r = withFixes(r, ex)
		v.Result = &r
	}
	d, ok := s.lastDetection(ex)
	if !ok && v.Result == nil && !v.Running {
		_ = s.Check(stepInstall)
		v.Running = true
	}
	v.Actions = nil
	if offered {
		v.Actions = append(v.Actions, Action{ID: "install", Label: "一键安装", Kind: "pri"})
	}
	v.Actions = append(v.Actions, Action{ID: "self", Label: "我自己装", Kind: "ext", URL: officialInstallPage(ex)},
		Action{ID: "pick", Label: "选择可执行文件…", Kind: "link"})
	v.Data = map[string]any{"executor": ex, "name": name, "version": ver, "found": d.Found, "offered": offered,
		"installing": s.isRunning(stepInstall) && s.installing.Load()}
	if b := d.Best(); b != nil && b.Verified {
		v.Done = true
		if v.Result == nil || !v.Result.Passed() {
			v.Skipped = "已检测到 " + name + " " + b.Version + "，不用安装。"
		}
	}
	return finish(v)
}

// selfInstallFixes are the install step's reasons and fixes when 「一键安装」
// is not offered: the catalog's texts send the owner to that button.
func selfInstallFixes(r Result, name, ver string) Result {
	texts := map[string]Fix{
		"not_found": {Title: "没找到 " + name, Text: "点「我自己装」，按官方说明装好后点「重新检测」。装在别的地方的话，点「选择可执行文件…」指给我。"},
		"version_unverified": {Title: "你装的 " + name + " 版本太旧",
			Text: "AgentRelay 需要 " + ver + " 或更新的版本。按官方说明装好后点「重新检测」；装在别的地方的话，点「选择可执行文件…」指给我。"},
		"version_unreadable": {Title: "读不出版本", Text: "这个文件好像不是 AI 助手的命令行程序。点「选择可执行文件…」换一个，或者点「我自己装」。"},
	}
	out := r
	out.Items = append([]Item(nil), r.Items...)
	for i := range out.Items {
		if f, ok := texts[out.Items[i].Code]; ok && out.Items[i].Status == Fail {
			out.Items[i].Fix = &f
		}
	}
	return out
}

func detectLabels(ex string) [][2]string {
	return [][2]string{{"found", "找到 " + displayName(ex)}, {"version", "版本可用（" + verifiedVersion(ex) + "）"}}
}

// checkInstall detects the chosen executor again (「我已装好，重新检测」).
func (s *Service) checkInstall(ctx context.Context) Result {
	ex := s.flow().Executor
	if ex == "" {
		return Result{Items: chain(detectLabels(Kiro), 0, Fail, "profile_missing")}
	}
	d := s.Detect(ctx, ex)
	labels := detectLabels(ex)
	b := d.Best()
	switch {
	case b == nil:
		return Result{Items: chain(labels, 0, Fail, "not_found")}
	case b.Error != "":
		r := Result{Items: chain(labels, 1, Fail, "version_unreadable")}
		r.Items[0].Detail = b.RealPath
		return r
	case !b.Verified:
		r := Result{Items: chain(labels, 1, Fail, "version_unverified")}
		r.Items[0].Detail, r.Items[1].Detail = b.RealPath, "找到的是 "+b.Version
		return r
	}
	r := Result{Items: chain(labels, 2, Pass, "")}
	r.Items[0].Detail, r.Items[1].Detail = b.RealPath, b.Version
	if id, err := s.ensureProfile(ctx, ex, b.RealPath, b.Version); err == nil {
		s.resumeLines(ctx, id, "version_unverified")
	}
	return r
}

// install is 「一键安装」; the result is shown on 「安装」.
func (s *Service) install(ctx context.Context) Result {
	ex := s.flow().Executor
	r, path := s.Install(ctx, ex)
	if path != "" {
		s.Detect(ctx, ex)
	}
	return r
}

func (s *Service) viewLogin(ctx context.Context, ex string, p *profile) StepView {
	v := s.base(stepLogin, StageAI)
	t := loginText[ex]
	v.Heading, v.How, v.Adv = t.Heading, t.How, t.Adv
	label := "在浏览器里登录 Kiro"
	switch ex {
	case Codex:
		label = "用 ChatGPT 账号登录"
	case Claude:
		label = "在浏览器里登录 Claude"
	}
	v.Actions = []Action{{ID: "login", Label: label, Kind: "pri"}}
	data := map[string]any{"executor": ex, "login": s.loginState(ex)}
	if ex == Kiro && s.cfg.IDELogin != nil {
		var on bool
		s.state.read(func(st *persisted) { on = st.Settings.KiroIDELogin })
		data["ide"] = map[string]bool{"present": s.cfg.IDELogin.Present(), "enabled": on}
	}
	v.Data = data
	if p == nil {
		v.Block = "先装好 " + displayName(ex)
		return finish(v)
	}
	if ls := s.loginState(ex); v.Result == nil && !v.Running && !ls.Started {
		_ = s.Check(stepLogin)
		v.Running = true
	}
	v.Done = p.Login == "passed"
	return finish(v)
}

// checkLogin syncs the Kiro IDE login first when the owner turned that on,
// then runs the executor's login check and records it on the profile.
func (s *Service) checkLogin(ctx context.Context) Result {
	label := [][2]string{{"login", "已登录"}}
	p, err := s.wizardProfile(ctx)
	if err != nil || p == nil {
		return Result{Items: chain(label, 0, Fail, "profile_missing")}
	}
	var note string
	if p.Executor == Kiro && s.cfg.IDELogin != nil {
		var on bool
		s.state.read(func(st *persisted) { on = st.Settings.KiroIDELogin })
		if on {
			res, err := s.cfg.IDELogin.Sync(ctx)
			switch {
			case err != nil:
				return Result{Items: chain(label, 0, Fail, "ide_sync_failed")}
			case res.Status == kiroauth.IDENotLoggedIn:
				return Result{Items: chain(label, 0, Fail, "ide_not_logged_in")}
			case res.Status == kiroauth.IDEUnsupported:
				return Result{Items: chain(label, 0, Fail, "ide_unsupported")}
			}
			note = "用的是 Kiro IDE 的登录。"
		}
	}
	l := s.CheckLogin(ctx, p.Executor, p.CLIPath)
	s.rememberLogin(p.Executor, p.CLIPath, l)
	_ = s.setLoginState(ctx, p.ID, l.LoggedIn)
	if !l.LoggedIn {
		return Result{Items: chain(label, 0, Fail, l.Code)}
	}
	s.endLogin(p.Executor)
	s.resumeLines(ctx, p.ID, "login_expired")
	if note == "" {
		note = l.Account
	}
	return Result{Items: chain(label, 1, Pass, ""), Note: note}
}

func (s *Service) viewModel(ctx context.Context, ex string, p *profile) StepView {
	v := s.base(stepModel, StageAI)
	data := map[string]any{"executor": ex, "habits": habitsText[ex]}
	v.Data = data
	if p == nil {
		v.Block = "先装好 " + displayName(ex)
		return finish(v)
	}
	if ex == Kiro {
		key := strconv.FormatInt(p.ID, 10)
		s.mu.Lock()
		models, cached := s.models[key]
		s.mu.Unlock()
		if !cached && p.Login == "passed" && !v.Running {
			prof := *p
			s.goCheck(stepModel, func(ctx context.Context) { s.fetchModels(ctx, prof) })
			v.Running = true
		}
		data["models"], data["model"], data["effort"], data["efforts"] = models, p.Model, p.Effort, Efforts
	}
	v.Done = s.acked(modelAck(p.ID))
	v.CanNext = v.Block == ""
	return v
}

func modelAck(profileID int64) string { return "model/" + strconv.FormatInt(profileID, 10) }

// fetchModels loads the model list (kiro-cli chat --list-models). A
// failure leaves an empty list: the default model still works.
func (s *Service) fetchModels(ctx context.Context, p profile) {
	models, err := s.ListModels(ctx, p.CLIPath)
	if err != nil {
		s.logf("list models: %v", err)
	}
	s.mu.Lock()
	s.models[strconv.FormatInt(p.ID, 10)] = models
	s.mu.Unlock()
}

// saveModel is 「继续」 on 「选模型」.
func (s *Service) saveModel(ctx context.Context, model, effort string) error {
	p, err := s.wizardProfile(ctx)
	if err != nil {
		return err
	}
	if p == nil {
		return ErrWorkspace{"先装好 AI 助手"}
	}
	if p.Executor == Kiro {
		if err := s.SetModel(ctx, p.ID, strings.TrimSpace(model), strings.TrimSpace(effort)); err != nil {
			return err
		}
	}
	return s.ack(modelAck(p.ID))
}
