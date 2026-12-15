package setup

import (
	"context"
	"encoding/json"
	"testing"
)

// contactChan is the fake channel as a FirstContact one (Lark): the first
// message is the binding and the verification.
type contactChan struct {
	*fakeChannel
	msg, tapped, auto bool
	activated         []int64
	fail              *Item   // the candidate's failed link
	updateFail        bool    // the bound verification's card update failed
	retried           []int64 // RetryVerify calls
}

func (c *contactChan) RetryVerify(_ context.Context, id int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.retried = append(c.retried, id)
	c.fail, c.updateFail = nil, false
	return nil
}

var _ FirstContact = (*contactChan)(nil)

func (c *contactChan) Steps(ctx context.Context) ([]ChannelStep, error) {
	return c.fakeChannel.Steps(ctx)
}

func (c *contactChan) OpenChat(context.Context) (string, string, bool) {
	return "https://applink.example.invalid/client/bot/open?appId=app_synthetic", "AgentRelay", true
}

func (c *contactChan) Activated(_ context.Context, id int64) {
	c.mu.Lock()
	c.activated = append(c.activated, id)
	c.mu.Unlock()
}

func (c *contactChan) Candidate(context.Context) (*Candidate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.msg || len(c.bound) > 0 {
		return nil, nil
	}
	return &Candidate{Summary: "收到一句话：「看看这个项目」（09:01）", Text: "看看这个项目", Phone: c.tapped, Auto: c.auto, Fail: c.fail,
		Binding: BindingRecord{Platform: "synthetic", AppID: "app_synthetic", KeychainRef: "agentrelay.lark/app_synthetic",
			TenantID: "tenant_synthetic", OwnerUserID: "owner_abc123", OwnerChatID: "chat_synthetic"}}, nil
}

func (c *contactChan) Reject(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rejected++
	c.msg, c.tapped = false, false
	return nil
}

func (c *contactChan) StartVerify(context.Context, int64) (Challenge, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.verifyStart++
	return Challenge{}, nil
}

func (c *contactChan) VerifyStatus(context.Context, int64) (Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.updateFail {
		r := Result{Items: chain(verifySteps, 2, Fail, "card_update_failed")}
		r.Items[2].Fix = &Fix{Title: "卡片没能原地更新", Text: "点「重试」", Action: "retry", Button: "重试"}
		return r, nil
	}
	if c.tapped {
		return Result{Items: chain(verifySteps, len(verifySteps), Pass, "")}, nil
	}
	return Result{Items: chain(verifySteps, 2, Waiting, "")}, nil
}

func (c *contactChan) set(fn func(c *contactChan)) {
	c.mu.Lock()
	fn(c)
	c.mu.Unlock()
}

func newContactFixture(t *testing.T) (*fixture, *contactChan) {
	t.Helper()
	var cc *contactChan
	f := newFixture(t, func(f *fixture) {
		cc = &contactChan{fakeChannel: f.ch}
		f.cfg.Channels = []ChannelProvider{cc}
	})
	return f, cc
}

func contactData(t *testing.T, s StepView) ContactView {
	t.Helper()
	var cv ContactView
	if err := json.Unmarshal(mustJSON(t, s.Data), &cv); err != nil {
		t.Fatal(err)
	}
	return cv
}

// The first screen picks for the owner and 「下一步」 records the three
// choices at once; a failure leaves it as it was.
func TestFirstScreenConfirmsAllThree(t *testing.T) {
	f := newFixture(t)
	f.login(Kiro, true)
	v := f.settled()
	s := findStep(v, stepEnv)
	env := s.Data.(EnvView)
	if v.Resume != stepEnv || env.Executor != Kiro || env.Channel != "lark" || !s.CanNext || s.Done {
		t.Fatalf("first screen: resume %s %+v", v.Resume, env)
	}
	if err := f.svc.Do(context.Background(), ActionRequest{Action: "act", Step: stepEnv, Value: "confirm",
		Args: map[string]string{"channel": "lark", "executor": Kiro, "folder": "/nonexistent/folder"}}); err == nil {
		t.Fatal("a folder that is not there must be refused")
	}
	if fl := f.svc.flow(); fl.Channel != "" {
		t.Fatalf("a refused 「下一步」 changed the flow: %+v", fl)
	}
	dir := f.plainFolder("notes")
	f.do(ActionRequest{Action: "act", Step: stepEnv, Value: "folder", Args: map[string]string{"path": dir}})
	if g := f.step(stepEnv).Data.(EnvView).Folder; g == nil || g.Path != dir || g.Info == nil || g.Info.Kind() != KindPlain {
		t.Fatalf("the selected folder: %+v", g)
	}
	f.confirmEnv("lark", Kiro, dir)
	v = f.settled()
	if !findStep(v, stepEnv).Done || v.Resume != "lark/cred" {
		t.Fatalf("after 「下一步」: resume %s", v.Resume)
	}
	if ws, _ := f.svc.Workspaces(context.Background(), Kiro); len(ws) != 1 || ws[0].Folders[0].Path != dir {
		t.Fatalf("workspaces %+v", ws)
	}
	// Again with the same folder: nothing is added twice.
	f.confirmEnv("lark", Kiro, dir)
	if ws, _ := f.svc.Workspaces(context.Background(), Kiro); len(ws) != 1 {
		t.Fatalf("workspaces after a second 「下一步」 %+v", ws)
	}
}

