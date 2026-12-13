package dingtalksetup

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im/dingtalk/dingtalktest"
	"agentrelay/internal/setup"
)

const tmplA = "4f1c2b9e-0000-4000-8000-synthetic01.schema"

// TestCardStep: 「卡片按钮」 takes a template ID of the right shape or 「先不
// 用按钮」; the binding made afterwards carries the template, and a later
// change reaches the stored binding.
func TestCardStep(t *testing.T) {
	f := newFx(t)
	f.configure()
	if f.step(stepCard).Done {
		t.Fatal("the card step is done before an answer")
	}
	r, err := f.p.Submit(f.ctx, stepCard, map[string]string{"template_id": "not a template"}, nil)
	if err != nil || item(r, "template").Code != CodeBadTemplate {
		t.Fatalf("bad template: %v %s", err, show(r))
	}
	if r, err = f.p.Submit(f.ctx, stepCard, map[string]string{"template_id": " " + tmplA + " "}, nil); err != nil ||
		item(r, "template").Status != setup.Recorded {
		t.Fatalf("template: %v %s", err, show(r))
	}
	if !f.step(stepCard).Done {
		t.Fatal("the card step is not done with a template")
	}
	f.push(ownerMsg("msgB", f.codeText()))
	f.until(stepCode, func(r setup.Result) bool { return r.Passed() })
	id := f.bind()
	tmpl := func() string {
		var s string
		if err := f.db.QueryRow(`SELECT card_template_id FROM binding WHERE id = ?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if tmpl() != tmplA {
		t.Fatalf("binding template %q", tmpl())
	}
	if err := f.p.Act(f.ctx, stepCard, "card_skip"); err != nil {
		t.Fatal(err)
	}
	if s := f.step(stepCard); !s.Done || s.Skipped == "" || tmpl() != "" {
		t.Fatalf("after 先不用按钮: %+v, binding %q", s, tmpl())
	}
	f.start() // a restart keeps the answer
	if !f.step(stepCard).Done {
		t.Fatal("the answer is lost after a restart")
	}
}

// TestVerificationWithButton: on a line with a card template the
// verification card is an advanced card with 「收到了」; the fourth item
// waits for the owner's tap, someone else's tap does not count, and the
// owner's turns the card 已验通.
func TestVerificationWithButton(t *testing.T) {
	f := newFx(t)
	f.configure()
	if _, err := f.p.Submit(f.ctx, stepCard, map[string]string{"template_id": tmplA}, nil); err != nil {
		t.Fatal(err)
	}
	f.push(ownerMsg("msgB", f.codeText()))
	f.until(stepCode, func(r setup.Result) bool { return r.Passed() })
	id := f.bind()
	c, err := f.p.StartVerify(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	f.push(ownerMsg("msgV2", c.Text))
	f.waitFor("the card updated", func() bool {
		r, _ := f.p.VerifyStatus(f.ctx, id)
		return len(r.Items) == 4 && item(r, "card_updated").Status == setup.Pass
	})
	r, _ := f.p.VerifyStatus(f.ctx, id)
	if item(r, "button").Status != setup.Waiting || r.Passed() {
		t.Fatalf("before the tap: %s", show(r))
	}
	ds := f.srv.Delivers()
	if len(ds) != 1 || ds[0].TemplateID != tmplA || ds[0].Params["btn1_text"] != "收到了" || len(f.srv.Cards()) != 0 {
		t.Fatalf("delivers %+v, StandardCards %d", ds, len(f.srv.Cards()))
	}
	tap := dingtalktest.Tap{OutTrackID: ds[0].OutTrackID, CorpID: corpA, UserID: "staff-someone-else", SpaceType: "IM_ROBOT", Slot: "1"}
	if _, err := f.srv.PushTap(clientA, tap); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if r, _ := f.p.VerifyStatus(f.ctx, id); item(r, "button").Status != setup.Waiting {
		t.Fatalf("someone else's tap counted: %s", show(r))
	}
	tap.UserID = staffA
	if _, err := f.srv.PushTap(clientA, tap); err != nil {
		t.Fatal(err)
	}
	f.waitFor("the verification", func() bool {
		r, _ := f.p.VerifyStatus(f.ctx, id)
		return r.Passed()
	})
	f.waitFor("已验通 on the card", func() bool {
		for _, u := range f.srv.InstanceUpdates() {
			if u.Params["title"] == "已验通" && strings.HasPrefix(u.Params["btn1_text"], "已验通") && u.Params["btn1_state"] == "disabled" {
				return true
			}
		}
		return false
	})
	if len(f.admitted()) != 0 {
		t.Fatalf("the verification reached the scheduler: %+v", f.admitted())
	}
}

// A line with a card template whose button card the app is refused (the
// template is wrong, or the interactive card permission is not on): the
// channel falls back to a card without a button, so the fourth item has
// nothing to wait for. The trial passes once that card is updated, instead
// of waiting for a tap on a button that does not exist.
func TestVerificationFallsBackToACardWithoutButton(t *testing.T) {
	f := newFx(t)
	f.configure()
	if _, err := f.p.Submit(f.ctx, stepCard, map[string]string{"template_id": tmplA}, nil); err != nil {
		t.Fatal(err)
	}
	f.srv.RefuseTemplate(tmplA)
	f.push(ownerMsg("msgB", f.codeText()))
	f.until(stepCode, func(r setup.Result) bool { return r.Passed() })
	id := f.bind()
	c, err := f.p.StartVerify(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	f.push(ownerMsg("msgV3", c.Text))
	f.waitFor("the verification, with no button to tap", func() bool {
		r, _ := f.p.VerifyStatus(f.ctx, id)
		return r.Passed()
	})
	r, _ := f.p.VerifyStatus(f.ctx, id)
	if len(r.Items) != 3 {
		t.Fatalf("items %s; a card without a button has no fourth item", show(r))
	}
	if len(f.srv.Cards()) == 0 {
		t.Fatal("no StandardCard was sent after the refusal")
	}
}
