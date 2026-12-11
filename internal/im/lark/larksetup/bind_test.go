package larksetup

import (
	"context"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/im/lark"
	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/setup"
)

func codeMsg(text string) larktest.Msg {
	return larktest.Msg{AppID: appA, Tenant: tenantA, OpenID: owner, ChatID: chatA, Text: text}
}

// storeBinding does what setup does on 「是我」: the binding row and its
// draft line.
func (f *fx) storeBinding(c *setup.Candidate) int64 {
	f.t.Helper()
	b := c.Binding
	id := f.exec(`INSERT INTO binding (channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, created_at)
		VALUES ('lark', ?, ?, ?, ?, ?, ?, 0)`, b.Platform, b.AppID, b.KeychainRef, b.TenantID, b.OwnerUserID, b.OwnerChatID)
	f.exec(`INSERT INTO setup_profile (binding_id, executor_profile_id, effective, line_state, updated_at) VALUES (?, 1, 0, 'draft', 0)`, id)
	return id
}

// The one-time code from the owner's private chat, over the formal receive
// path: taken by the provider (it never reaches the scheduler), shown for
// 「是我」 with the time, the chat type and the open_id's last 6; after
// 「是我」 the welcome text goes into the chat; sending the code again
// (a replay) binds nobody.
func TestCodeBindsTheOwner(t *testing.T) {
	f := newFx(t)
	f.configureExisting()
	code := f.codeText(stepCode)
	if r := f.check(stepCode); item(r, "message").Status != setup.Waiting {
		t.Fatalf("before the message: %s", show(r))
	}
	f.push(appA, larktest.MessageEvent(codeMsg(strings.ToLower(code)+"。")))
	f.waitFor("the candidate", func() bool { c, _ := f.p.Candidate(f.ctx); return c != nil })
	c, _ := f.p.Candidate(f.ctx)
	if !strings.Contains(c.Summary, "私聊（p2p）") || !strings.Contains(c.Summary, owner[len(owner)-6:]) || strings.Contains(c.Summary, owner) {
		t.Fatalf("summary %q", c.Summary)
	}
	for _, s := range []string{appA, owner, chatA, tenantA} {
		if !strings.Contains(c.Details, s) {
			t.Fatalf("details %q lack %s", c.Details, s)
		}
	}
	want := setup.BindingRecord{Platform: lark.Platform, AppID: appA, KeychainRef: lark.SecretRef(appA), TenantID: tenantA,
		OwnerUserID: owner, OwnerChatID: chatA}
	if c.Binding != want {
		t.Fatalf("binding %+v", c.Binding)
	}
	if r := f.check(stepCode); !passed(r) {
		t.Fatalf("check %s", show(r))
	}
	if len(f.admitted()) != 0 {
		t.Fatal("the code message reached the scheduler")
	}
	id := f.storeBinding(c)
	if err := f.p.Bound(f.ctx, id); err != nil {
		t.Fatal(err)
	}
	f.waitFor("the welcome text", func() bool {
		msgs, _, _, _ := f.srv.Snapshot()
		for _, m := range msgs {
			if m.MsgType == "text" && m.ChatID == chatA && strings.Contains(m.Content, "绑定好了") {
				return true
			}
		}
		return false
	})
	// A replay of the used code.
	f.push(appA, larktest.MessageEvent(codeMsg(code)))
	r := f.check(stepCode)
	if cand, _ := f.p.Candidate(f.ctx); cand != nil || item(r, "code").Code != CodeUsed {
		t.Fatalf("replay: candidate %v, %s", cand, show(r))
	}
}

