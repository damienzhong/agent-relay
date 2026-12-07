package setup

import (
	"context"
	"errors"
)

func (s *Service) viewPick(ctx context.Context) StepView {
	v := s.base(stepPick, StageWS)
	v.Actions = []Action{{ID: "pick", Label: "选择文件夹…", Kind: "pri"}}
	ws, _ := s.Workspaces(ctx)
	s.mu.Lock()
	folder := s.folder
	s.mu.Unlock()
	v.Data = map[string]any{"workspaces": ws, "folder": folder}
	if folder != nil {
		r := withFixes(folder.Result, "")
		v.Result = &r
	}
	v.Done = len(ws) > 0
	return finish(v)
}

// pickFolder shows the folder panel through the GUI process and analyses
// the answer in the background; the page shows the analysis.
func (s *Service) pickFolder() error {
	if s.cfg.GUI == nil {
		return errNoGUI
	}
	if !s.goCheck(stepPick, func(ctx context.Context) {
		path, err := s.cfg.GUI.PickFolder(ctx)
		if errors.Is(err, ErrCancelled) {
			return
		}
		if err != nil {
			s.logf("pick folder: %v", err)
			return
		}
		s.analyse(ctx, path, false)
	}) {
		return ErrWorkspace{"正在选文件夹"}
	}
	return nil
}

// analyse replaces the pending folder with a fresh analysis.
func (s *Service) analyse(ctx context.Context, path string, plain bool) {
	f, err := s.AnalyseFolder(ctx, path, plain)
	if err != nil {
		s.logf("analyse folder: %v", err)
		f = FolderInfo{Path: path, Result: Result{At: s.nowMs(), Items: chain(folderLabels, 0, Fail, "folder_unreadable")}}
	}
	s.mu.Lock()
	s.folder = &f
	s.mu.Unlock()
}

// reanalyse is the 「按普通文件夹处理」 box on the pending folder.
func (s *Service) reanalyse(plain bool) error {
	s.mu.Lock()
	f := s.folder
	s.mu.Unlock()
	if f == nil {
		return ErrWorkspace{"先选一个文件夹"}
	}
	if !s.goCheck(stepPick, func(ctx context.Context) { s.analyse(ctx, f.Path, plain) }) {
		return ErrWorkspace{"正在检查文件夹"}
	}
	return nil
}

// addPending is 「用这个文件夹」.
func (s *Service) addPending(ctx context.Context, name, branch string) error {
	s.mu.Lock()
	f := s.folder
	s.mu.Unlock()
	if f == nil {
		return ErrWorkspace{"先选一个文件夹"}
	}
	if name == "" {
		name = f.Name
	}
	if _, err := s.AddFolder(ctx, *f, name, branch); err != nil {
		return err
	}
	s.mu.Lock()
	s.folder = nil
	s.mu.Unlock()
	return nil
}

func (s *Service) cancelPending() {
	s.mu.Lock()
	s.folder = nil
	s.mu.Unlock()
}

func (s *Service) viewRules() StepView {
	v := s.base(stepRules, StageWS)
	v.Done = s.acked(stepRules)
	v.Data = map[string]any{"acked": v.Done}
	v = finish(v)
	v.CanNext = true // the page enables 「授权这个文件夹」 once 「我知道了」 is ticked; the button records it
	return v
}

func kindLabel(kind string) string {
	if kind == KindGit {
		return "git 仓库"
	}
	return "普通文件夹"
}

func (s *Service) viewRunCheck(ctx context.Context, p *profile) StepView {
	v := s.base(stepRunCheck, StageWS)
	if p == nil {
		v.Block = "先在「连接 AI 助手」里装好并登录"
		return finish(v)
	}
	v.OK = displayName(p.Executor) + " 可以干活了。"
	kinds, _ := s.liveKinds(ctx)
	type kindState struct {
		Kind  string `json:"kind"`
		Label string `json:"label"`
		State string `json:"state"`
	}
	var ks []kindState
	for _, k := range kinds {
		ks = append(ks, kindState{Kind: k, Label: kindLabel(k), State: p.Checks[k]})
	}
	v.Data = map[string]any{"executor": p.Executor, "name": displayName(p.Executor), "kinds": ks}
	if len(kinds) == 0 {
		v.Block = "先添加一个工作文件夹"
		return finish(v)
	}
	v.Done, _ = s.kindsVerified(ctx, p.ID)
	if !v.Done && v.Result != nil && v.Result.Passed() {
		// A pass of another executor (or of kinds since added): this one
		// still has to run, so the step offers 试跑一次 again.
		v.Result = nil
	}
	return finish(v)
}

// checkRunCheck runs the real-run verification for every live workspace
// kind the wizard's executor has not passed, and combines the results.
func (s *Service) checkRunCheck(ctx context.Context) Result {
	p, err := s.wizardProfile(ctx)
	if err != nil || p == nil {
		return Result{Items: chain(verifyLabels[Kiro], 0, Fail, "profile_missing")}
	}
	results, _ := s.verifyAll(ctx, p.ID, false)
	return combineKinds(results)
}

// combineKinds merges per-kind results; with two kinds the labels say
// which.
func combineKinds(results map[string]Result) Result {
	var out Result
	for _, k := range []string{KindGit, KindPlain} {
		r, ok := results[k]
		if !ok {
			continue
		}
		for _, it := range r.Items {
			if len(results) > 1 {
				it.ID, it.Label = k+"/"+it.ID, kindLabel(k)+"："+it.Label
			}
			out.Items = append(out.Items, it)
		}
		if r.Note != "" {
			out.Note = r.Note
		}
	}
	if len(out.Items) == 0 {
		out.Items = []Item{{ID: "verified", Label: "已经试跑过", Status: Pass}}
	}
	return out
}
