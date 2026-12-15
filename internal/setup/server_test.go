package setup

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServerListensOnLoopbackOnly(t *testing.T) {
	p := newPage(t, newFixture(t))
	if !strings.HasPrefix(p.srv.Addr(), "127.0.0.1:") || strings.HasSuffix(p.srv.Addr(), ":0") {
		t.Fatalf("address %s", p.srv.Addr())
	}
}

// Another Host (DNS rebinding, localhost, a LAN name) is refused even with
// a valid session.
func TestOtherHostRefused(t *testing.T) {
	p := newPage(t, newFixture(t))
	p.open()
	port := strings.TrimPrefix(p.srv.Addr(), "127.0.0.1:")
	for _, h := range []string{"localhost:" + port, "evil.example:" + port, "127.0.0.1", "[::1]:" + port, "evil.example"} {
		for _, path := range []string{"/setup", "/api/state"} {
			resp, _ := p.do(http.MethodGet, path, nil, withHost(h))
			if resp.StatusCode != http.StatusMisdirectedRequest {
				t.Errorf("GET %s with Host %s: %d", path, h, resp.StatusCode)
			}
		}
		resp, _ := p.do(http.MethodPost, "/api/action", ActionRequest{Action: "ack", Step: stepWelcome}, withHost(h))
		if resp.StatusCode != http.StatusMisdirectedRequest {
			t.Errorf("POST with Host %s: %d", h, resp.StatusCode)
		}
	}
	if p.f.svc.acked(stepWelcome) {
		t.Fatal("a refused write changed the state")
	}
}

func TestTicketIsOneTimeAndShortLived(t *testing.T) {
	f := newFixture(t)
	p := newPage(t, f)
	ticket := p.ticket()
	resp, _ := p.do(http.MethodPost, "/api/session", map[string]string{"ticket": ticket})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first use: %d", resp.StatusCode)
	}
	var c *http.Cookie
	for _, k := range resp.Cookies() {
		if k.Name == SessionCookie {
			c = k
		}
	}
	if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Value == ticket {
		t.Fatalf("session cookie %+v", c)
	}
	if !strings.Contains(resp.Header.Get("Set-Cookie"), "SameSite=Strict") || !strings.Contains(resp.Header.Get("Set-Cookie"), "HttpOnly") {
		t.Fatalf("Set-Cookie %q", resp.Header.Get("Set-Cookie"))
	}
	if resp, _ := p.do(http.MethodPost, "/api/session", map[string]string{"ticket": ticket}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed ticket: %d", resp.StatusCode)
	}
	late := p.ticket()
	f.clock.Advance(DefaultTicketTTL)
	if resp, _ := p.do(http.MethodPost, "/api/session", map[string]string{"ticket": late}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired ticket: %d", resp.StatusCode)
	}
	if resp, _ := p.do(http.MethodPost, "/api/session", map[string]string{"ticket": "made-up"}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown ticket: %d", resp.StatusCode)
	}
	// A cross-site exchange is refused before the ticket is used, so the
	// owner's own page can still use it.
	good := p.ticket()
	if resp, _ := p.do(http.MethodPost, "/api/session", map[string]string{"ticket": good}, withOrigin("http://evil.example")); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site exchange: %d", resp.StatusCode)
	}
	if resp, _ := p.do(http.MethodPost, "/api/session", map[string]string{"ticket": good}); resp.StatusCode != http.StatusOK {
		t.Fatalf("own exchange after a refused one: %d", resp.StatusCode)
	}
}

func TestExpiredSessionRefused(t *testing.T) {
	f := newFixture(t)
	p := newPage(t, f)
	if resp, _ := p.do(http.MethodGet, "/api/state", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no session: %d", resp.StatusCode)
	}
	p.open()
	p.state()
	f.clock.Advance(DefaultSessionIdle)
	if resp, _ := p.do(http.MethodGet, "/api/state", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("idle session: %d", resp.StatusCode)
	}
	p.open()
	for i := 0; i < 11; i++ {
		f.clock.Advance(DefaultSessionMax / 12)
		p.state() // in use: the idle timer slides
	}
	f.clock.Advance(DefaultSessionMax / 12)
	if resp, _ := p.do(http.MethodGet, "/api/state", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session past its lifetime: %d", resp.StatusCode)
	}
	if resp, _ := p.do(http.MethodPost, "/api/action", ActionRequest{Action: "ack", Step: stepWelcome}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("write with an expired session: %d", resp.StatusCode)
	}
}

// Writes are accepted only from the page itself: Origin, a same-origin
// fetch, JSON and the session's token. Nothing allows other origins.
func TestCrossSiteWritesRefused(t *testing.T) {
	f := newFixture(t)
	p := newPage(t, f)
	p.open()
	port := strings.TrimPrefix(p.srv.Addr(), "127.0.0.1:")
	ack := ActionRequest{Action: "ack", Step: stepWelcome}
	for name, opt := range map[string]reqOpt{
		"other origin":     withOrigin("http://evil.example"),
		"localhost origin": withOrigin("http://localhost:" + port),
		"null origin":      withOrigin("null"),
		"no origin":        withOrigin(""),
		"cross-site fetch": withFetchSite("cross-site"),
		"same-site fetch":  withFetchSite("same-site"),
		"no token":         withCSRF(""),
		"wrong token":      withCSRF("forged"),
		"form post":        withType("application/x-www-form-urlencoded"),
		"text post":        withType("text/plain"),
		"another session":  withCookie(&http.Cookie{Name: SessionCookie, Value: "forged"}),
	} {
		resp, _ := p.do(http.MethodPost, "/api/action", ack, opt)
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
		if resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: CORS header %q", name, resp.Header.Get("Access-Control-Allow-Origin"))
		}
	}
	if f.svc.acked(stepWelcome) {
		t.Fatal("a refused write changed the state")
	}
	resp, _ := p.do(http.MethodOptions, "/api/action", nil, withOrigin("http://evil.example"))
	if resp.StatusCode == http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "" || resp.Header.Get("Access-Control-Allow-Methods") != "" {
		t.Fatalf("preflight: %d %v", resp.StatusCode, resp.Header)
	}
	if e := p.action(ack); e != "" || !f.svc.acked(stepWelcome) {
		t.Fatalf("the page's own write: %q", e)
	}
}

