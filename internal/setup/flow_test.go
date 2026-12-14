package setup

import (
	"context"
	"strconv"
	"testing"

	"agentrelay/internal/task"
)

func (f *fixture) lineState(id int64) (string, int) {
	f.t.Helper()
	var state string
	var eff int
	if err := f.db.QueryRow(`SELECT line_state, effective FROM setup_profile WHERE id=?`, id).Scan(&state, &eff); err != nil {
		f.t.Fatal(err)
	}
	return state, eff
}

// finishWizard does the real-run check and 「试一下」 for the line (the
// folder came with the first screen).
func (f *fixture) finishWizard() int64 {
	f.t.Helper()
	f.do(ActionRequest{Action: "ack", Step: stepRules})
	f.do(ActionRequest{Action: "check", Step: stepRunCheck})
	f.settled() // starts the verification
	d, err := f.svc.channelDraft(context.Background(), "lark")
	if err != nil || d == nil {
		f.t.Fatalf("no draft: %v", err)
	}
	f.ch.phoneVerify(4)
	f.do(ActionRequest{Action: "check", Step: stepTest})
	f.do(ActionRequest{Action: "act", Step: stepTest, Value: "seen"})
	return d.ID
}

func TestWizardWalksToConfiguredView(t *testing.T) {
	f := newFixture(t)
	v := f.settled()
	if v.Mode != "wizard" || v.Resume != stepEnv {
		t.Fatalf("first open: mode %s resume %s", v.Mode, v.Resume)
	}
	f.walkToWorkspace()
	if r := f.settled().Resume; r != stepTest {
		t.Fatalf("after the second screen resume = %s, want %s", r, stepTest)
	}
	draft := f.finishWizard()
	if st, eff := f.lineState(draft); st != StateActive || eff != 1 {
		t.Fatalf("line after verification: %s effective=%d", st, eff)
	}
	if r := f.settled().Resume; r != stepDone {
		t.Fatalf("resume after verification = %s", r)
	}
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	v = f.settled()
	if v.Mode != "configured" || v.Configured == nil || len(v.Configured.Lines) != 1 {
		t.Fatalf("configured view: %+v", v)
	}
	l := v.Configured.Lines[0]
	if l.Channel != "lark" || l.Executor != Kiro || l.State != StateActive {
		t.Fatalf("line: %+v", l)
	}
	if v.Configured.Kiro == nil || v.Configured.Kiro.Model != "claude-haiku-5.5" || v.Configured.Kiro.Effort != "high" {
		t.Fatalf("kiro settings: %+v", v.Configured.Kiro)
	}
	if v.Configured.NotifyChat != l.BindingID {
		t.Fatalf("notification chat %d, want the first line's binding %d", v.Configured.NotifyChat, l.BindingID)
	}
	if s := f.svc.Settings(); !s.IDEPush || s.DailyStatus || s.LarkMenu {
		t.Fatalf("optional features: IDE push on, the daily status and the menu off: %+v", s)
	}
	if reqs := f.ver.requests(); len(reqs) != 1 || reqs[0].Kind != KindPlain || reqs[0].Executor != Kiro || reqs[0].Model != "claude-haiku-5.5" {
		t.Fatalf("verifier requests: %+v", reqs)
	}
}

// The line goes draft → waiting_for_owner → verifying → active as the
// owner does 「试一下」, and only the owner's 「看到了」 switches it in.
func TestLineStatesFollowTheTrial(t *testing.T) {
	f := newFixture(t)
	f.walkToWorkspace()
	d, _ := f.svc.channelDraft(context.Background(), "lark")
	// The third screen showed at once and started the verification.
	if st, _ := f.lineState(d.ID); st != StateWaiting {
		t.Fatalf("after binding: %s", st)
	}
	f.addFolder(f.plainFolder("notes"))
	f.do(ActionRequest{Action: "ack", Step: stepRules})
	f.do(ActionRequest{Action: "check", Step: stepRunCheck})
	s := f.step(stepTest)
	data := s.Data.(map[string]any)
	if c := data["challenge"].(Challenge); c.Text != "验通 7KQ2" {
		t.Fatalf("challenge: %+v", c)
	}
	if st, _ := f.lineState(d.ID); st != StateWaiting {
		t.Fatalf("after the challenge: %s", st)
	}
	f.ch.phoneVerify(1)
	f.do(ActionRequest{Action: "check", Step: stepTest})
	if st, _ := f.lineState(d.ID); st != StateVerifying {
		t.Fatalf("after the message arrived: %s", st)
	}
	if err := f.svc.Do(context.Background(), ActionRequest{Action: "act", Step: stepTest, Value: "seen"}); err == nil {
		t.Fatal("「看到了」 before every link passed must be refused")
	}
	f.ch.phoneVerify(4)
	f.do(ActionRequest{Action: "check", Step: stepTest})
	if st, eff := f.lineState(d.ID); st != StateVerifying || eff != 0 {
		t.Fatalf("before 「看到了」: %s effective=%d", st, eff)
	}
	f.do(ActionRequest{Action: "act", Step: stepTest, Value: "seen"})
	if st, eff := f.lineState(d.ID); st != StateActive || eff != 1 {
		t.Fatalf("after 「看到了」: %s effective=%d", st, eff)
	}
}

