package larksetup

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"net/url"
	"strings"
	"testing"

	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/setup"
)

// The bot menu is optional (P25): skipped until the setup page turns it
// on; then the scan's template asks for the menu event too, the step
// records the owner's configuration, and a menu click of the bound owner
// shows up in its check (someone else's does not).
func TestMenuStepIsOptional(t *testing.T) {
	f := newScanFx(t)
	if s := f.step(stepMenu); s.Skipped == "" {
		t.Fatal("the menu step is not skipped while the option is off")
	}
	f.mu.Lock()
	f.menu = true
	f.mu.Unlock()
	if s := f.step(stepMenu); s.Skipped != "" || s.Done {
		t.Fatalf("menu step %+v", s)
	}
	f.srv.Registration(0, larktest.Pending())
	f.check(stepScan)
	d, _ := f.step(stepScan).Data.(map[string]any)
	u, _ := url.Parse(d["url"].(string))
	raw, err := base64.RawURLEncoding.DecodeString(u.Query().Get("addons"))
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	addons, _ := io.ReadAll(zr)
	for _, s := range []string{`"preset":false`, "im:message.p2p_msg:readonly", "im:message:send_as_bot", "im:resource",
		"im.message.receive_v1", "card.action.trigger", "application.bot.menu_v6"} {
		if !strings.Contains(string(addons), s) {
			t.Fatalf("addons %s lack %s", addons, s)
		}
	}
	// The owner's effective line, then the clicks.
	f.p.Act(f.ctx, stepScan, "existing")
	id := f.bindOwner()
	f.exec(`UPDATE setup_profile SET effective = 1, line_state = 'active' WHERE binding_id = ?`, id)
	r := f.check(stepMenu)
	if item(r, "click").Status != setup.Recorded || !f.step(stepMenu).Done {
		t.Fatalf("menu check before a click: %s", show(r))
	}
	f.push(appA, larktest.MenuEvent(larktest.Menu{AppID: appA, Tenant: tenantA, OpenID: "ou_someone_else_synthetic", Key: "status"}))
	if r := f.check(stepMenu); item(r, "click").Status != setup.Recorded {
		t.Fatalf("someone else's click counted: %s", show(r))
	}
	f.push(appA, larktest.MenuEvent(larktest.Menu{AppID: appA, Tenant: tenantA, OpenID: owner, Key: "status"}))
	f.waitFor("the owner's click", func() bool { return item(f.check(stepMenu), "click").Status == setup.Pass })
	// The click also went on to the scheduler, as /status.
	f.waitFor("the menu event admitted", func() bool {
		for _, ev := range f.admitted() {
			if ev.MenuKey == "status" && ev.SenderID == owner && ev.BindingID == id {
				return true
			}
		}
		return false
	})
}

// Steps only reads memory (it runs on every page refresh): no request to
// the platform or the accounts domain, before or after a scan began.
func TestStepsTouchNoNetwork(t *testing.T) {
	f := newFx(t)
	f.srv.Registration(0, larktest.Pending())
	count := func() int {
		_, _, _, reqs := f.srv.Snapshot()
		b, p := f.srv.RegistrationCounts()
		return len(reqs) + b + p
	}
	before := count()
	for i := 0; i < 5; i++ {
		if _, err := f.p.Steps(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if count() != before {
		t.Fatal("Steps made requests")
	}
	if begins, _ := f.srv.RegistrationCounts(); begins != 0 {
		t.Fatal("Steps started a registration")
	}
}

// The scan path's publish step can be skipped (the platform cannot be
// asked whether it is needed, P26); under review it waits.
func TestScanPublishStep(t *testing.T) {
	f := newScanFx(t)
	if err := f.p.Act(f.ctx, stepPublishScan, "review"); err != nil {
		t.Fatal(err)
	}
	if r := f.check(stepPublishScan); !r.Waiting() {
		t.Fatalf("%s", show(r))
	}
	s := f.step(stepPublishScan)
	if len(s.Actions) != 1 || s.Actions[0].ID != "approved" || s.Done {
		t.Fatalf("under review: %+v", s.Actions)
	}
	f2 := newScanFx(t)
	if err := f2.p.Act(f2.ctx, stepPublishScan, "skip"); err != nil || !f2.step(stepPublishScan).Done {
		t.Fatalf("skip: %v", err)
	}
	if err := f2.p.Act(f2.ctx, stepPublishScan, "nonsense"); err == nil {
		t.Fatal("an unknown action was taken")
	}
}