// The application running from a translocated place holds the first
// screen and shows the banner with its button.
func TestTranslocationHoldsTheFirstScreen(t *testing.T) {
	f := newFixture(t)
	f.gui.set(func(g *fakeGUI) { g.app = AppStatus{Path: "/private/var/folders/x/AgentRelay.app", Translocated: true} })
	v := f.settled()
	if s := findStep(v, stepEnv); s.CanNext || s.Block == "" {
		t.Fatalf("translocated: %+v", s)
	}
	if len(v.Banner) == 0 || v.Banner[0].Code != "move_required" || v.Banner[0].Step != stepMove {
		t.Fatalf("banner %+v", v.Banner)
	}
	if err := f.svc.Do(context.Background(), ActionRequest{Action: "act", Step: stepEnv, Value: "confirm",
		Args: map[string]string{"channel": "lark", "executor": Kiro, "folder": f.plainFolder("notes")}}); err == nil {
		t.Fatal("「下一步」 must wait for the move")
	}
}

// The third screen of a FirstContact channel: no code step on the second
// screen; the first message waits for the page's 「是我」 unless the
// phone's tap is enough; the line switches in by itself once the
// exchange and the real-run check passed, and the message becomes the
// first task.
func TestThirdScreenBindsOnTheFirstMessage(t *testing.T) {
	f, cc := newContactFixture(t)
	f.login(Kiro, true)
	f.confirmEnv("lark", Kiro, f.plainFolder("work"))
	if err := f.svc.Credentials(context.Background(), "lark/cred", map[string]string{"app_id": "app_synthetic", "app_secret": "sk-synthetic-SECRET-9f3a"}); err != nil {
		t.Fatal(err)
	}
	v := f.settled()
	if got := stageKeys(v, StageChat); len(got) != 4 || got[0] != "lark/cred" || got[1] != stepInstall {
		t.Fatalf("second screen without the code step: %v", got)
	}
	if v.Resume != stepTest {
		t.Fatalf("resume %s", v.Resume)
	}
	cv := contactData(t, *findStep(v, stepTest))
	if cv.Phase != "wait" || cv.Link == "" || cv.QR == "" || len(cv.Says) != 2 || !v.Waiting {
		t.Fatalf("third screen: %+v waiting %v", cv, v.Waiting)
	}
	cc.set(func(c *contactChan) { c.msg = true })
	if cv := contactData(t, *findStep(f.settled(), stepTest)); cv.Phase != "got" || cv.Candidate == nil || cv.Candidate.Text != "看看这个项目" {
		t.Fatalf("after the message: %+v", cv)
	}
	cc.set(func(c *contactChan) { c.tapped = true })
	if cv := contactData(t, *findStep(f.settled(), stepTest)); cv.Phase != "confirm" {
		t.Fatalf("after the phone's tap (not the scanner): %+v", cv)
	}
	if n := f.count(`SELECT COUNT(*) FROM binding`); n != 0 {
		t.Fatal("bound without the page's 「是我」")
	}
	f.do(ActionRequest{Action: "act", Step: stepTest, Value: "yes"})
	v = f.settled()
	for i := 0; i < 20 && v.Resume != stepDone; i++ {
		f.clock.Advance(4e9)
		v = f.settled()
	}
	if v.Resume != stepDone {
		t.Fatalf("resume %s, step %+v", v.Resume, findStep(v, stepTest))
	}
	lines, _ := f.svc.Lines(context.Background())
	if len(lines) != 1 || lines[0].State != StateActive {
		t.Fatalf("lines %+v", lines)
	}
	cc.mu.Lock()
	act := append([]int64(nil), cc.activated...)
	cc.mu.Unlock()
	if len(act) != 1 || act[0] != lines[0].BindingID {
		t.Fatalf("activated %v", act)
	}
	if d := findStep(v, stepDone).Data.(map[string]any); d["first"] == nil {
		t.Fatalf("the first task's progress is not followed: %+v", d)
	}
}

