package wt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// windowTest is needChrome for the owner's login window: its Chrome runs
// headless (no window on the screen of whoever runs the tests) and is
// looked at often.
func windowTest(t *testing.T) {
	t.Helper()
	needChrome(t)
	testNoWindow, watchEvery = true, 300*time.Millisecond
	t.Cleanup(func() { testNoWindow, watchEvery = false, 2*time.Second })
}

// ownerTab runs js in the login window's tab, as the owner's typing.
func ownerTab(t *testing.T, s *Service, js string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.br.mu.Lock()
	c := s.br.conn
	s.br.mu.Unlock()
	if c == nil {
		t.Fatal("no login window")
	}
	var r struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
		} `json:"targetInfos"`
	}
	if err := c.call(ctx, "", "Target.getTargets", nil, &r); err != nil {
		t.Fatal(err)
	}
	for _, ti := range r.TargetInfos {
		if ti.Type != "page" {
			continue
		}
		var a struct {
			SessionID string `json:"sessionId"`
		}
		if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": ti.TargetID, "flatten": true}, &a); err != nil {
			t.Fatal(err)
		}
		if err := c.call(ctx, a.SessionID, "Runtime.evaluate", map[string]any{"expression": js}, nil); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("no tab in the login window")
}

func waitUntil(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for !cond() {
		if time.Now().After(end) {
			t.Fatalf("%s: not within %s", what, d)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func headed(s *Service) bool { _, h := s.br.Running(); return h }

// keptLoginSite is formSite with a login cookie that outlives the browser
// (the window's Chrome stops once the owner logged in).
func keptLoginSite(t *testing.T, user, password string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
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
				http.SetCookie(w, &http.Cookie{Name: "s", Value: "1", Path: "/", Expires: time.Now().Add(time.Hour)})
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><body><form method="post"><input name="username"><input type="password" name="password"><button>登录</button></form></body></html>`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// The login window closes by itself once the owner logged in (back on the
// site, no password box), and the site's login then shows as fine; it is
// not closed while the owner is still on the login page.
func TestLoginWindowClosesOnceLoggedIn(t *testing.T) {
	windowTest(t)
	ctx := context.Background()
	site := keptLoginSite(t, "zhang", "pw")
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "me", "name": "自己登录", "kind": LoginManual})
	act(t, s, map[string]string{"op": "save_site", "id": "apollo", "name": "配置中心", "url": site.URL, "env": EnvNonProd, "account": "me"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if msg := act(t, s, map[string]string{"op": "login", "id": "apollo"}); !strings.Contains(msg, "自己关掉") {
		t.Fatalf("login: %q", msg)
	}
	time.Sleep(1500 * time.Millisecond) // the owner reads the login page
	if !headed(s) {
		t.Fatal("the window closed before the owner logged in")
	}
	ownerTab(t, s, `document.querySelector('[name=username]').value = 'zhang'; document.querySelector('[name=password]').value = 'pw';
		document.querySelector('form').submit()`)
	waitUntil(t, "the window closes", 10*time.Second, func() bool { return !headed(s) })
	waitUntil(t, "the site shows logged in", 60*time.Second, func() bool {
		v := s.View(ctx)
		return v.Sites[0].Login != nil && v.Sites[0].Login.State == "ok"
	})
}

// Work for the AI waits while the owner's login window is open and runs
// once it closed (no tab opened in front of the owner); after HeadedWait
// it runs in that Chrome in a background tab. The window closes HeadedFor
// after it opened, whatever ran in it, and when the owner closed its tab.
func TestWorkWaitsForTheLoginWindow(t *testing.T) {
	windowTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><body><p>任务 12 个</p></body></html>`))
	}))
	t.Cleanup(page.Close)
	login := formSite(t, "zhang", "pw")
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "me", "name": "自己登录", "kind": LoginManual})
	act(t, s, map[string]string{"op": "save_site", "id": "jobs", "name": "调度中心", "url": page.URL, "env": EnvNonProd})
	act(t, s, map[string]string{"op": "save_site", "id": "apollo", "name": "配置中心", "url": login.URL, "env": EnvNonProd, "account": "me"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})

	act(t, s, map[string]string{"op": "login", "id": "apollo"})
	done := make(chan Reply, 1)
	go func() { done <- s.Do(ctx, Request{Cmd: "text", Site: "jobs"}, Caller{}) }()
	select {
	case r := <-done:
		t.Fatalf("ran while the owner's window was open: %+v", r)
	case <-time.After(1500 * time.Millisecond):
	}
	act(t, s, map[string]string{"op": "login_done"})
	select {
	case r := <-done:
		if r.Code != ExitOK || !strings.Contains(r.Text, "任务 12 个") {
			t.Fatalf("after the window closed: %+v", r)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("did not run after the window closed")
	}

	// The owner takes long: after HeadedWait the work runs in the window's
	// Chrome; the window stays.
	s.br.HeadedWait, s.br.HeadedFor = 500*time.Millisecond, 4*time.Second
	act(t, s, map[string]string{"op": "login", "id": "apollo"})
	if r := s.Do(ctx, Request{Cmd: "text", Site: "jobs"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "任务 12 个") {
		t.Fatalf("in the window's Chrome: %+v", r)
	}
	if !headed(s) {
		t.Fatal("the work closed the owner's window")
	}
	// HeadedFor after it opened, used or not.
	s.Do(ctx, Request{Cmd: "text", Site: "jobs"}, Caller{})
	waitUntil(t, "the window closes after HeadedFor", 10*time.Second, func() bool { return !headed(s) })

	// The owner closes the window's tab.
	s.br.HeadedFor = 10 * time.Minute
	act(t, s, map[string]string{"op": "login", "id": "apollo"})
	ownerTab(t, s, `window.close()`)
	s.br.mu.Lock()
	c := s.br.conn
	s.br.mu.Unlock()
	var r struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
		} `json:"targetInfos"`
	}
	if err := c.call(ctx, "", "Target.getTargets", nil, &r); err == nil {
		for _, ti := range r.TargetInfos {
			if ti.Type == "page" {
				c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": ti.TargetID}, nil)
			}
		}
	}
	waitUntil(t, "the window ends when its tab is closed", 10*time.Second, func() bool { return !headed(s) })
}
