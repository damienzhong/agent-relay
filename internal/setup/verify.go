package setup

import (
	"context"
	"os"
	"path/filepath"

	"agentrelay/internal/executor"
	"agentrelay/internal/task"
)

// verifyLabels are the design's checks of the real run, per executor
// (design「验通」). The verifier fills them in; when it cannot run at all the
// first item fails.
var verifyLabels = map[string][][2]string{
	Kiro: {
		{"version", "版本在已验证列表中"},
		{"selfcheck", "安全检查（钩子自检）通过"},
		{"login", "登录有效"},
		{"engine", "新版引擎（v3）"},
		{"sandbox", "沙箱已开启（seatbelt）"},
		{"guard", "AI 的每个动作都先经过 AgentRelay"},
	},
	Codex: {
		{"version", "版本在已验证列表中"},
		{"config", "配置核对通过（config/read）"},
		{"login", "登录有效"},
		{"sandbox", "沙箱核对通过（thread/start）"},
		{"approval", "要你确认的动作会停下来等你"},
	},
}

// VerifyLabels returns the items of exec's real-run verification in order,
// for verifiers to fill in.
func VerifyLabels(exec string) [][2]string { return verifyLabels[exec] }

// verifyKind runs the real-run verification of a profile for one
// workspace kind in a synthetic directory under the application data
// directory, records the outcome on executor_profile and removes the
// directory. An effort the model refuses is cleared (R2.3).
func (s *Service) verifyKind(ctx context.Context, profileID int64, kind string) Result {
	p, err := s.profile(ctx, profileID)
	if err != nil {
		return Result{At: s.nowMs(), Items: []Item{{ID: "version", Label: "找到 AI 助手", Status: Fail, Code: "profile_missing"}}}
	}
	labels := verifyLabels[p.Executor]
	fail := func(code string) Result {
		return Result{At: s.nowMs(), Items: chain(labels, 0, Fail, code)}
	}
	if s.cfg.Verifier == nil {
		return fail("verifier_missing")
	}
	req := VerifyRequest{Executor: p.Executor, CLIPath: p.CLIPath, HomeDir: p.HomeDir, Model: p.Model, Effort: p.Effort, Kind: kind,
		Env: executor.Env{Path: s.loginPath(), Home: s.cfg.Home, User: s.cfg.User, TmpDir: s.cfg.TmpDir, Lang: s.lang(), DataDir: s.cfg.DataDir}}
	if kind == KindGit {
		git, ok := s.findGit(ctx)
		if !ok {
			return fail("git_missing")
		}
		req.Git = git
	}
	root := filepath.Join(s.cfg.DataDir, "verify")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fail("verify_dir")
	}
	dir, err := os.MkdirTemp(root, kind+"-")
	if err != nil {
		return fail("verify_dir")
	}
	defer os.RemoveAll(dir)
	req.Dir = dir
	vr, err := s.cfg.Verifier.Verify(ctx, req)
	if err != nil {
		s.logf("verify %s %s: %v", p.Executor, kind, err)
		return fail("verify_failed")
	}
	r := Result{At: s.nowMs(), Items: vr.Items}
	passed := vr.Passed()
	if err := s.tasks.SetRunCheck(ctx, profileID, kind, passed); err != nil {
		s.logf("record run check: %v", err)
	}
	if len(vr.EffortOffers) > 0 && p.Effort != "" {
		_ = s.SetModel(ctx, profileID, p.Model, "")
		r.Note = "所选模型不支持 effort「" + p.Effort + "」，已改回默认。它支持：" + joinWords(vr.EffortOffers)
	}
	return r
}

// verifyAll verifies every live workspace kind not yet passed for the
// profile; it reports the results per kind and whether all passed. Paused
// lines of the profile come back when all passed.
func (s *Service) verifyAll(ctx context.Context, profileID int64, force bool) (map[string]Result, bool) {
	kinds, err := s.liveKinds(ctx)
	out := map[string]Result{}
	if err != nil || len(kinds) == 0 {
		return out, false
	}
	p, err := s.profile(ctx, profileID)
	if err != nil {
		return out, false
	}
	all := true
	for _, k := range kinds {
		if !force && p.Checks[k] == "passed" {
			continue
		}
		r := s.verifyKind(ctx, profileID, k)
		out[k] = r
		all = all && r.Passed()
	}
	if all {
		s.resumeLines(ctx, profileID, task.PauseGuardSelfcheckFailed, task.PauseConfigCheckFailed, task.PauseVersionUnverified,
			task.PauseLoginExpired)
	}
	return out, all
}

// kindsVerified reports whether the profile passed the real run for every
// live workspace kind, and lists the ones missing.
func (s *Service) kindsVerified(ctx context.Context, profileID int64) (bool, []string) {
	kinds, err := s.liveKinds(ctx)
	if err != nil || len(kinds) == 0 {
		return false, nil
	}
	p, err := s.profile(ctx, profileID)
	if err != nil {
		return false, kinds
	}
	var missing []string
	for _, k := range kinds {
		if p.Checks[k] != "passed" {
			missing = append(missing, k)
		}
	}
	return len(missing) == 0, missing
}

func joinWords(ws []string) string {
	out := ""
	for i, w := range ws {
		if i > 0 {
			out += "、"
		}
		out += w
	}
	return out
}
