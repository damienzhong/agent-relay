package larksetup

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im/lark"
	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/setup"
)

// The scan path: the first check starts the device registration and the
// step shows the QR code (a PNG made here from the authorization URL,
// which carries the minimal template) while the item waits; once the
// owner confirms on the phone the app exists, is Lark international, its
// secret is in the keychain (never in the state file or the page) and its
// long connection is online.
func TestScanCreatesTheApp(t *testing.T) {
	f := newScanFx(t)
	f.srv.Registration(0, larktest.Pending(), larktest.Created(appA, secretA, owner, "lark"))
	if s := f.step(stepScan); s.Check != "显示二维码" || s.Done {
		t.Fatalf("before the scan: %+v", s.Step)
	}
	r := f.check(stepScan)
	if item(r, "created").Status != setup.Waiting && !passed(r) {
		t.Fatalf("first check: %s", show(r))
	}
	s := f.step(stepScan)
	d, _ := s.Data.(map[string]any)
	img, _ := d["image"].(string)
	qrURL, _ := d["url"].(string)
	if !passed(r) {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(img, "data:image/png;base64,"))
		if err != nil {
			t.Fatalf("image %.40q: %v", img, err)
		}
		if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
			t.Fatalf("not a PNG: %v", err)
		}
		u, err := url.Parse(qrURL)
		if err != nil || !strings.HasPrefix(qrURL, f.srv.URL+"/page/cli?") || u.Query().Get("code") == "" || u.Query().Get("addons") == "" ||
			u.Query().Get("createOnly") != "true" || !strings.Contains(u.Query().Get("name"), "AgentRelay") {
			t.Fatalf("QR URL %q", qrURL)
		}
	}
	r = f.until(stepScan, passed)
	for _, id := range []string{"created", "brand", "keychain", "online"} {
		if item(r, id).Status != setup.Pass {
			t.Fatalf("items %s", show(r))
		}
	}
	if got := f.kc.get(lark.SecretRef(appA)); got != secretA {
		t.Fatalf("keychain has %q", got)
	}
	if !f.step(stepScan).Done || !f.ch.Status(appA).Online() {
		t.Fatal("the step is not done or the connection not online")
	}
	b, _ := os.ReadFile(f.state)
	if !strings.Contains(string(b), appA) || !strings.Contains(string(b), owner) || strings.Contains(string(b), secretA) {
		t.Fatalf("state file %s", b)
	}
	steps, _ := f.p.Steps(f.ctx)
	if strings.Contains(toJSON(steps), secretA) || strings.Contains(toJSON(r), secretA) {
		t.Fatal("the secret reached the page")
	}
	// A restart keeps the app and checks it again without a new scan.
	f.start()
	if r := f.check(stepScan); !passed(r) {
		t.Fatalf("after a restart: %s", show(r))
	}
	if begins, _ := f.srv.RegistrationCounts(); begins != 1 {
		t.Fatalf("%d registrations", begins)
	}
}

