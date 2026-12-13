package larksetup

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im/lark"
	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/setup"
)

// contactCards are the first-message cards sent and their last state.
func (f *fx) contactCard() (id, title, button string) {
	f.t.Helper()
	msgs, patches, _, _ := f.srv.Snapshot()
	content := ""
	for _, m := range msgs {
		if m.MsgType == "interactive" && m.ChatID == chatA && cardTitle(m.Content) == "连上了你的 Mac" {
			id, content = m.ID, m.Content
		}
	}
	for _, p := range patches {
		if p.ID == id {
			content = p.Content
		}
	}
	return id, cardTitle(content), cardButton(content)
}

// cardButton is the text of a card's first button.
func cardButton(content string) string {
	i := strings.Index(content, `"tag":"button"`)
	if i < 0 {
		return ""
	}
	rest := content[i:]
	j := strings.Index(rest, `"content":"`)
	if j < 0 {
		return ""
	}
	rest = rest[j+len(`"content":"`):]
	k := strings.Index(rest, `"`)
	return rest[:k]
}

func (f *fx) contact() *setup.Candidate {
	f.t.Helper()
	c, err := f.p.Candidate(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fx) tapContact(openID string) []byte {
	f.t.Helper()
	id, _, _ := f.contactCard()
	f.p.mu.Lock()
	var verifyID string
	for _, c := range f.p.contacts {
		verifyID = c.id
	}
	f.p.mu.Unlock()
	return f.push(appA, larktest.CallbackEvent(larktest.Click{AppID: appA, Tenant: tenantA, OpenID: openID, ChatID: chatA, MessageID: id,
		Value: map[string]any{"verify_id": verifyID}}))
}

// The first message (the third screen): only once the page armed it, only
// the private chat of the app's own tenant; it is answered with
// 「是你本人吗？」, someone else's tap does not count, the owner's tap and
// the page's 「是我」 bind, the card turns 「✓ 是我」 and the same exchange is
// the verification; once the line is in effect the message reaches the
// scheduler as the first task.
func TestFirstMessageBindsAndBecomesTheFirstTask(t *testing.T) {
	f := newFx(t)
	f.configureExisting()
	first := codeMsg("看看这个项目是做什么的，用三句话告诉我")
	f.push(appA, larktest.MessageEvent(first))
	if c := f.contact(); c != nil {
		t.Fatalf("not armed yet, but %+v", c)
	}
	link, _, ok := f.p.OpenChat(f.ctx)
	if !ok || link != AppLink+appA {
		t.Fatalf("open chat: %q %v", link, ok)
	}
	group := first
	group.ChatType, group.ChatID = "group", "oc_group_synthetic"
	f.push(appA, larktest.MessageEvent(group))
	other := first
	other.SenderTenant = "tenant_other_synthetic"
	f.push(appA, larktest.MessageEvent(other))
	if c := f.contact(); c != nil {
		t.Fatalf("a group or another tenant's message was taken: %+v", c)
	}
	f.push(appA, larktest.MessageEvent(first))
	f.waitFor("the card", func() bool { id, _, _ := f.contactCard(); return id != "" })
	c := f.contact()
	if c == nil || c.Text != first.Text || c.Phone || c.Auto || c.Binding.OwnerUserID != owner || !strings.Contains(c.Summary, "看看这个项目") {
		t.Fatalf("candidate %+v", c)
	}
	if _, _, b := f.contactCard(); b != "是我，开始干活" {
		t.Fatalf("button %q", b)
	}
	f.tapContact("ou_someone_else_synthetic")
	if c := f.contact(); c.Phone {
		t.Fatal("someone else's tap counted")
	}
	f.tapContact(owner)
	f.waitFor("the phone's tap", func() bool { return f.contact().Phone })
	f.waitFor("the card says the Mac confirms too", func() bool { _, _, b := f.contactCard(); return b == "已在 Lark 上确认" })
	id := f.storeBinding(f.contact())
	if err := f.p.Bound(f.ctx, id); err != nil {
		t.Fatal(err)
	}
	if ch, err := f.p.StartVerify(f.ctx, id); err != nil || ch.Text != "" {
		t.Fatalf("the first message is the verification: %+v %v", ch, err)
	}
	f.waitFor("the verification", func() bool { r, _ := f.p.VerifyStatus(f.ctx, id); return r.Passed() })
	if _, _, b := f.contactCard(); !strings.HasPrefix(b, "✓ 是我") {
		t.Fatalf("button after both confirmed %q", b)
	}
	msgs, _, _, _ := f.srv.Snapshot()
	for _, m := range msgs {
		if m.MsgType == "text" && m.ChatID == chatA {
			t.Fatalf("no welcome text on the first message's path: %+v", m)
		}
	}
	if len(f.admitted()) != 0 {
		t.Fatalf("the first message reached the scheduler before its line: %+v", f.admitted())
	}
	f.exec(`UPDATE setup_profile SET effective=1, line_state='active' WHERE binding_id=?`, id)
	f.p.Activated(f.ctx, id)
	f.waitFor("the first task", func() bool { return len(f.admitted()) == 1 })
	if ev := f.admitted()[0]; ev.Text != first.Text || ev.BindingID != id {
		t.Fatalf("first task %+v", ev)
	}
	f.p.Activated(f.ctx, id)
	if n := len(f.admitted()); n != 1 {
		t.Fatalf("handed over %d times", n)
	}
}

// The scan path: when the sender is the person who scanned, the phone's
// tap alone binds (Auto) and the card turns 「✓ 是我」 at once; 「不是我」
// refuses the sender for the rest of the setup.
func TestFirstMessageOfTheScannerAndRefusal(t *testing.T) {
	f := newFx(t)
	f.kc.Set(lark.KeychainService, appA, secretA)
	f.p.mu.Lock()
	f.p.setApp(ModeScan, appA, owner, "lark")
	f.p.mu.Unlock()
	f.ch.Hold(appA, secretA)
	f.waitFor("online", func() bool { return f.ch.Status(appA).Online() })
	f.p.OpenChat(f.ctx)
	f.push(appA, larktest.MessageEvent(codeMsg("把这个文件夹里的文件列个清单")))
	f.waitFor("the card", func() bool { id, _, _ := f.contactCard(); return id != "" })
	if c := f.contact(); !c.Auto || c.Phone {
		t.Fatalf("candidate %+v", c)
	}
	data := f.tapContact(owner)
	var a struct {
		Card *struct {
			Data json.RawMessage `json:"data"`
		} `json:"card"`
	}
	_ = json.Unmarshal(data, &a)
	if a.Card == nil || !strings.Contains(string(a.Card.Data), "✓ 是我") {
		t.Fatalf("the tap's answer %s", data)
	}
	if c := f.contact(); !c.Phone || !c.Auto {
		t.Fatalf("after the tap %+v", c)
	}
	if err := f.p.Reject(f.ctx); err != nil {
		t.Fatal(err)
	}
	if c := f.contact(); c != nil {
		t.Fatalf("after 「不是我」 %+v", c)
	}
	f.push(appA, larktest.MessageEvent(codeMsg("再来一次")))
	if c := f.contact(); c != nil {
		t.Fatalf("a refused sender's message was taken: %+v", c)
	}
}

// 「用我已经有的 Lark 应用」: the credentials, the connection, the bot and the
// scopes are checked; the subscriptions and the publishing are 「发消息时确
// 认」; a missing scope or bot holds the step with what to fix; refused
// credentials name both reasons; the earlier bridge's App ID is filled in
// and warned about.
func TestOwnAppChecklist(t *testing.T) {
	f := newFx(t)
	f.p.cfg.OldBridgeApp = appA
	if err := f.p.Act(f.ctx, stepCred, "mode_own"); err != nil {
		t.Fatal(err)
	}
	s := f.step(stepOwn)
	if d, _ := s.Data.(map[string]any); d["prefill"] != appA || s.Done {
		t.Fatalf("own step before: %+v", s)
	}
	submit := func(secret string) setup.Result {
		t.Helper()
		f.kc.Set(lark.KeychainService, pendingAccount, secret)
		r, err := f.p.Submit(f.ctx, stepOwn, map[string]string{"app_id": appA}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := submit("wrong-secret")
	if fl := r.Failure(); fl == nil || fl.ID != "cred" || fl.Fix == nil || !strings.Contains(fl.Fix.Text, "飞书") || fl.Fix.Action != "mode_new" {
		t.Fatalf("refused credentials: %s %+v", show(r), r.Failure())
	}
	f.srv.With(func(s *larktest.Server) {
		s.Scopes = map[string]map[string]bool{appA: {"im:message.p2p_msg:readonly": true, "im:message:send_as_bot": true}}
	})
	r = submit(secretA)
	sc := item(r, "scopes")
	if sc.Status != setup.Fail || sc.Fix == nil || strings.Join(sc.Fix.Copy, ",") != "im:resource" || f.step(stepOwn).Done {
		t.Fatalf("a missing scope: %s %+v", show(r), sc.Fix)
	}
	if item(r, "events").Status != setup.Later || item(r, "publish").Status != setup.Later || r.Note != "old_bridge" {
		t.Fatalf("later items and the warning: %s note %q", show(r), r.Note)
	}
	f.srv.With(func(s *larktest.Server) { s.Scopes = nil; s.NoBot = map[string]bool{appA: true} })
	if r := f.check(stepOwn); item(r, "bot").Status != setup.Fail || item(r, "scopes").Status != setup.Pass {
		t.Fatalf("no bot: %s", show(r))
	}
	f.srv.With(func(s *larktest.Server) { s.NoBot = nil })
	if r := f.check(stepOwn); !passed(r) || !f.step(stepOwn).Done || item(r, "online").Status != setup.Pass {
		t.Fatalf("all fixed: %s", show(r))
	}
	if got := ids(mustSteps(t, f)); strings.Join(got, ",") != "lo-own,lm-code,menu" {
		t.Fatalf("own steps %v", got)
	}
	if err := f.p.Act(f.ctx, stepOwn, "mode_new"); err != nil || f.step(stepScan).Done {
		t.Fatalf("back to 新建: %v", err)
	}
}

// The earlier bridge's App ID while the bridge runs: the app is not
// connected (the two would share its messages) and the step asks to stop
// the bridge, with the command, or to create a new bot. Once it stopped,
// the list passes with the bridge's item ✓; a failing look is 「发消息时
// 确认」.
func TestOwnAppOldBridgeRunning(t *testing.T) {
	f := newFx(t)
	f.p.cfg.OldBridgeApp = appA
	proc, perr := setup.OldBridgeProc{Running: true, Stop: "launchctl bootout gui/501/com.example.bridge"}, error(nil)
	f.p.cfg.OldBridgeRunning = func(context.Context) (setup.OldBridgeProc, error) { return proc, perr }
	if err := f.p.Act(f.ctx, stepCred, "mode_own"); err != nil {
		t.Fatal(err)
	}
	f.kc.Set(lark.KeychainService, pendingAccount, secretA)
	r, err := f.p.Submit(f.ctx, stepOwn, map[string]string{"app_id": appA}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fl := r.Failure()
	if fl == nil || fl.ID != "old_bridge" || fl.Fix == nil || fl.Fix.Action != "stop_bridge" ||
		strings.Join(fl.Fix.Copy, "") != proc.Stop || f.step(stepOwn).Done {
		t.Fatalf("bridge running: %s %+v", show(r), fl)
	}
	if item(r, "online").Status != setup.Todo {
		t.Fatalf("checked the connection while the bridge runs: %s", show(r))
	}
	if f.kc.get(lark.SecretRef(appA)) != secretA {
		t.Fatal("the secret was not kept")
	}
	time.Sleep(300 * time.Millisecond)
	if f.ch.Status(appA).Online() {
		t.Fatal("connected while the earlier bridge runs")
	}
	proc = setup.OldBridgeProc{}
	r = f.check(stepOwn)
	if !passed(r) || item(r, "old_bridge").Status != setup.Pass || !f.step(stepOwn).Done {
		t.Fatalf("bridge stopped: %s", show(r))
	}
	perr = errors.New("ps failed")
	if r := f.check(stepOwn); !passed(r) || item(r, "old_bridge").Status != setup.Later {
		t.Fatalf("bridge unknown: %s", show(r))
	}
	// Another app is not the bridge's business.
	perr, proc = nil, setup.OldBridgeProc{Running: true}
	f.p.cfg.OldBridgeApp = "cli_someotherapp"
	if r := f.check(stepOwn); !passed(r) || item(r, "old_bridge").ID != "" {
		t.Fatalf("other app: %s", show(r))
	}
}

func mustSteps(t *testing.T, f *fx) []setup.ChannelStep {
	t.Helper()
	steps, err := f.p.Steps(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return steps
}
