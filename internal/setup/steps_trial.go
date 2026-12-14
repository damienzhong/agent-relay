package setup

import (
	"context"
	"errors"
)

// trial is the in-memory state of 「试一下」 for a draft: the challenge the
// provider gave and whether the owner said the phone shows nothing. A
// restart loses it and a new challenge is made (design: 过期的挑战可以重新
// 生成).
type trial struct {
	challenge Challenge
	notSeen   bool
}

func (s *Service) viewTest(ctx context.Context, f Flow) StepView {
	v := s.base(stepTest, StageTest)
	if f.Channel == "" {
		v.Block = "先连接聊天工具"
		return finish(v)
	}
	d, _ := s.channelDraft(ctx, f.Channel)
	if d == nil {
		if l, _ := s.effectiveFor(ctx, f.Channel); l != nil {
			v.Done = true
			v.Result = nil
			return finish(v)
		}
		if fc, ok := s.chans[f.Channel].(FirstContact); ok {
			return s.viewContact(ctx, v, f, fc)
		}
		v.Block = "先连接聊天工具"
		return finish(v)
	}
	if fc, ok := s.chans[f.Channel].(FirstContact); ok {
		return s.viewContactBound(ctx, v, f, fc, d)
	}
	ready, missing := false, []string(nil)
	if d.ProfileID != 0 {
		ready, missing = s.kindsVerified(ctx, d.ProfileID)
	}
	if !ready {
		v.Block = "先在「选工作文件夹」里试跑一次"
		v.Data = map[string]any{"missing": missing}
		return finish(v)
	}
	s.mu.Lock()
	t := s.trials[d.ID]
	s.mu.Unlock()
	if t == nil {
		c, err := s.chans[f.Channel].StartVerify(ctx, d.BindingID)
		if err != nil {
			s.logf("start verification: %v", err)
			v.Block = "现在开始不了验证，稍后再试"
			return finish(v)
		}
		t = &trial{challenge: c}
		s.mu.Lock()
		s.trials[d.ID] = t
		s.mu.Unlock()
		_, _ = s.setLineState(ctx, d.ID, StateWaiting, StateDraft, StateWaiting, StateVerifying)
		_ = s.forget(stepTest)
		v.Result = nil
	}
	seen := v.Result != nil && v.Result.Passed()
	if w := trialWait(v.Result); w != "" {
		v.Wait = w
	}
	v.Data = map[string]any{"challenge": t.challenge, "ask_seen": seen, "not_seen": t.notSeen}
	return finish(v)
}

// trialWait is the wait text for the link the trial still waits for once
// the message arrived (the page kept saying 「等你从手机发消息…」 while it
// waited for the owner to tap 「收到了」 on the card).
func trialWait(r *Result) string {
	if r == nil {
		return ""
	}
	for _, it := range r.Items {
		if it.Status != Waiting {
			continue
		}
		switch it.ID {
		case "card_sent", "card_updated":
			return "收到你的消息了，正在给手机发卡片…"
		case "button":
			return "看手机：在卡片上点「收到了」…"
		}
		return ""
	}
	return ""
}

// checkTest is the provider's verification status for the draft; the line
// moves to verifying once the message arrived.
func (s *Service) checkTest(ctx context.Context) Result {
	f := s.flow()
	d, _ := s.channelDraft(ctx, f.Channel)
	if d == nil || s.chans[f.Channel] == nil {
		return Result{Items: []Item{{ID: "message", Label: "收到你的消息", Status: Fail, Code: "profile_missing"}}}
	}
	r, err := s.chans[f.Channel].VerifyStatus(ctx, d.BindingID)
	if err != nil {
		return Result{Items: []Item{{ID: "message", Label: "收到你的消息", Status: Fail, Code: "verify_failed"}}}
	}
	if len(r.Items) > 0 && r.Items[0].Status == Pass {
		_, _ = s.setLineState(ctx, d.ID, StateVerifying, StateWaiting)
	}
	return r
}

// seen is 「看到了」: with every verification item passed the draft
// becomes the line.
func (s *Service) seen(ctx context.Context) error {
	f := s.flow()
	d, err := s.channelDraft(ctx, f.Channel)
	if err != nil {
		return err
	}
	if d == nil {
		return errors.New("setup: no draft to verify")
	}
	r, ok := s.lastResult(stepTest)
	if !ok || !r.Passed() {
		return ErrWorkspace{"验证还没全部通过"}
	}
	if ok, _ := s.kindsVerified(ctx, d.ProfileID); !ok {
		return ErrWorkspace{"先试跑一次"}
	}
	if err := s.activate(ctx, d.ID); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.trials, d.ID)
	s.mu.Unlock()
	return nil
}

func (s *Service) notSeen(ctx context.Context) {
	d, _ := s.channelDraft(ctx, s.flow().Channel)
	if d == nil {
		return
	}
	s.mu.Lock()
	if t := s.trials[d.ID]; t != nil {
		t.notSeen = true
	}
	s.mu.Unlock()
}

// restartTrial makes a new challenge.
func (s *Service) restartTrial(ctx context.Context) {
	d, _ := s.channelDraft(ctx, s.flow().Channel)
	if d == nil {
		return
	}
	s.mu.Lock()
	delete(s.trials, d.ID)
	s.mu.Unlock()
}

// retryTrial is 「重试」 on a failed verification link: the channel sends or
// updates the card again and the check starts over; a channel that cannot
// gets a new challenge (「换一条」).
func (s *Service) retryTrial(ctx context.Context) error {
	ch := s.flow().Channel
	rt, ok := s.chans[ch].(VerifyRetrier)
	if !ok {
		s.restartTrial(ctx)
		return s.forget(stepTest)
	}
	var id int64
	if d, _ := s.channelDraft(ctx, ch); d != nil {
		id = d.BindingID
	}
	if err := rt.RetryVerify(ctx, id); err != nil {
		return err
	}
	if id == 0 {
		return nil // the first message before its binding: the view asks the channel each time
	}
	_ = s.forget(stepTest)
	return s.Check(stepTest)
}

// kiroConfigCode is the Kiro executor's error code for hook or MCP files in
// the folder not let run (internal/executor/kiro ErrConfigInWorkspace).
const kiroConfigCode = "kiro_config_in_workspace"

// doneSummary is the line and folders on 「完成」.
func (s *Service) doneSummary(ctx context.Context, f Flow) map[string]any {
	out := map[string]any{}
	if l, _ := s.effectiveFor(ctx, f.Channel); l != nil {
		out["line"] = s.lineView(ctx, *l)
		if ft := s.firstTask(ctx, l.BindingID); ft != nil {
			out["first"] = ft
		}
	}
	ws, _ := s.Workspaces(ctx, f.Executor)
	out["workspaces"] = ws
	// The first task stopped on Kiro files not let run: the third screen
	// lists them to let run there.
	if ft, _ := out["first"].(*FirstTask); ft != nil && ft.Code == kiroConfigCode && f.Executor == "kiro" && len(ws) > 0 && len(ws[0].Folders) > 0 {
		folder := ws[0].Folders[0].Path
		out["config_folder"], out["config"] = folder, s.pendingConfig(ctx, folder)
	}
	return out
}
