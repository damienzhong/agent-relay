package setup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/task"
)

func (f *fixture) toCodeStep() {
	f.t.Helper()
	f.do(ActionRequest{Action: "ack", Step: stepWelcome})
	f.do(ActionRequest{Action: "choose", Step: stepIM, Value: "lark"})
	if err := f.svc.Credentials(context.Background(), "lark/cred", map[string]string{"app_id": "app_synthetic", "app_secret": "sk-synthetic-SECRET-9f3a"}); err != nil {
		f.t.Fatal(err)
	}
	f.do(ActionRequest{Action: "check", Step: "lark/code"})
	if s := f.step("lark/code"); s.Result == nil || !s.Result.Waiting() {
		f.t.Fatalf("code step: %+v", s.Result)
	}
}

// Waiting checks run again every 30 seconds without the page; a change is
// notified only after the owner clicked 「提醒我」 and macOS allowed it.
func TestWaitingCheckPolledAndNotified(t *testing.T) {
	if DefaultPollInterval.Seconds() != 30 {
		t.Fatalf("poll interval %v", DefaultPollInterval)
	}
	f := newFixture(t)
	f.toCodeStep()
	f.ch.sendCode()
	f.svc.pollOnce(context.Background())
	f.wait()
	if r, _ := f.svc.lastResult("lark/code"); !r.Passed() {
		t.Fatalf("the poller did not pick up the code: %+v", r)
	}
	if f.gui.asked != 0 || len(f.gui.notifications()) != 0 {
		t.Fatalf("permission asked %d times, %d notifications, before 「提醒我」", f.gui.asked, len(f.gui.notifications()))
	}

	g := newFixture(t)
	g.gui.set(func(gu *fakeGUI) { gu.grant = true })
	g.toCodeStep()
	g.do(ActionRequest{Action: "notify"})
	if g.gui.asked != 1 || !g.view().Notify.Granted {
		t.Fatalf("「提醒我」 asked %d times, state %+v", g.gui.asked, g.view().Notify)
	}
	g.svc.pollOnce(context.Background()) // still waiting: no notification
	g.wait()
	if n := len(g.gui.notifications()); n != 0 {
		t.Fatalf("%d notifications without a change", n)
	}
	g.ch.sendCode()
	g.svc.pollOnce(context.Background())
	g.wait()
	notes := g.gui.notifications()
	if len(notes) != 1 || notes[0].Step != "lark/code" || !strings.Contains(notes[0].Body, "通过") {
		t.Fatalf("notifications: %+v", notes)
	}
	g.svc.pollOnce(context.Background()) // passed now: nothing to poll
	g.wait()
	if n := len(g.gui.notifications()); n != 1 {
		t.Fatalf("%d notifications", n)
	}
}