// The scan path's sender: the phone's tap alone binds.
func TestThirdScreenScannerNeedsOnlyThePhone(t *testing.T) {
	f, cc := newContactFixture(t)
	f.login(Kiro, true)
	f.confirmEnv("lark", Kiro, f.plainFolder("work"))
	if err := f.svc.Credentials(context.Background(), "lark/cred", map[string]string{"app_id": "app_synthetic", "app_secret": "sk-synthetic-SECRET-9f3a"}); err != nil {
		t.Fatal(err)
	}
	f.settled()
	cc.set(func(c *contactChan) { c.msg, c.auto = true, true })
	if cv := contactData(t, *findStep(f.settled(), stepTest)); cv.Phase != "got" {
		t.Fatalf("before the tap: %+v", cv)
	}
	cc.set(func(c *contactChan) { c.tapped = true })
	v := f.view() // one request, as the page's: it stores the binding
	f.wait()
	if !v.Waiting && !v.Busy {
		t.Fatalf("the request that stored the binding stops the page: %+v", contactData(t, *findStep(v, stepTest)))
	}
	if n := f.count(`SELECT COUNT(*) FROM binding`); n != 1 {
		t.Fatalf("bindings %d", n)
	}
	// The page refreshes only while the view says waiting or busy: from
	// the request that stored the binding on, refreshing alone must reach
	// the switched-in line (it once stopped here, the first message never
	// handed over).
	for i := 0; i < 20 && v.Resume != stepDone; i++ {
		if !v.Waiting && !v.Busy {
			t.Fatalf("the page would stop refreshing at %s: %+v", v.Resume, contactData(t, *findStep(v, stepTest)))
		}
		f.clock.Advance(4e9)
		v = f.settled()
	}
	if v.Resume != stepDone {
		t.Fatalf("resume %s", v.Resume)
	}
	cc.mu.Lock()
	act := len(cc.activated)
	cc.mu.Unlock()
	if act != 1 {
		t.Fatalf("activated %d times", act)
	}
	f.do(ActionRequest{Action: "act", Step: stepTest, Value: "no"}) // nothing to refuse any more
	if n := f.count(`SELECT COUNT(*) FROM binding`); n != 1 {
		t.Fatal("the binding went")
	}
}

// 「重试」 on the third screen: a failed first message before its binding
// shows on the page with its fix and 「重试」 reaches the channel with no
// binding; a failed card update after the binding is retried for the
// draft's binding and checked again.
func TestThirdScreenRetry(t *testing.T) {
	f, cc := newContactFixture(t)
	f.login(Kiro, true)
	f.confirmEnv("lark", Kiro, f.plainFolder("work"))
	if err := f.svc.Credentials(context.Background(), "lark/cred", map[string]string{"app_id": "app_synthetic", "app_secret": "sk-synthetic-SECRET-9f3a"}); err != nil {
		t.Fatal(err)
	}
	f.settled()
	cc.set(func(c *contactChan) {
		c.msg = true
		c.fail = &Item{ID: "card_sent", Label: "回了一张卡片", Status: Fail, Code: "card_send_failed", Fix: &Fix{Title: "卡片没发出去", Action: "retry", Button: "重试"}}
	})
	s := findStep(f.settled(), stepTest)
	if fl := s.Result.Failure(); fl == nil || fl.ID != "card_sent" || fl.Fix == nil || fl.Fix.Action != "retry" {
		t.Fatalf("the candidate's failure on the page: %+v", s.Result)
	}
	f.do(ActionRequest{Action: "act", Step: stepTest, Value: "retry"})
	if s := findStep(f.settled(), stepTest); s.Result.Failure() != nil {
		t.Fatalf("after 「重试」: %+v", s.Result)
	}
	cc.set(func(c *contactChan) { c.tapped, c.updateFail = true, true })
	f.do(ActionRequest{Action: "act", Step: stepTest, Value: "yes"})
	var fl *Item
	for i := 0; i < 20 && fl == nil; i++ {
		f.clock.Advance(4e9)
		if s := findStep(f.settled(), stepTest); s.Result != nil {
			fl = s.Result.Failure()
		}
	}
	if fl == nil || fl.Code != "card_update_failed" {
		t.Fatalf("the update's failure: %+v", findStep(f.settled(), stepTest).Result)
	}
	f.do(ActionRequest{Action: "act", Step: stepTest, Value: "retry"})
	v := f.settled()
	for i := 0; i < 20 && v.Resume != stepDone; i++ {
		f.clock.Advance(4e9)
		v = f.settled()
	}
	cc.mu.Lock()
	retried := append([]int64(nil), cc.retried...)
	cc.mu.Unlock()
	lines, _ := f.svc.Lines(context.Background())
	if v.Resume != stepDone || len(retried) != 2 || retried[0] != 0 || len(lines) != 1 || retried[1] != lines[0].BindingID {
		t.Fatalf("resume %s, retried %v, lines %+v", v.Resume, retried, lines)
	}
}
