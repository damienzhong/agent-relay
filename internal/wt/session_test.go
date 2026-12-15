package wt

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A site that keeps its login in a session cookie (no Expires, as
// formSite) stays logged in when the dedicated Chrome starts again: after
// the login window closed, after headless Chrome stopped for being idle,
// and after AgentRelay started again. Once the site logged the owner out
// (deleted the cookie), the next Chrome does not bring the cookie back.
func TestSessionCookiesOutliveChrome(t *testing.T) {
	windowTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	site := formSite(t, "zhang", "pw")
	root := t.TempDir()
	s, _, _ := newServiceAt(t, root)
	setup := func(s *Service) {
		act(t, s, map[string]string{"op": "save_account", "id": "me", "name": "自己登录", "kind": LoginManual})
		act(t, s, map[string]string{"op": "save_site", "id": "apollo", "name": "配置中心", "url": site.URL, "env": EnvNonProd, "account": "me"})
		act(t, s, map[string]string{"op": "enable", "value": "1"})
	}
	setup(s)
	read := func(s *Service, what string, code int) {
		t.Helper()
		r := s.Do(ctx, Request{Cmd: "text", Site: "apollo"}, Caller{})
		if r.Code != code || (code == ExitOK && !strings.Contains(r.Text, "配置 30 项")) {
			t.Fatalf("%s: %+v", what, r)
		}
	}

	act(t, s, map[string]string{"op": "login", "id": "apollo"})
	time.Sleep(1500 * time.Millisecond) // the login page loads
	ownerTab(t, s, `document.querySelector('[name=username]').value = 'zhang'; document.querySelector('[name=password]').value = 'pw';
		document.querySelector('form').submit()`)
	waitUntil(t, "the window closes", 10*time.Second, func() bool { return !headed(s) })
	waitUntil(t, "the site shows logged in", 60*time.Second, func() bool {
		v := s.View(ctx)
		return v.Sites[0].Login != nil && v.Sites[0].Login.State != ""
	})
	if l := s.View(ctx).Sites[0].Login; l.State != "ok" {
		t.Fatalf("after the login window closed: %+v", l)
	}
	read(s, "after the login window closed", ExitOK)

	s.br.mu.Lock()
	s.br.IdleAfter = 1500 * time.Millisecond
	s.br.mu.Unlock()
	read(s, "with a short idle time", ExitOK)
	waitUntil(t, "idle Chrome stops", 10*time.Second, func() bool { r, _ := s.br.Running(); return !r })
	read(s, "after headless Chrome stopped for being idle", ExitOK)

	s.Close()
	s2, _, _ := newServiceAt(t, root)
	read(s2, "after AgentRelay started again", ExitOK)

	if r := s2.Do(ctx, Request{Cmd: "text", Site: "apollo", Path: "/logout"}, Caller{}); !strings.Contains(r.Text, "已退出") {
		t.Fatalf("logout: %+v", r)
	}
	s2.Close()
	s3, _, _ := newServiceAt(t, root)
	read(s3, "after the site logged out", ExitLogin)
}

// The session cookies come back as they were: for one host (with its
// port) or a domain, Secure, HttpOnly, SameSite, a __Host- one; cookies
// with an expiry are left to Chrome and not in the file, which only the
// owner can read.
func TestSessionCookiesComeBackAsTheyWere(t *testing.T) {
	needChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	b := &Browser{Bin: FindChrome(os.Getenv("HOME")), Dir: filepath.Join(t.TempDir(), "wt-chrome")}
	t.Cleanup(b.Close)
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.start(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	set := []map[string]any{
		{"name": "host", "value": "a", "url": "http://127.0.0.1:8123/app", "httpOnly": true},
		{"name": "dom", "value": "b", "domain": ".corp.example", "path": "/", "secure": true, "sameSite": "None"},
		{"name": "__Host-sid", "value": "c", "url": "https://okta.corp.example/", "secure": true, "path": "/", "sameSite": "Strict"},
		{"name": "lax", "value": "d", "url": "https://zadig.corp.example/", "sameSite": "Lax"},
		{"name": "kept", "value": "e", "url": "https://zadig.corp.example/", "expires": float64(time.Now().Add(time.Hour).Unix())},
	}
	if err := b.conn.call(ctx, "", "Storage.setCookies", map[string]any{"cookies": set}, nil); err != nil {
		t.Fatal(err)
	}
	all := func() map[string]map[string]any {
		var r struct {
			Cookies []map[string]any `json:"cookies"`
		}
		if err := b.conn.call(ctx, "", "Storage.getCookies", nil, &r); err != nil {
			t.Fatal(err)
		}
		out := map[string]map[string]any{}
		for _, c := range r.Cookies {
			if c["session"] == true {
				out[c["name"].(string)] = c
			}
		}
		return out
	}
	before := all()
	if len(before) != 4 {
		t.Fatalf("session cookies set: %v", before)
	}
	b.stop()
	raw, err := os.ReadFile(filepath.Join(b.Dir, sessionFile))
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(b.Dir, sessionFile)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if strings.Contains(string(raw), `"kept"`) {
		t.Fatalf("a cookie with an expiry is in the file: %s", raw)
	}
	b.savedSession = nil
	if err := b.start(ctx, false, ""); err != nil {
		t.Fatal(err)
	}
	after := all()
	for name, c := range before {
		got, ok := after[name]
		if !ok {
			t.Fatalf("%s did not come back: %v", name, after)
		}
		for _, k := range []string{"value", "domain", "path", "secure", "httpOnly", "sameSite", "sourceScheme", "sourcePort", "priority"} {
			if got[k] != c[k] {
				t.Errorf("%s.%s: %v, was %v", name, k, got[k], c[k])
			}
		}
	}
	if len(after) != len(before) {
		t.Fatalf("after %v", after)
	}
}