// 「不是我」 voids the candidate; 「是我」 stores one binding and a draft.
func TestBindingCandidateConfirmAndReject(t *testing.T) {
	f := newFixture(t)
	f.toCodeStep()
	f.ch.sendCode()
	f.do(ActionRequest{Action: "check", Step: "lark/code"})
	s := f.step("lark/code")
	if c := s.Data.(map[string]any)["candidate"]; c == nil {
		t.Fatalf("no candidate shown: %+v", s.Data)
	}
	f.do(ActionRequest{Action: "act", Step: "lark/code", Value: "no"})
	if n := f.count(`SELECT COUNT(*) FROM binding`); n != 0 {
		t.Fatalf("「不是我」 stored %d bindings", n)
	}
	if f.step("lark/code").Done {
		t.Fatal("the code step passed after 「不是我」")
	}
	f.ch.sendCode()
	f.do(ActionRequest{Action: "act", Step: "lark/code", Value: "yes"})
	if n := f.count(`SELECT COUNT(*) FROM binding WHERE channel='lark' AND owner_user_id='owner_abc123'`); n != 1 {
		t.Fatalf("bindings: %d", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM setup_profile WHERE effective=0 AND line_state='draft'`); n != 1 {
		t.Fatalf("drafts: %d", n)
	}
	if _, bound, _ := f.ch.state(); len(bound) != 1 {
		t.Fatalf("Bound calls: %v", bound)
	}
	if !f.step("lark/code").Done {
		t.Fatal("the code step should pass once bound")
	}
}

// Steps that wait for the phone watch on their own while they are the step
// to do, as their text promises: the code step and 「试一下」 are checked as
// soon as they show, without the check button; 「不是我」 drops the old
// results so the step waits for the new code; once bound, the step shows no
// code to send. The walkthrough found the page stuck after 「不是我」 (the
// old ✓ results, no button, no refresh) and a fresh code shown after 「是我」.
func TestPhoneStepsWatchWithoutAButton(t *testing.T) {
	f := newFixture(t)
	f.login(Kiro, true)
	f.confirmEnv("lark", Kiro, f.plainFolder("work"))
	if err := f.svc.Credentials(context.Background(), "lark/cred", map[string]string{"app_id": "app_synthetic", "app_secret": "sk-synthetic-SECRET-9f3a"}); err != nil {
		t.Fatal(err)
	}
	waiting := func(when string) {
		t.Helper()
		v := f.settled()
		s := findStep(v, "lark/code")
		if v.Resume != "lark/code" || !v.Waiting || s.Result == nil || !s.Result.Waiting() {
			t.Fatalf("%s: the code step should be checked and waiting: resume %s, page refreshes %v, result %+v", when, v.Resume, v.Waiting, s.Result)
		}
	}
	waiting("first shown")
	f.ch.sendCode()
	f.clock.Advance(4 * time.Second)
	f.settled()
	if s := f.step("lark/code"); s.Result == nil || !s.Result.Passed() || s.Data.(map[string]any)["candidate"] == nil {
		t.Fatalf("the code arrived: %+v %+v", s.Result, s.Data)
	}
	f.do(ActionRequest{Action: "act", Step: "lark/code", Value: "no"})
	waiting("after 「不是我」")
	f.ch.sendCode()
	f.clock.Advance(4 * time.Second)
	f.settled()
	if s := f.step("lark/code"); s.Result == nil || !s.Result.Passed() {
		t.Fatalf("the new code arrived: %+v", s.Result)
	}
	f.do(ActionRequest{Action: "act", Step: "lark/code", Value: "yes"})
	if s := f.step("lark/code"); !s.Done || s.Data != nil || s.OK == "" {
		t.Fatalf("bound: done %v, data %+v, ok %q", s.Done, s.Data, s.OK)
	}
	f.do(ActionRequest{Action: "choose", Step: stepAI, Value: Kiro})
	f.settled()
	f.do(ActionRequest{Action: "ack", Step: stepModel, Args: map[string]string{"model": "claude-haiku-5.5"}})
	f.addFolder(f.plainFolder("notes"))
	f.do(ActionRequest{Action: "ack", Step: stepRules})
	f.do(ActionRequest{Action: "check", Step: stepRunCheck})
	v := f.settled()
	if s := findStep(v, stepTest); v.Resume != stepTest || !v.Waiting || s.Result == nil || !s.Result.Waiting() {
		t.Fatalf("「试一下」 should be checked and waiting: resume %s, page refreshes %v, result %+v", v.Resume, v.Waiting, s.Result)
	}
	f.ch.phoneVerify(4)
	f.clock.Advance(4 * time.Second)
	f.settled()
	if s := f.step(stepTest); s.Result == nil || !s.Result.Passed() {
		t.Fatalf("the verification passed on the phone: %+v", s.Result)
	}
}

// External links are only marked opened; opening is never a pass.
func TestExternalLinkOnlyRecordsOpened(t *testing.T) {
	f := newFixture(t)
	f.do(ActionRequest{Action: "ack", Step: stepWelcome})
	f.do(ActionRequest{Action: "choose", Step: stepIM, Value: "lark"})
	f.do(ActionRequest{Action: "opened", Step: "lark/cred"})
	s := f.step("lark/cred")
	if !s.Opened || s.Done || s.CanNext {
		t.Fatalf("after opening the link: opened=%v done=%v can_next=%v", s.Opened, s.Done, s.CanNext)
	}
}

// A paused line comes back when the owner re-checks the failed step on the
// setup page; the scheduler gets the promoted runs.
func TestRepairResumesPausedLine(t *testing.T) {
	var mu sync.Mutex
	var resumed []task.Resumed
	f := newFixture(t, func(f *fixture) {
		f.cfg.LineResumed = func(_ context.Context, r task.Resumed) { mu.Lock(); resumed = append(resumed, r); mu.Unlock() }
	})
	f.walkToWorkspace()
	f.finishWizard()
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	ctx := context.Background()
	lines, _ := f.svc.Lines(ctx)
	l := lines[0]
	if ok, err := f.tasks.PauseLine(ctx, l.ID, task.PauseLoginExpired); err != nil || !ok {
		t.Fatalf("pause: %v %v", ok, err)
	}
	f.login(Kiro, false)
	v := f.settled()
	lv := v.Configured.Lines[0]
	if lv.State != StatePaused || lv.Repair != "login" || lv.ReasonText == "" {
		t.Fatalf("paused line view: %+v", lv)
	}
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "repair", "id": itoa(l.ID)}})
	if st, _ := f.lineState(l.ID); st != StatePaused {
		t.Fatalf("still logged out but the line is %s", st)
	}
	f.login(Kiro, true)
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "repair", "id": itoa(l.ID)}})
	if st, _ := f.lineState(l.ID); st != StateActive {
		t.Fatalf("after the re-check the line is %s", st)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(resumed) != 1 || !resumed[0].Changed {
		t.Fatalf("LineResumed calls: %+v", resumed)
	}
}

// One real-run verification covers both workspace kinds (task 23): after
// the wizard verified with a plain folder, adding a git repository asks for
// no new run, and the next verification, with git usable, runs in a
// synthetic git repository.
func TestNewWorkspaceKindNeedsNoNewRealRun(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.cfg.XcodeSelect = filepath.Join(f.bin, "xcode-select-ok") })
	f.walkToWorkspace()
	f.finishWizard()
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	before := len(f.ver.requests())
	repo := filepath.Join(f.root, "repo")
	gitInit(t, repo, "main")
	f.gui.set(func(g *fakeGUI) { g.folder = repo })
	f.do(ActionRequest{Action: "workspace", Args: map[string]string{"op": "pick", "executor": Kiro}})
	f.do(ActionRequest{Action: "workspace", Args: map[string]string{"op": "add", "name": "repo"}})
	v := f.settled()
	if len(v.Configured.Workspaces) != 2 || len(v.Configured.Missing) != 0 {
		t.Fatalf("configured after adding a git folder: workspaces %+v missing %+v", v.Configured.Workspaces, v.Configured.Missing)
	}
	reqs := f.ver.requests()
	if len(reqs) != before {
		t.Fatalf("%d new verifications", len(reqs)-before)
	}
	if last := reqs[len(reqs)-1]; last.Kind != KindGit || last.Git != "/usr/bin/git" {
		t.Fatalf("the verification does not run in a synthetic git repository: %+v", last)
	}
}

// A model that refuses the effort clears it (R2.3) and says so.
func TestRefusedEffortIsCleared(t *testing.T) {
	f := newFixture(t)
	f.ver.offers = []string{"low", "medium"}
	f.walkToWorkspace() // the second screen ran the real-run check by itself
	s := f.step(stepRunCheck)
	if !s.Done || !strings.Contains(s.Result.Note, "low、medium") {
		t.Fatalf("run check: done=%v %+v", s.Done, s.Result)
	}
	p, _ := f.svc.wizardProfile(context.Background())
	if p.Effort != "" || p.Model != "claude-haiku-5.5" {
		t.Fatalf("profile after the refusal: model %q effort %q", p.Model, p.Effort)
	}
}

// A failed real run keeps the step open with the reason.
func TestFailedRealRunKeepsStepOpen(t *testing.T) {
	f := newFixture(t)
	f.ver.fail = "sandbox"
	f.walkToWorkspace()
	f.addFolder(f.plainFolder("notes"))
	f.do(ActionRequest{Action: "ack", Step: stepRules})
	f.do(ActionRequest{Action: "check", Step: stepRunCheck})
	v := f.settled()
	s := findStep(v, stepRunCheck)
	fl := s.Result.Failure()
	if s.Done || fl == nil || fl.Code != "sandbox_inactive" || fl.Fix == nil || v.Resume != stepTest {
		t.Fatalf("run check: %+v resume %s", s.Result, v.Resume)
	}
	if n := f.count(`SELECT COUNT(*) FROM executor_profile WHERE git_run_check='failed'`); n != 1 {
		t.Fatal("the failure was not recorded on executor_profile")
	}
	if blk := findStep(v, stepTest).Block; blk == "" {
		t.Fatal("「试一下」 must wait for a passed real run")
	}
}

// A folder that does not pass, picked in the configured view, comes with
// the reason and what to do, as on 「选文件夹」 (the walkthrough found the
// card without a reason and without a button to cancel it).
func TestConfiguredFolderFailureSaysWhy(t *testing.T) {
	f := newFixture(t)
	f.walkToWorkspace()
	f.finishWizard()
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	locked := filepath.Join(f.root, "locked")
	mustDir(t, locked)
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	f.gui.set(func(g *fakeGUI) { g.folder = locked })
	f.do(ActionRequest{Action: "workspace", Args: map[string]string{"op": "pick", "executor": Kiro}})
	v := f.settled()
	if v.Mode != "configured" || v.Configured.Folder == nil {
		t.Fatalf("no pending folder: %+v", v.Configured)
	}
	var failed *Item
	for i, it := range v.Configured.Folder.Result.Items {
		if it.Status == Fail {
			failed = &v.Configured.Folder.Result.Items[i]
			break
		}
	}
	if failed == nil || failed.Code != "folder_not_writable" || failed.Fix == nil || failed.Fix.Text == "" {
		t.Fatalf("the failure should say why and what to do: %+v", v.Configured.Folder.Result.Items)
	}
}

// Texts the walkthrough found wrong: the move step promised a later move
// the page does not offer; 「完成」 said a new message starts new work
// (messages continue the current task, /new starts one).
func TestTextsKeepTheirPromises(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.gui.app.InApplications = false })
	f.do(ActionRequest{Action: "act", Step: stepMove, Value: "skipmove"})
	if s := f.step(stepMove); s.Skipped == "" || strings.Contains(s.Skipped, "还可以移") {
		t.Fatalf("skipped move: %q", s.Skipped)
	}
	if strings.Contains(reasons["move_failed"].Text, "已配置") {
		t.Fatalf("move_failed promises the configured view: %q", reasons["move_failed"].Text)
	}
	how := strings.Join(builtin[stepDone].How, "\n")
	if !strings.Contains(how, "/new") || strings.Contains(how, "干新的活：直接发一句话") {
		t.Fatalf("完成 how-to: %s", how)
	}
}

// 「试一下」 says what it still waits for once the message arrived (the
// walkthrough saw 「等你从手机发消息…」 while the card waited for 收到了).
func TestTrialWaitTextFollowsTheLinks(t *testing.T) {
	f := newFixture(t)
	f.walkToWorkspace()
	f.addFolder(f.plainFolder("notes"))
	f.do(ActionRequest{Action: "ack", Step: stepRules})
	f.do(ActionRequest{Action: "check", Step: stepRunCheck})
	f.step(stepTest) // the page shows the challenge
	for n, want := range map[int]string{0: "等你从手机发消息", 1: "正在给手机发卡片", 3: "在卡片上点「收到了」"} {
		f.ch.phoneVerify(n)
		f.do(ActionRequest{Action: "check", Step: stepTest})
		if s := f.step(stepTest); !strings.Contains(s.Wait, want) {
			t.Fatalf("after %d links the page says %q, want %q", n, s.Wait, want)
		}
	}
}

// The configured view describes IDE 完成推送 as R9.3 has it: Kiro IDE only
// (the walkthrough read 「Kiro IDE 或 Codex」; Codex's push is not in the
// first version).
func TestIDEPushTextSaysKiroOnly(t *testing.T) {
	b, err := webFS.ReadFile("web/cfg.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "const ideDesc")
	if i < 0 {
		t.Fatal("no ideDesc in cfg.js")
	}
	line, _, _ := strings.Cut(s[i:], "\n")
	if strings.Contains(line, "Codex") || !strings.Contains(line, "Kiro IDE") {
		t.Fatalf("IDE 完成推送 text: %s", line)
	}
}

// 试跑一次 for another executor does not show the previous one's pass (the
// walkthrough's Codex step showed Kiro's items with ✓ 可以干活了, both
// kinds 还没试跑, no 试跑一次 button and 继续 disabled).
func TestRunCheckOfAnotherExecutorStartsOver(t *testing.T) {
	f := newFixture(t)
	f.login(Codex, true)
	f.walkToWorkspace()
	f.addFolder(f.plainFolder("notes"))
	f.do(ActionRequest{Action: "ack", Step: stepRules})
	f.do(ActionRequest{Action: "check", Step: stepRunCheck})
	if s := f.step(stepRunCheck); !s.Done {
		t.Fatalf("Kiro's run check: %+v", s.Result)
	}
	passed := *f.step(stepRunCheck).Result
	// Codex's check (it starts by itself once Codex is logged in) is held.
	hold := make(chan struct{})
	f.ver.mu.Lock()
	f.ver.hold = hold
	f.ver.mu.Unlock()
	defer close(hold)
	if err := f.svc.Do(context.Background(), ActionRequest{Action: "choose", Step: stepAI, Value: Codex}); err != nil {
		t.Fatal(err)
	}
	f.view()
	if s := findStep(f.view(), stepRunCheck); s.Done || s.Result != nil {
		t.Fatalf("Codex has not run, the step shows done=%v %+v", s.Done, s.Result)
	}
	// A pass recorded before this fix (or for kinds since added) is not
	// shown either.
	if err := f.svc.record(stepRunCheck, passed); err != nil {
		t.Fatal(err)
	}
	if s := findStep(f.view(), stepRunCheck); s.Done || s.Result != nil {
		t.Fatalf("a stale pass is shown: done=%v %+v", s.Done, s.Result)
	}
}