// The registration's failures: an expired link, a refusal on the phone, a
// Feishu account, a brand-less answer whose credentials Lark international
// refuses, and an accounts domain that does not answer. Each is shown once
// with its fix; the next check starts a new registration (a new QR code).
func TestScanFailures(t *testing.T) {
	cases := []struct {
		name  string
		setup func(s *larktest.Server)
		item  string
		code  string
	}{
		{"expired", func(s *larktest.Server) { s.Registration(1, larktest.Pending()) }, "created", CodeQRExpired},
		{"denied", func(s *larktest.Server) { s.Registration(0, larktest.Denied()) }, "created", CodeScanDenied},
		{"feishu", func(s *larktest.Server) {
			s.Registration(0, larktest.Created("cli_feishu_app", "feishu-secret", "ou_x", "feishu"))
		}, "brand", CodeWrongBrand},
		{"no brand, refused on Lark", func(s *larktest.Server) {
			s.Registration(0, larktest.Created("cli_not_on_lark", "secret-x", "", ""))
		}, "brand", CodeWrongBrand},
		{"accounts down", func(s *larktest.Server) { s.RegistrationFails(true) }, "created", CodeNetwork},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newScanFx(t)
			c.setup(f.srv)
			r := f.until(stepScan, func(r setup.Result) bool { return r.Failure() != nil })
			it := item(r, c.item)
			if it.Status != setup.Fail || it.Code != c.code || it.Fix == nil || it.Fix.Text == "" {
				t.Fatalf("%s", show(r))
			}
			if c.code == CodeScanDenied && it.Fix.Action != "existing" {
				t.Fatalf("no way to the existing app: %+v", it.Fix)
			}
			if c.code == CodeWrongBrand && (f.kc.get(lark.SecretRef("cli_feishu_app")) != "" || f.kc.get(lark.SecretRef("cli_not_on_lark")) != "") {
				t.Fatal("a refused app's secret was kept")
			}
			if f.step(stepScan).Done {
				t.Fatal("a failed scan made the step done")
			}
			f.srv.RegistrationFails(false)
			f.srv.Registration(0, larktest.Pending())
			before, _ := f.srv.RegistrationCounts()
			f.check(stepScan)
			if after, _ := f.srv.RegistrationCounts(); after != before+1 {
				t.Fatalf("the check after the failure did not start a new registration (%d → %d)", before, after)
			}
		})
	}
}

// A brand-less answer whose credentials work on Lark international is
// accepted; switching to the existing app stops the registration.
func TestScanWithoutBrandAndSwitching(t *testing.T) {
	f := newFx(t)
	f.srv.Registration(0, larktest.Created(appA, secretA, "", ""))
	r := f.until(stepScan, passed)
	if item(r, "brand").Status != setup.Pass {
		t.Fatalf("%s", show(r))
	}
	if err := f.p.Act(f.ctx, stepScan, "rescan"); err != nil {
		t.Fatal(err)
	}
	f.srv.Registration(0, larktest.Pending())
	f.check(stepScan)
	if s := f.step(stepScan); s.Done || s.Check != "我已确认，检查一下" {
		t.Fatalf("after rescan: done %v, check %q", s.Done, s.Check)
	}
	if err := f.p.Act(f.ctx, stepScan, "existing"); err != nil {
		t.Fatal(err)
	}
	steps, _ := f.p.Steps(f.ctx)
	if got := ids(steps); strings.Join(got, ",") != "lm-app,lm-cred,lm-event,lm-pub,lm-code,menu" {
		t.Fatalf("existing-app steps %v", got)
	}
	if err := f.p.Act(f.ctx, stepApp, "scan"); err != nil {
		t.Fatal(err)
	}
	steps, _ = f.p.Steps(f.ctx)
	if got := ids(steps); strings.Join(got, ",") != "lk-scan,lk-pub,lk-code,menu" {
		t.Fatalf("scan steps %v", got)
	}
}

// Guard test, in a child process: the SDK's registration prints
// "tenant brand: lark" to standard output while it polls; the background
// hides it.
func TestRegistrationStdoutLineHidden(t *testing.T) {
	if os.Getenv("AGENTRELAY_LARKSETUP_CHILD") == "1" {
		f := newFx(t)
		f.srv.Registration(0, larktest.Created(appA, secretA, owner, "lark"))
		println := func(s string) { os.Stdout.WriteString(s + "\n") }
		println("kept: before")
		f.until(stepScan, passed)
		println("kept: after")
		lark.FlushStdout()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRegistrationStdoutLineHidden$", "-test.count=1")
	cmd.Env = append(os.Environ(), "AGENTRELAY_LARKSETUP_CHILD=1")
	done := make(chan struct{})
	var out []byte
	var err error
	go func() {
		out, err = cmd.CombinedOutput()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(90 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("child timed out")
	}
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "tenant brand") || !strings.Contains(string(out), "kept: after") {
		t.Fatalf("child output:\n%s", out)
	}
}