// Tickets, sessions and tokens never reach the log.
func TestLogsCarryNoTicketOrSession(t *testing.T) {
	f := newFixture(t)
	p := newPage(t, f)
	unused := p.ticket()
	p.open()
	p.state()
	p.do(http.MethodPost, "/api/session", map[string]string{"ticket": unused}, withOrigin("http://evil.example"))
	p.do(http.MethodPost, "/api/action", ActionRequest{Action: "ack", Step: stepWelcome}, withCSRF("forged"))
	p.do(http.MethodGet, "/api/state", nil, withHost("evil.example"))
	p.action(ActionRequest{Action: "ack", Step: stepWelcome})
	logs := f.logs.text()
	if !strings.Contains(logs, "refused") {
		t.Fatalf("expected refusals in the log: %s", logs)
	}
	for name, secret := range map[string]string{"ticket": unused, "session": p.cookie.Value, "csrf": p.csrf} {
		if strings.Contains(logs, secret) {
			t.Fatalf("the log has the %s", name)
		}
	}
}

// A credential goes in by POST and comes back only as its last 4
// characters: not in the page state, the setup state file, the provider's
// input or the log.
func TestCredentialsComeBackOnlyAsLast4(t *testing.T) {
	f := newFixture(t)
	p := newPage(t, f)
	p.open()
	const secret = "sk-synthetic-SECRET-9f3a"
	p.action(ActionRequest{Action: "ack", Step: stepWelcome})
	p.action(ActionRequest{Action: "choose", Step: stepIM, Value: "lark"})
	resp, b := p.do(http.MethodPost, "/api/credentials", map[string]any{"step": "lark/cred",
		"values": map[string]string{"app_id": "app_synthetic", "app_secret": secret}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("credentials: %d %s", resp.StatusCode, b)
	}
	_, state := p.state()
	if strings.Contains(string(b), secret) || strings.Contains(string(state), secret) {
		t.Fatal("the secret came back to the page")
	}
	if !strings.Contains(string(state), "••••9f3a") {
		t.Fatalf("the page should show the last 4 characters: %s", state)
	}
	if strings.Contains(string(state), "sk-synthetic") {
		t.Fatal("more than the last 4 characters came back")
	}
	if got := f.secrets.get("agentrelay.lark", "app_secret"); got != secret {
		t.Fatalf("keychain has %q", got)
	}
	_, _, submitted := f.ch.state()
	if submitted["app_secret"] != "••••9f3a" || submitted["app_id"] != "app_synthetic" {
		t.Fatalf("the provider got %+v", submitted)
	}
	raw, err := os.ReadFile(filepath.Join(f.data, stateFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("the setup state file has the secret")
	}
	if strings.Contains(f.logs.text(), secret) {
		t.Fatal("the log has the secret")
	}
	if resp, _ := p.do(http.MethodGet, "/api/credentials", nil); resp.StatusCode == http.StatusOK {
		t.Fatal("credentials must only be accepted by POST")
	}
}

func TestPageIsEmbeddedWithStrictHeaders(t *testing.T) {
	p := newPage(t, newFixture(t))
	resp, b := p.do(http.MethodGet, "/setup", nil)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") || !strings.Contains(string(b), "/setup/app.js") {
		t.Fatalf("page: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"script-src 'self'", "frame-ancestors 'none'", "default-src 'none'"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP %q lacks %q", csp, want)
		}
	}
	if resp.Header.Get("Referrer-Policy") != "no-referrer" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("headers %v", resp.Header)
	}
	for _, asset := range []string{"/setup/app.js", "/setup/parts.js", "/setup/cfg.js", "/setup/app.css"} {
		if resp, b := p.do(http.MethodGet, asset, nil); resp.StatusCode != http.StatusOK || len(b) == 0 {
			t.Fatalf("%s: %d", asset, resp.StatusCode)
		}
	}
	// The official marks on the first screen, with types the browser
	// renders under nosniff.
	for asset, ct := range map[string]string{"/setup/icons/kiro.svg": "image/svg+xml", "/setup/icons/codex.svg": "image/svg+xml",
		"/setup/icons/claude.svg": "image/svg+xml", "/setup/icons/lark.png": "image/png", "/setup/icons/dingtalk.png": "image/png"} {
		if resp, b := p.do(http.MethodGet, asset, nil); resp.StatusCode != http.StatusOK || len(b) == 0 || resp.Header.Get("Content-Type") != ct {
			t.Fatalf("%s: %d %q", asset, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	for _, bad := range []string{"/setup/../server.go", "/setup/web/app.js", "/etc/passwd"} {
		if resp, _ := p.do(http.MethodGet, bad, nil); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: %d", bad, resp.StatusCode)
		}
	}
	if resp, _ := p.do(http.MethodPost, "/setup", nil); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /setup: %d", resp.StatusCode)
	}
}
