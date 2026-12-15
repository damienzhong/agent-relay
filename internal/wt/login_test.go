package wt

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// idp is an Okta-like identity provider on its own host: /authorize asks
// for the user name, then (a new page) for the password with 「Remember
// me」, and sends the browser back to the site with a token.
type idp struct {
	srv       *httptest.Server
	mu        sync.Mutex
	passwords int  // password pages submitted
	remember  bool // the last submit had 「Remember me」 ticked
}

func newIDP(t *testing.T, user, password string) *idp {
	t.Helper()
	d := &idp{}
	mux := http.NewServeMux()
	page := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<html><head><title>Sign In</title></head><body>%s</body></html>`, body)
	}
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		page(w, `<form method="post" action="/identify"><input type="hidden" name="back" value="`+r.URL.Query().Get("back")+`">
			<label>Username <input type="text" name="identifier" autocomplete="username"></label><button type="submit">Next</button></form>`)
	})
	mux.HandleFunc("/identify", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		page(w, `<form method="post" action="/verify"><input type="hidden" name="back" value="`+r.Form.Get("back")+`">
			<input type="hidden" name="identifier" value="`+r.Form.Get("identifier")+`">
			<label>Password <input type="password" name="credentials.passcode"></label>
			<label><input type="checkbox" name="remember"> Remember me</label><input type="submit" value="Verify"></form>`)
	})
	mux.HandleFunc("/verify", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		d.mu.Lock()
		d.passwords++
		d.remember = r.Form.Get("remember") == "on"
		d.mu.Unlock()
		if r.Form.Get("identifier") != user || r.Form.Get("credentials.passcode") != password {
			page(w, `<form method="post" action="/verify"><div role="alert">Unable to sign in</div>
				<input type="hidden" name="back" value="`+r.Form.Get("back")+`"><input type="hidden" name="identifier" value="`+r.Form.Get("identifier")+`">
				<input type="password" name="credentials.passcode"><input type="submit" value="Verify"></form>`)
			return
		}
		http.Redirect(w, r, r.Form.Get("back")+"/cb?token=ok", http.StatusFound)
	})
	d.srv = httptest.NewServer(mux)
	t.Cleanup(d.srv.Close)
	return d
}

func (d *idp) counts() (int, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.passwords, d.remember
}

// ssoSite is a site whose login page (its own /login) only has a 「Sign in
// with Okta」 link to the identity provider; /cb takes the token.
func ssoSite(t *testing.T, d *idp) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("session"); err != nil || c.Value != "good" {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><head><title>调度中心</title></head><body><p>任务 12 个</p></body></html>`))
	})
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><body><h1>调度中心</h1><a href="` + d.srv.URL + `/authorize?back=` + srv.URL + `">Sign in with Okta</a></body></html>`))
	})
	mux.HandleFunc("/cb", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") == "ok" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "good", Path: "/"})
		}
		http.Redirect(w, r, "/", http.StatusFound)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// formSite logs in with a user name and password form on its own /login;
// its login is a session cookie (no Expires), which /logout deletes.
func formSite(t *testing.T, user, password string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "s", Value: "", Path: "/", MaxAge: -1})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><body><p>已退出</p></body></html>`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("s"); err != nil || c.Value != "1" {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><body><p>配置 30 项</p></body></html>`))
	})
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			r.ParseForm()
			if r.Form.Get("username") == user && r.Form.Get("password") == password {
				http.SetCookie(w, &http.Cookie{Name: "s", Value: "1", Path: "/"})
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><body><form method="post"><input name="username" placeholder="LDAP 账号"><input type="password" name="password">
			<button>登录</button></form></body></html>`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func needChrome(t *testing.T) {
	t.Helper()
	if testing.Short() || FindChrome(os.Getenv("HOME")) == "" {
		t.Skip("needs Google Chrome")
	}
	settle, fieldWait = 300*time.Millisecond, 3*time.Second
}

// An Okta-like login: the SSO button on the site, the user name, then the
// password with 「Remember me」 ticked; the read goes through. A wrong
// password is submitted once and the owner hears of the lost login once.
func TestAutomaticLogin(t *testing.T) {
	needChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	d := newIDP(t, "me@corp", "right")
	site := ssoSite(t, d)
	s, _, _ := newService(t)
	var notes []string
	var mu sync.Mutex
	s.cfg.Notify = func(_ context.Context, text string) { mu.Lock(); notes = append(notes, text); mu.Unlock() }
	act(t, s, map[string]string{"op": "save_account", "id": "okta", "name": "Okta", "kind": LoginOkta, "username": "me@corp", "password": "right"})
	act(t, s, map[string]string{"op": "save_site", "id": "jobs", "name": "调度中心", "url": site.URL, "env": EnvNonProd, "account": "okta"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if r := s.Do(ctx, Request{Cmd: "text", Site: "jobs"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "任务 12 个") {
		t.Fatalf("after the automatic login: %+v", r)
	}
	if n, remember := d.counts(); n != 1 || !remember {
		t.Fatalf("password pages %d, remember %v", n, remember)
	}
	if v := s.View(ctx); v.Sites[0].Login == nil || v.Sites[0].Login.State != "ok" {
		t.Fatalf("login state %+v", v.Sites[0].Login)
	}

	// The password changed: a new profile has no login, and the wrong one
	// is tried once.
	s2, _, _ := newService(t)
	s2.cfg.Notify = s.cfg.Notify
	act(t, s2, map[string]string{"op": "save_account", "id": "okta", "name": "Okta", "kind": LoginOkta, "username": "me@corp", "password": "old"})
	act(t, s2, map[string]string{"op": "save_site", "id": "jobs", "name": "调度中心", "url": site.URL, "env": EnvNonProd, "account": "okta"})
	act(t, s2, map[string]string{"op": "enable", "value": "1"})
	before, _ := d.counts()
	r := s2.Do(ctx, Request{Cmd: "text", Site: "jobs"}, Caller{})
	if r.Code != ExitLogin || !strings.Contains(r.Text, "密码可能不对") || !strings.Contains(r.Text, "Unable to sign in") || r.File == "" {
		t.Fatalf("wrong password: %+v", r)
	}
	if n, _ := d.counts(); n != before+1 {
		t.Fatalf("the wrong password was submitted %d times", n-before)
	}
	if r := s2.Do(ctx, Request{Cmd: "text", Site: "jobs"}, Caller{}); r.Code != ExitLogin || !strings.Contains(r.Text, "密码可能不对") {
		t.Fatalf("again: %+v", r)
	}
	if n, _ := d.counts(); n != before+1 {
		t.Fatalf("the wrong password was tried again (%d)", n-before)
	}
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 1 || !strings.Contains(notes[0], "调度中心") {
		t.Fatalf("notices %q", notes)
	}
	if line := s2.StatusLine(); !strings.Contains(line, "jobs 要登录") {
		t.Fatalf("status line %q", line)
	}
}

// A user name and password form on the site itself (LDAP); a manual
// account is not logged in by itself and the reply has the login page's
// screenshot.
func TestFormLoginAndManual(t *testing.T) {
	needChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	site := formSite(t, "zhang", "pw")
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "ldap", "name": "LDAP", "kind": LoginForm, "username": "zhang", "password": "pw"})
	act(t, s, map[string]string{"op": "save_account", "id": "me", "name": "自己登录", "kind": LoginManual})
	act(t, s, map[string]string{"op": "save_site", "id": "apollo", "name": "配置中心", "url": site.URL, "env": EnvNonProd, "account": "me"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	r := s.Do(ctx, Request{Cmd: "text", Site: "apollo"}, Caller{})
	if fi, err := os.Stat(r.File); r.Code != ExitLogin || err != nil || fi.Size() < 500 || !strings.Contains(r.Text, "登录页的截图") {
		t.Fatalf("manual: %+v %v", r, err)
	}
	act(t, s, map[string]string{"op": "save_site", "old_id": "apollo", "id": "apollo", "name": "配置中心", "url": site.URL, "env": EnvNonProd, "account": "ldap"})
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "apollo", Path: "/"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "配置 30 项") {
		t.Fatalf("form login through fetch: %+v", r)
	}
}
