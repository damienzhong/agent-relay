package wt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

// The owner is on the identity provider's second step (another host) in
// the login window when work runs in that Chrome after HeadedWait: the
// work's background tab, on the site and off its login page, is not the
// owner logging in, and the window stays open. Nor does the owner's own
// tab on the site for a moment before its script goes on to the login
// page (zadig's page does that): the window closes once the owner's tab
// stays on the site, logged in.
func TestWorkTabDoesNotCloseTheLoginWindow(t *testing.T) {
	windowTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><head><title>osl - 登录</title></head><body><h2>通过安全密钥或生物特征识别身份验证器进行验证</h2></body></html>`))
	}))
	t.Cleanup(idp.Close)
	var mu sync.Mutex
	first := true
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/signin":
			w.Write([]byte(`<html><body><a href="` + idp.URL + `/authorize">使用 Okta 登录</a></body></html>`))
		case "/cb":
			http.SetCookie(w, &http.Cookie{Name: "s", Value: "1", Path: "/"})
			http.Redirect(w, r, "/", http.StatusFound)
		default:
			mu.Lock()
			once := first
			first = false
			mu.Unlock()
			if once {
				// zadig: the page loads, then its script goes to the login page.
				w.Write([]byte(`<html><body><div id="app"></div><script>setTimeout(() => location.href = '/signin', 150)</script></body></html>`))
				return
			}
			w.Write([]byte(`<html><body><p>项目 3 个</p></body></html>`))
		}
	}))
	t.Cleanup(site.Close)
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "me", "name": "自己登录", "kind": LoginManual})
	act(t, s, map[string]string{"op": "save_site", "id": "zadig", "name": "Zadig", "url": site.URL, "env": EnvNonProd, "account": "me"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	s.br.HeadedWait = 500 * time.Millisecond
	act(t, s, map[string]string{"op": "login", "id": "zadig"})
	time.Sleep(1500 * time.Millisecond)
	if !headed(s) {
		t.Fatal("the window closed while the owner's tab went on to the login page")
	}
	ownerTab(t, s, `location.href = '`+idp.URL+`/authorize'`) // the owner reached the second step
	time.Sleep(time.Second)
	settle = 2 * time.Second // the work's tab stays on the site a while
	if r := s.Do(ctx, Request{Cmd: "text", Site: "zadig"}, Caller{}); !strings.Contains(r.Text, "项目 3 个") {
		t.Fatalf("work: %+v", r)
	}
	settle = 300 * time.Millisecond
	time.Sleep(2 * time.Second) // a check the window's close would start runs, then lets it go
	if !headed(s) {
		t.Fatal("the work's tab closed the owner's login window")
	}
	// The owner finishes: back on the site, logged in.
	ownerTab(t, s, `location.href = '`+site.URL+`/cb'`)
	waitUntil(t, "the window closes once the owner is back on the site", 15*time.Second, func() bool { return !headed(s) })
}

// While the owner logs in by hand in the login window, work that finds the
// login gone does not log in by itself next to it (another sign-in under
// the owner's hands); it says why, and the window stays.
func TestNoAutomaticLoginWhileTheWindowIsOpen(t *testing.T) {
	windowTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	site := formSite(t, "zhang", "pw")
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "ldap", "name": "LDAP", "kind": LoginForm, "username": "zhang", "password": "pw"})
	act(t, s, map[string]string{"op": "save_site", "id": "apollo", "name": "配置中心", "url": site.URL, "env": EnvNonProd, "account": "ldap"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	s.br.HeadedWait = 500 * time.Millisecond
	act(t, s, map[string]string{"op": "login", "id": "apollo"})
	r := s.Do(ctx, Request{Cmd: "text", Site: "apollo"}, Caller{})
	if r.Code != ExitLogin || !strings.Contains(r.Text, "登录窗口开着") {
		t.Fatalf("while the window is open: %+v", r)
	}
	if !headed(s) {
		t.Fatal("the window closed")
	}
	act(t, s, map[string]string{"op": "login_done"})
	waitUntil(t, "the window closes", 10*time.Second, func() bool { return !headed(s) })
	if r := s.Do(ctx, Request{Cmd: "text", Site: "apollo"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "配置 30 项") {
		t.Fatalf("after the window: %+v", r)
	}
}

// One login in the window holds for the account's other sites too: once
// the window closes, they are checked again and show logged in.
func TestLoginOnceChecksTheAccountsSites(t *testing.T) {
	windowTest(t)
	ctx := context.Background()
	site := keptLoginSite(t, "zhang", "pw")
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "me", "name": "自己登录", "kind": LoginManual})
	act(t, s, map[string]string{"op": "save_site", "id": "apollo", "name": "配置中心", "url": site.URL, "env": EnvNonProd, "account": "me"})
	act(t, s, map[string]string{"op": "save_site", "id": "apollo2", "name": "配置中心二", "url": site.URL, "check": "/?b=1", "env": EnvNonProd, "account": "me"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	act(t, s, map[string]string{"op": "check", "id": "apollo2"})
	if l := s.View(ctx).Sites[1].Login; l.State != "login" || l.Short != "登录过期了" {
		t.Fatalf("before: %+v", l)
	}
	act(t, s, map[string]string{"op": "login", "id": "apollo"})
	time.Sleep(1500 * time.Millisecond)
	ownerTab(t, s, `document.querySelector('[name=username]').value = 'zhang'; document.querySelector('[name=password]').value = 'pw';
		document.querySelector('form').submit()`)
	waitUntil(t, "the other site shows logged in", 60*time.Second, func() bool {
		l := s.View(ctx).Sites[1].Login
		return l != nil && l.State == "ok"
	})
}

func TestShortLoginText(t *testing.T) {
	for text, want := range map[string]string{
		"自动重新登录没成功（提交密码以后，登录服务要用安全密钥或 Touch ID 验证（停在了 …），自动登录做不了这一步）": "要你用 Touch ID 或安全密钥验证一次",
		"需要登录（跳到了登录页 /login）": "登录过期了",
		"自动重新登录没成功（电脑上的登录窗口开着，等你在里面登录好，这时不自动登录）":       "等你在登录窗口里登录好",
		"自动重新登录没成功（提交密码以后又回到了要输入密码的页面（…）。密码可能不对，没有再试）": "密码可能不对，改好账号的密码",
	} {
		if got := short(Check{State: "login", Text: text}); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	if got := short(Check{State: "unreachable"}); got != "访问不到（多半是没连 VPN）" {
		t.Errorf("unreachable: %q", got)
	}
}