// Opening the page again starts at the earliest check that has not
// passed, including one that broke while the page was closed.
func TestReopenResumesAtEarliestFailedCheck(t *testing.T) {
	f := newFixture(t)
	f.confirmEnv("lark", Kiro, f.plainFolder("work"))
	if r := f.settled().Resume; r != "lark/cred" {
		t.Fatalf("resume = %s", r)
	}
	f.reopen()
	if r := f.settled().Resume; r != "lark/cred" {
		t.Fatalf("after a restart resume = %s, want lark/cred", r)
	}
	f.walkToWorkspace()
	f.reopen()
	if r := f.settled().Resume; r != stepTest {
		t.Fatalf("after a restart resume = %s, want %s", r, stepTest)
	}
	// The Kiro login expires and the login item is turned off while the
	// page is closed: the new page's checks find both; the login is the
	// step to redo, the login item a banner with its button.
	f.login(Kiro, false)
	f.gui.set(func(g *fakeGUI) { g.loginItem = LoginItemRequiresApproval })
	f.reopen()
	f.svc.Resume()
	f.wait()
	v := f.settled()
	if v.Resume != stepLogin {
		t.Fatalf("resume = %s, want %s", v.Resume, stepLogin)
	}
	var bg *Banner
	for i := range v.Banner {
		if v.Banner[i].Step == stepBG {
			bg = &v.Banner[i]
		}
	}
	if bg == nil || bg.Action != "open_login_items" || bg.Code != "login_item_disabled" {
		t.Fatalf("login item banner: %+v", v.Banner)
	}
	f.gui.set(func(g *fakeGUI) { g.loginItem = LoginItemEnabled })
	f.do(ActionRequest{Action: "check", Step: stepBG})
	if v := f.settled(); v.Resume != stepLogin || len(v.Banner) != 0 {
		t.Fatalf("resume = %s banners %+v, want %s and none", v.Resume, v.Banner, stepLogin)
	}
}

// Switching only the executor keeps the verified binding: no new binding,
// no new verification of the channel, same binding ID on the new line.
func TestSwitchExecutorReusesVerifiedBinding(t *testing.T) {
	f := newFixture(t)
	f.walkToWorkspace()
	f.finishWizard()
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	lines, _ := f.svc.Lines(context.Background())
	before := lines[0]
	starts, bound, _ := f.ch.state()
	f.login(Codex, true)
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "detect"}})
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "switch", "id": itoa(before.BindingID), "executor": Codex}})
	lines, _ = f.svc.Lines(context.Background())
	if len(lines) != 1 {
		t.Fatalf("lines: %+v", lines)
	}
	after := lines[0]
	if after.Executor != Codex || after.BindingID != before.BindingID || !after.Verified || after.State != StateActive {
		t.Fatalf("after the switch: %+v (before %+v)", after, before)
	}
	if n := f.count(`SELECT COUNT(*) FROM binding`); n != 1 {
		t.Fatalf("bindings: %d", n)
	}
	if s2, b2, _ := f.ch.state(); s2 != starts || len(b2) != len(bound) {
		t.Fatalf("the channel was verified or bound again: starts %d→%d bound %v→%v", starts, s2, bound, b2)
	}
	if n := f.count(`SELECT COUNT(*) FROM setup_profile`); n != 1 {
		t.Fatalf("setup_profile rows: %d (the old line and the draft must be gone)", n)
	}
}

