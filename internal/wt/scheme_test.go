package wt

import "testing"

// An address typed without https:// is taken as one: the owner types
// zsl.okta.com, not https://zsl.okta.com/.
func TestAddressWithoutScheme(t *testing.T) {
	a, err := Account{ID: "okta", Name: "公司 Okta", Kind: LoginKinds[0], LoginURL: "zsl.okta.com"}.Normalize()
	if err != nil || a.LoginURL != "https://zsl.okta.com" {
		t.Fatalf("login url %q %v", a.LoginURL, err)
	}
	for in, want := range map[string]string{
		"zsl.okta.com":                "https://zsl.okta.com",
		"grafana.example.com/d/x":     "https://grafana.example.com/d/x",
		"localhost:3000":              "http://localhost:3000",
		"127.0.0.1:8080/app":          "http://127.0.0.1:8080/app",
		"http://intranet.example.com": "http://intranet.example.com",
	} {
		s, err := Site{ID: "s", URL: in, Env: EnvNonProd}.Normalize()
		if err != nil || s.URL != want {
			t.Errorf("%q: %q %v", in, s.URL, err)
		}
	}
	if _, err := (Site{ID: "s", URL: "not a url", Env: EnvNonProd}).Normalize(); err == nil {
		t.Error("a space is not a url")
	}
}

// The 代号 is made to fit rather than refused: case, spaces, underscores;
// left empty or all Chinese, it comes from the name, the login kind or
// the site's host.
func TestIDIsMadeToFit(t *testing.T) {
	for _, c := range []struct{ id, name, kind, want string }{
		{"ZSL Okta", "x", LoginKinds[0], "zsl-okta"},
		{"logs_QA", "x", LoginKinds[0], "logs-qa"},
		{"", "zsl okta", LoginKinds[0], "zsl-okta"},
		{"", "公司 Okta", LoginKinds[0], "okta"},
		{"", "公司账号", LoginKinds[0], LoginKinds[0]},
	} {
		a, err := Account{ID: c.id, Name: c.name, Kind: c.kind}.Normalize()
		if err != nil || a.ID != c.want {
			t.Errorf("%+v: %q %v", c, a.ID, err)
		}
	}
	s, err := Site{Name: "日志", URL: "grafana.example.com", Env: EnvNonProd}.Normalize()
	if err != nil || s.ID != "grafana" {
		t.Errorf("site id %q %v", s.ID, err)
	}
	s, err = Site{ID: "Logs QA!", URL: "https://x.example.com", Env: EnvNonProd}.Normalize()
	if err != nil || s.ID != "logs-qa" {
		t.Errorf("site id %q %v", s.ID, err)
	}
}

// The dedicated Chrome never wakes Google's updater: started by
// AgentRelay, the updater would be AgentRelay's in macOS's eyes and be
// stopped changing Google Chrome.app, with a notice to the owner.
func TestChromeLeavesTheUpdaterAlone(t *testing.T) {
	b := &Browser{Dir: t.TempDir()}
	for _, headed := range []bool{false, true} {
		found := false
		for _, a := range b.args(headed) {
			found = found || a == "--disable-updater-scheduler"
		}
		if !found {
			t.Errorf("headed=%v: Chrome starts without --disable-updater-scheduler", headed)
		}
	}
}
