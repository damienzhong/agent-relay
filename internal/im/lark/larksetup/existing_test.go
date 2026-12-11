package larksetup

import (
	"strings"
	"testing"

	"agentrelay/internal/im/lark"
	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/setup"
)

// The existing-app path in its order: prepare the app (only a
// confirmation), paste the credentials (checked on Lark international,
// the secret moved to the app's keychain item, the bot and the scopes
// asked, the long connection online), then save the event subscription, which needs the connection
// online (otherwise the step fails and points back), then publish.
func TestExistingAppInOrder(t *testing.T) {
	f := newFx(t)
	if err := f.p.Act(f.ctx, stepScan, "existing"); err != nil {
		t.Fatal(err)
	}
	if r := f.check(stepEvent); item(r, "online").Code != CodeNoApp || item(r, "online").Fix.Jump != "lark/lm-cred" {
		t.Fatalf("event step before the credentials: %s", show(r))
	}
	if err := f.p.Act(f.ctx, stepApp, "done"); err != nil || !f.step(stepApp).Done {
		t.Fatalf("app step: %v", err)
	}
	form := f.step(stepCred).Form
	if len(form) != 2 || !form[1].Secret || form[1].Keychain == nil || form[1].Keychain.Service != lark.KeychainService {
		t.Fatalf("form %+v", form)
	}
	// Wrong App ID, wrong secret: refused with the fix.
	f.kc.Set(lark.KeychainService, pendingAccount, secretA)
	r, _ := f.p.Submit(f.ctx, stepCred, map[string]string{"app_id": "a1b2"}, nil)
	if item(r, "cred").Code != "bad_app_id" {
		t.Fatalf("bad App ID: %s", show(r))
	}
	f.kc.Set(lark.KeychainService, pendingAccount, "wrong-secret")
	r, _ = f.p.Submit(f.ctx, stepCred, map[string]string{"app_id": appA}, nil)
	if it := item(r, "cred"); it.Code != CodeCredentials || it.Fix == nil {
		t.Fatalf("wrong secret: %s", show(r))
	}
	if f.step(stepCred).Done {
		t.Fatal("refused credentials made the step done")
	}
	// The right ones (pasted with a trailing space).
	f.kc.Set(lark.KeychainService, pendingAccount, secretA+" ")
	r, _ = f.p.Submit(f.ctx, stepCred, map[string]string{"app_id": " " + appA}, nil)
	if !passed(r) || item(r, "online").Status != setup.Pass || item(r, "bot").Status != setup.Pass ||
		item(r, "scopes").Status != setup.Pass || item(r, "brand").Status != setup.Pass {
		t.Fatalf("right credentials: %s", show(r))
	}
	if f.kc.get(lark.SecretRef(appA)) != secretA || f.kc.get(lark.KeychainService+"/"+pendingAccount) != "" {
		t.Fatalf("keychain %v", f.kc.items)
	}
	if strings.Contains(toJSON(r), secretA) {
		t.Fatal("the secret is in the result")
	}
	// The bot and the scopes are asked with the credentials (P47).
	f.srv.With(func(s *larktest.Server) {
		s.Scopes = map[string]map[string]bool{appA: {"im:message.p2p_msg:readonly": true, "im:message": true}}
	})
	if r := f.check(stepCred); item(r, "scopes").Status != setup.Fail || strings.Join(item(r, "scopes").Fix.Copy, ",") != "im:resource" ||
		!strings.Contains(item(r, "scopes").Fix.Text, "重新检查") {
		t.Fatalf("a missing scope: %s", show(r))
	}
	f.srv.With(func(s *larktest.Server) { s.Scopes = nil; s.NoBot = map[string]bool{appA: true} })
	if r := f.check(stepCred); item(r, "bot").Code != "no_bot" || item(r, "scopes").Status != setup.Pass {
		t.Fatalf("no bot: %s", show(r))
	}
	f.srv.With(func(s *larktest.Server) { s.NoBot = nil })
	// The subscription: online, so recorded and done.
	r = f.check(stepEvent)
	if item(r, "online").Status != setup.Pass || item(r, "subscribed").Status != setup.Recorded || !f.step(stepEvent).Done {
		t.Fatalf("event step: %s", show(r))
	}
	// With the connection down the event step fails and points back.
	f.srv.With(func(s *larktest.Server) { s.EndpointCode = 1000040350 })
	f.srv.Drop(appA)
	f.waitFor("the connection down", func() bool { return !f.ch.Status(appA).Online() })
	if r := f.check(stepEvent); item(r, "online").Status != setup.Fail || item(r, "online").Fix.Jump != "lark/lm-cred" {
		t.Fatalf("event step offline: %s", show(r))
	}
	// Publishing: under review waits; approved records it.
	if err := f.p.Act(f.ctx, stepPublish, "review"); err != nil {
		t.Fatal(err)
	}
	if r := f.check(stepPublish); !r.Waiting() {
		t.Fatalf("under review: %s", show(r))
	}
	if err := f.p.Act(f.ctx, stepPublish, "approved"); err != nil {
		t.Fatal(err)
	}
	if r := f.check(stepPublish); item(r, "published").Status != setup.Recorded || !f.step(stepPublish).Done {
		t.Fatalf("approved: %s", show(r))
	}
}

// TestDefaultIsCreateOrSelect: a fresh Lark setup starts on 创建或选择应用,
// with the scan one link away (design「创建或选择应用（默认路径）」).
func TestDefaultIsCreateOrSelect(t *testing.T) {
	f := newFx(t)
	s := f.step(stepApp)
	if s.Title != "创建或选择应用" || s.Done {
		t.Fatalf("first step %+v", s.Step)
	}
	if len(s.Actions) != 2 || s.Actions[1].ID != "scan" {
		t.Fatalf("actions %+v", s.Actions)
	}
	if f.p.firstStepKey() != key(stepCred) {
		t.Fatalf("first step key %s", f.p.firstStepKey())
	}
}