// Messages that arrive while the switch is being verified go to the line
// in effect; once switched, new tasks use the new executor, in its first
// workspace (R2.6: the chat's current workspace moves there and the next
// message opens a new task).
func TestMessagesBeforeSwitchUseEffectiveLine(t *testing.T) {
	f := newFixture(t)
	f.walkToWorkspace()
	f.finishWizard()
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	lines, _ := f.svc.Lines(context.Background())
	b := lines[0].BindingID
	if v := f.settled(); len(v.Configured.Lines) != 1 || v.Configured.Lines[0].NoWorkspace {
		t.Fatalf("the Kiro line has a workspace: %+v", v.Configured.Lines)
	}
	f.gui.set(func(g *fakeGUI) { g.folder = f.plainFolder("codex-notes") })
	f.do(ActionRequest{Action: "workspace", Args: map[string]string{"op": "pick", "executor": Codex}})
	f.settled()
	f.do(ActionRequest{Action: "workspace", Args: map[string]string{"op": "add", "name": "codex-notes"}})
	cws, _ := f.svc.Workspaces(context.Background(), Codex)
	if len(cws) != 1 {
		t.Fatalf("codex workspaces %+v", cws)
	}
	f.login(Codex, true)
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "detect"}})
	hold := make(chan struct{})
	f.ver.mu.Lock()
	f.ver.hold = hold
	f.ver.mu.Unlock()
	if err := f.svc.Do(context.Background(), ActionRequest{Action: "line", Args: map[string]string{"op": "switch", "id": itoa(b), "executor": Codex}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first, err := f.tasks.Submit(ctx, task.MessageInput{DedupKey: "m1", BindingID: b, Prompt: "synthetic task one"})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.taskExecutor(first.TaskID); got != Kiro {
		t.Fatalf("task during the switch ran on %s, want kiro", got)
	}
	if d, _ := f.svc.switchDraft(ctx, b); d == nil || d.Executor != Codex || d.State != StateVerifying {
		t.Fatalf("switch draft: %+v", d)
	}
	close(hold)
	f.wait()
	if got := f.count(`SELECT COUNT(*) FROM chat_state WHERE binding_id=? AND current_workspace_id=? AND new_task_next=1`, b, cws[0].ID); got != 1 {
		t.Fatal("the chat did not move to the Codex workspace with a new task next")
	}
	second, err := f.tasks.Submit(ctx, task.MessageInput{DedupKey: "m2", BindingID: b, Prompt: "synthetic task two"})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.taskExecutor(second.TaskID); got != Codex || !second.NewTask || second.WorkspaceID != cws[0].ID {
		t.Fatalf("task after the switch ran on %s in %d (new %v), want codex in %d", got, second.WorkspaceID, second.NewTask, cws[0].ID)
	}
	if got := f.taskExecutor(first.TaskID); got != Kiro {
		t.Fatalf("the old task moved to %s", got)
	}
}

func (f *fixture) taskExecutor(id int64) string {
	f.t.Helper()
	var e string
	if err := f.db.QueryRow(`SELECT executor FROM task WHERE id=?`, id).Scan(&e); err != nil {
		f.t.Fatal(err)
	}
	return e
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}

// The model list is cached in memory only. After a restart the console's
// 「模型」 box has to load it by itself; otherwise it offers nothing but
// 「默认」 and the owner can pick nothing.
func TestConfiguredViewLoadsModelsAfterRestart(t *testing.T) {
	f := newFixture(t)
	f.walkToWorkspace()
	f.finishWizard()
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	f.settled()
	f.svc.mu.Lock()
	f.svc.models = map[string][]Model{} // what a restart does
	f.svc.mu.Unlock()
	v := f.view()
	if v.Configured == nil || v.Configured.Kiro == nil || len(v.Configured.Kiro.Models) != 0 || !v.Busy {
		t.Fatalf("while loading, the page should be busy with no models yet: busy=%v %+v", v.Busy, v.Configured)
	}
	v = f.settled()
	ms := v.Configured.Kiro.Models
	if len(ms) != 1 || ms[0].ID != "claude-haiku-5.5" {
		t.Fatalf("models after loading: %+v", ms)
	}
}