// Refusals: a group, an external tenant, the bot's echo, another app, an
// expired code and a code voided by 「不是我」 make no candidate; each is
// shown with its reason.
func TestCodeRefusals(t *testing.T) {
	f := newFx(t)
	f.configureExisting()
	try := func(name string, m larktest.Msg, reason string) {
		t.Helper()
		f.push(appA, larktest.MessageEvent(m))
		f.waitFor(name, func() bool {
			r := f.check(stepCode)
			return r.Failure() != nil && r.Failure().Code == reason
		})
		if c, _ := f.p.Candidate(f.ctx); c != nil {
			t.Fatalf("%s made a candidate", name)
		}
	}
	code := f.codeText(stepCode)
	group := codeMsg(code)
	group.ChatType, group.ChatID = "group", "oc_group_synthetic"
	try("group", group, CodeNotP2P)
	ext := codeMsg(code)
	ext.SenderTenant = "tenant_outside"
	try("external", ext, CodeOtherTenant)
	echo := codeMsg(code)
	echo.SenderType = "app"
	try("echo", echo, CodeFromBot)
	// Another app's bot (its event on another connection).
	if !f.p.onCode(context.Background(), lark.Inbound{AppTenant: tenantA, Event: im.Event{Kind: im.EventMessage, AppID: "cli_other_app",
		Tenant: tenantA, SenderID: owner, ChatID: "oc_other", ChatType: im.ChatDirect, Text: code, DedupKey: "x"}}) {
		t.Fatal("a code message to another app was not taken")
	}
	if r := f.check(stepCode); r.Failure() == nil || r.Failure().Code != CodeOtherApp {
		t.Fatalf("other app: %s", show(r))
	}
	// Expired: the clock passes 10 minutes.
	f.clock.Advance(codeLife + time.Second)
	try("expired", codeMsg(code), CodeExpired)
	fresh := f.codeText(stepCode)
	if fresh == code {
		t.Fatal("no new code after the old one expired")
	}
	// 「不是我」 voids the code; the page shows a new one.
	f.push(appA, larktest.MessageEvent(codeMsg(fresh)))
	f.waitFor("a candidate", func() bool { c, _ := f.p.Candidate(f.ctx); return c != nil })
	if err := f.p.Reject(f.ctx); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.p.Candidate(f.ctx); c != nil {
		t.Fatal("the candidate survived 「不是我」")
	}
	d, _ := f.step(stepCode).Data.(map[string]any)
	if d["code"] == fresh || !strings.Contains(d["hint"].(string), "作废") {
		t.Fatalf("after 「不是我」: %v", d)
	}
	try("voided", codeMsg(fresh), CodeUsed)
}

// The scan path: the code's sender must be the open_id RegisterApp gave
// (P27); when it gave none, only the code and 「是我」 count, recorded.
func TestScanBindingChecksTheScanner(t *testing.T) {
	f := newFx(t)
	f.srv.Registration(0, larktest.Created(appA, secretA, owner, "lark"))
	f.until(stepScan, passed)
	code := f.codeText(stepCodeScan)
	other := codeMsg(code)
	other.OpenID = "ou_someone_else_synthetic"
	f.push(appA, larktest.MessageEvent(other))
	r := f.until(stepCodeScan, func(r setup.Result) bool { return r.Failure() != nil })
	if it := item(r, "sender"); it.Code != CodeOtherSender || it.Fix.Jump != "lark/lk-scan" {
		t.Fatalf("other sender: %s", show(r))
	}
	f.push(appA, larktest.MessageEvent(codeMsg(code)))
	f.waitFor("the owner's candidate", func() bool { c, _ := f.p.Candidate(f.ctx); return c != nil })
	if c, _ := f.p.Candidate(f.ctx); !strings.Contains(c.Details, "发送人就是扫码的人") {
		t.Fatalf("details %q", c.Details)
	}
	// No open_id from the scan: anyone with the code is a candidate, the
	// scanner item is only recorded.
	g := newFx(t)
	g.srv.Registration(0, larktest.Created(appA, secretA, "", "lark"))
	g.until(stepScan, passed)
	other.Text = g.codeText(stepCodeScan)
	g.push(appA, larktest.MessageEvent(other))
	g.waitFor("a candidate", func() bool { c, _ := g.p.Candidate(g.ctx); return c != nil })
	r = g.check(stepCodeScan)
	if it := item(r, "sender"); it.Status != setup.Recorded || !strings.Contains(it.Detail, "只用验证码") || !passed(r) {
		t.Fatalf("no scanner: %s", show(r))
	}
}
