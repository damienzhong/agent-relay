package dingtalksetup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/setup"
)

// TestStepsInOrder: the steps of FLOWS.dt in order; the permission comes
// first and, without it, the note for the administrator is shown and kept
// across a restart; the pages the app's credentials cannot ask about are
// only recorded; the permission and the version can wait for an
// administrator; the icons are shown through RevealAssets; Steps never
// touches the network.
func TestStepsInOrder(t *testing.T) {
	f := newFx(t)
	steps, err := f.p.Steps(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range steps {
		ids = append(ids, s.ID)
		if s.Link != nil && !strings.HasPrefix(s.Link.URL, "https://open-dev.dingtalk.com") && s.Link.URL != cardPlatform {
			t.Errorf("%s links to %s", s.ID, s.Link.URL)
		}
	}
	if strings.Join(ids, ",") != "dt-perm,dt-app,dt-cred,dt-bot,dt-permset,dt-pub,dt-card,dt-code" {
		t.Fatalf("steps %v", ids)
	}
	if f.step(stepPerm).Done {
		t.Fatal("the permission step is done before an answer")
	}
	if r := f.check(stepPerm); item(r, "permission").Code != CodeAppNotAnswered {
		t.Fatalf("no answer: %s", show(r))
	}
	if err := f.p.Act(f.ctx, stepPerm, "perm_no"); err != nil {
		t.Fatal(err)
	}
	d, _ := f.step(stepPerm).Data.(map[string]any)
	if note, _ := d["code"].(string); note != adminNote || !strings.Contains(fmt.Sprint(d["hint"]), "进度已保存") {
		t.Fatalf("admin note %v", d)
	}
	if r := f.check(stepPerm); item(r, "permission").Status != setup.Fail || item(r, "permission").Code != CodeNoPermission {
		t.Fatalf("no permission: %s", show(r))
	}
	f.start() // a restart keeps the answer
	if d, _ := f.step(stepPerm).Data.(map[string]any); d["code"] != adminNote {
		t.Fatal("the note is gone after a restart")
	}
	for _, a := range f.step(stepPerm).Actions {
		if a.ID == "yes" || a.ID == "no" {
			t.Fatalf("action %q is setup's binding action", a.ID)
		}
	}
	if err := f.p.Act(f.ctx, stepPerm, "perm_yes"); err != nil {
		t.Fatal(err)
	}
	if !f.step(stepPerm).Done || f.step(stepPerm).Data != nil {
		t.Fatal("the permission step after 「能」")
	}
	if r := f.check(stepApp); !r.Passed() || r.Items[0].Status != setup.Recorded || !f.step(stepApp).Done {
		t.Fatalf("app: %s", show(r))
	}
	r := f.check(stepBot)
	if !r.Passed() || item(r, "bot").Status != setup.Recorded || item(r, "stream").Status != setup.Recorded || !f.step(stepBot).Done {
		t.Fatalf("bot: %s", show(r))
	}
	if err := f.p.Act(f.ctx, stepBot, "icons"); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(f.revealed) != fmt.Sprint([][]string{Assets}) {
		t.Fatalf("revealed %v", f.revealed)
	}
	f.noReveal = true
	f.start()
	if err := f.p.Act(f.ctx, stepBot, "icons"); err == nil || !strings.Contains(err.Error(), Assets[0]) {
		t.Fatalf("icons without the GUI: %v", err)
	}
	for _, c := range []struct{ step, done string }{{stepPermset, "permission"}, {stepPub, "published"}} {
		if err := f.p.Act(f.ctx, c.step, "review"); err != nil {
			t.Fatal(err)
		}
		s := f.step(c.step)
		if s.Done || len(s.Actions) != 1 || s.Actions[0].ID != "approved" {
			t.Fatalf("%s while waiting: %+v", c.step, s)
		}
		if r := f.check(c.step); !r.Waiting() {
			t.Fatalf("%s: %s", c.step, show(r))
		}
		if err := f.p.Act(f.ctx, c.step, "approved"); err != nil {
			t.Fatal(err)
		}
		if r := f.check(c.step); !r.Passed() || item(r, c.done).Status != setup.Recorded || !f.step(c.step).Done {
			t.Fatalf("%s approved: %s", c.step, show(r))
		}
	}
	if f.srv.TokenRequests() != 0 || f.srv.Opens(clientA) != 0 || len(f.srv.Requests()) != 0 {
		t.Fatal("the steps touched the network before the credentials")
	}
	if err := f.p.Act(f.ctx, stepApp, "nope"); err == nil {
		t.Fatal("an unknown action was taken")
	}
}

// TestCredentials: a Client ID of the wrong shape, a missing secret and
// wrong credentials fail at 凭据有效; the right ones (with spaces around)
// pass, the secret moves from the pending account to the app's account
// and is in no file, the Stream connection is online and reported apart;
// a wrong secret in the keychain later is a credential failure; a locked
// keychain item says so; a restart keeps the connection.
func TestCredentials(t *testing.T) {
	f := newFx(t)
	submit := func(id string) setup.Result {
		t.Helper()
		r, err := f.p.Submit(f.ctx, stepCred, map[string]string{"client_id": id}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := submit("ding/bad"); item(r, "cred").Code != CodeBadClientID {
		t.Fatalf("bad id: %s", show(r))
	}
	if r := submit(clientA); item(r, "cred").Code != CodeSecretMissing {
		t.Fatalf("no secret: %s", show(r))
	}
	f.kc.Set(dingtalk.KeychainService, pendingAccount, "wrong-secret")
	if r := submit(clientA); item(r, "cred").Code != CodeCredentials || item(r, "cred").Fix == nil {
		t.Fatalf("wrong secret: %s", show(r))
	}
	if f.step(stepCred).Done {
		t.Fatal("done with wrong credentials")
	}
	f.kc.Set(dingtalk.KeychainService, pendingAccount, "  "+secretA+"\n")
	r := submit("  " + clientA + " ")
	if !r.Passed() || item(r, "cred").Status != setup.Pass || item(r, "online").Status != setup.Pass {
		t.Fatalf("right credentials: %s", show(r))
	}
	if v, ok := f.kc.get(dingtalk.SecretRef(clientA)); !ok || v != secretA {
		t.Fatalf("app secret %q %v", v, ok)
	}
	if _, ok := f.kc.get(dingtalk.KeychainService + "/" + pendingAccount); ok {
		t.Fatal("the pending secret is still there")
	}
	b, _ := os.ReadFile(f.state)
	if strings.Contains(string(b), secretA) || !strings.Contains(string(b), clientA) {
		t.Fatalf("state file %s", b)
	}
	if !f.step(stepCred).Done || !f.ch.Status(clientA).Online() {
		t.Fatal("not done or not online")
	}
	if r := f.check(stepCred); !r.Passed() {
		t.Fatalf("check again: %s", show(r))
	}
	// A restart: the provider holds the app's connection again.
	f.ch.Release(clientA)
	f.start()
	f.waitFor("online after the restart", func() bool { return f.ch.Status(clientA).Online() })
	// The secret in the keychain is wrong now: the connection and the
	// token are refused.
	f.kc.Set(dingtalk.KeychainService, clientA, "rotated-wrong-secret")
	r = f.until(stepCred, func(r setup.Result) bool { return item(r, "cred").Status == setup.Fail })
	if item(r, "cred").Code != CodeCredentials {
		t.Fatalf("rotated secret: %s", show(r))
	}
	// Unreadable (any read error): the secret is missing; the owner
	// enters it again.
	f.kc.Set(dingtalk.KeychainService, clientA, "locked")
	if r := f.check(stepCred); item(r, "cred").Code != CodeSecretMissing {
		t.Fatalf("unreadable: %s", show(r))
	}
}

// The two buttons that put files in front of the owner (「下载图标和预览图」,
// 「显示卡片模板」) hand the right files over, and when they cannot the page
// is told why: a bare 「没有成功」 left the owner clicking a dead button.
func TestRevealButtonsHandOverTheFilesAndSayWhyTheyFail(t *testing.T) {
	var got [][]string
	f := newFx(t)
	f.p.cfg.RevealAssets = func(_ context.Context, paths []string) error { got = append(got, paths); return nil }
	if err := f.p.Act(f.ctx, stepBot, "icons"); err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], Assets) {
		t.Fatalf("icons: %v, %v", got, err)
	}
	if err := f.p.Act(f.ctx, stepCard, "template"); err != nil || len(got) != 2 || !reflect.DeepEqual(got[1], []string{TemplateJSON, TemplateFile}) {
		t.Fatalf("template: %v, %v", got, err)
	}
	f.p.cfg.RevealAssets = func(context.Context, []string) error { return errors.New("找不到素材") }
	var we setup.ErrWorkspace
	if err := f.p.Act(f.ctx, stepBot, "icons"); !errors.As(err, &we) || we.Reason != "找不到素材" {
		t.Fatalf("a failure must reach the page with its reason: %v", err)
	}
	f.p.cfg.RevealAssets = nil
	if err := f.p.Act(f.ctx, stepCard, "template"); !errors.As(err, &we) || !strings.Contains(we.Reason, TemplateJSON) {
		t.Fatalf("without a revealer the page says where the file is: %v", err)
	}
}
