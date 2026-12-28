package setup

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
)

func (s *Service) viewPick(ctx context.Context) StepView {
	v := s.base(stepPick, StageWS)
	v.Actions = []Action{{ID: "pick", Label: "选择文件夹…", Kind: "pri"}}
	noWindow := s.headless()
	if noWindow {
		v.Actions = []Action{{ID: "pickpath", Label: "用这个文件夹", Kind: "pri"}}
	}
	exec := s.flow().Executor
	var ws []Workspace
	if exec != "" {
		ws, _ = s.Workspaces(ctx, exec)
	}
	s.mu.Lock()
	folder := s.folder
	s.mu.Unlock()
	v.Data = map[string]any{"workspaces": ws, "folder": folder, "executor": exec, "name": displayName(exec), "no_window": noWindow}
	if folder != nil {
		r := withFixes(folder.Result, "")
		v.Result = &r
	}
	v.Done = len(ws) > 0
	return finish(v)
}

// pickFolder shows the folder panel through the GUI process and analyses
// the answer in the background, for a new workspace of exec or (into) one
// more folder of a Kiro workspace; the page shows the analysis.
func (s *Service) pickFolder(exec string, into int64) error {
	if s.cfg.GUI == nil {
		return errNoGUI
	}
	if !validExecutor(exec) {
		return ErrWorkspace{"先选好给哪个 AI 助手用"}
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
		s.analyse(ctx, path, exec, into)
	}) {
		return ErrWorkspace{"正在选文件夹"}
	}
	return nil
}

// pathFolder is the script-mode 「添加工作区」: the folder's full path typed
// in the setup page instead of a window (see HeadlessGUI). It is analysed
// the same way as a picked folder.
func (s *Service) pathFolder(exec, path string, into int64) error {
	if !validExecutor(exec) {
		return ErrWorkspace{"先选好给哪个 AI 助手用"}
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return ErrWorkspace{"先写上文件夹的完整路径"}
	}
	if !filepath.IsAbs(path) {
		return ErrWorkspace{"要写完整路径，以 / 开头，例如 /Users/你/项目"}
	}
	if !s.goCheck(stepPick, func(ctx context.Context) {
		s.analyse(ctx, path, exec, into)
	}) {
		return ErrWorkspace{"正在选文件夹"}
	}
	return nil
}

// analyse replaces the pending folder with a fresh analysis.
func (s *Service) analyse(ctx context.Context, path, exec string, into int64) {
	f, err := s.AnalyseFolder(ctx, path, exec, into)
	if err != nil {
		s.logf("analyse folder: %v", err)
		f = FolderInfo{Executor: exec, Into: into, Path: path,
			Result: Result{At: s.nowMs(), Items: chain(folderLabels, 0, Fail, "folder_unreadable")}}
	}
	s.mu.Lock()
	s.folder = &f
	s.mu.Unlock()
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

// runLabel names the one real-run verification (design「验通」): a run in
// a synthetic repository in the application data directory, never in the
// owner's folders.
const runLabel = "在合成的临时仓库里试跑"

func (s *Service) viewRunCheck(ctx context.Context, p *profile) StepView {
	v := s.base(stepRunCheck, StageWS)
	if p == nil {
		v.Block = "先在「连接 AI 助手」里装好并登录"
		return finish(v)
	}
	name := s.assistantName(p.Executor, p.Model)
	v.OK = name + " 可以干活了。"
	kinds, _ := s.runKinds(ctx)
	type kindState struct {
		Kind  string `json:"kind"`
		Label string `json:"label"`
		State string `json:"state"`
	}
	var ks []kindState
	for _, k := range kinds {
		ks = append(ks, kindState{Kind: k, Label: runLabel, State: p.Checks[k]})
	}
	v.Data = map[string]any{"executor": p.Executor, "name": name, "kinds": ks}
	if len(kinds) == 0 {
		v.Block = "先添加一个工作文件夹"
		return finish(v)
	}
	v.Done, _ = s.kindsVerified(ctx, p.ID)
	if !v.Done && v.Result != nil && v.Result.Passed() {
		// A pass of another executor: this one still has to run, so the
		// step offers 试跑一次 again.
		v.Result = nil
	}
	return finish(v)
}

// checkRunCheck runs the real-run verification of the wizard's executor
// unless it passed.
func (s *Service) checkRunCheck(ctx context.Context) Result {
	p, err := s.wizardProfile(ctx)
	if err != nil || p == nil {
		return Result{Items: chain(verifyLabels[Kiro], 0, Fail, "profile_missing")}
	}
	results, _ := s.verifyAll(ctx, p.ID, false)
	return combineKinds(results)
}

// combineKinds is the result of verifyAll's one run, or 已经试跑过 when it
// had passed before.
func combineKinds(results map[string]Result) Result {
	var out Result
	for _, k := range []string{KindGit} {
		r, ok := results[k]
		if !ok {
			continue
		}
		out.Items = append(out.Items, r.Items...)
		if r.Note != "" {
			out.Note = r.Note
		}
	}
	if len(out.Items) == 0 {
		out.Items = []Item{{ID: "verified", Label: "已经试跑过", Status: Pass}}
	}
	return out
}
