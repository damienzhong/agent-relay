package wt

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// lateIDP is an identity provider like a company's Okta (okta.bct.host):
// its page comes with the Okta logo, a link named 「Okta」 to Okta's own
// site, 「帮助」 and 「隐私政策」, and draws the account box with script a
// moment after the page loaded; the password page follows.
func lateIDP(t *testing.T, user, password string, delay time.Duration) *idp {
	t.Helper()
	d := newIDP(t, user, password)
	mux := http.NewServeMux()
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		back := r.URL.Query().Get("back")
		w.Write([]byte(`<html><head><title>BCT - 登录</title></head><body>
			<header><a href="https://www.okta.com/?internal_link=wic_login" aria-label="Okta"><img alt="Okta" src="data:,">Okta</a></header>
			<main id="widget"></main>
			<footer><a href="https://www.okta.com/help">帮助</a> <a href="https://www.okta.com/privacy-policy/">隐私政策</a></footer>
			<script>setTimeout(() => { document.getElementById('widget').innerHTML =
				'<form method="post" action="/identify"><input type="hidden" name="back" value="` + back + `">' +
				'<input type="text" name="identifier" autocomplete="username">' +
				'<label><input type="checkbox" name="rememberMe"> 记住我</label><input type="submit" value="下一步"></form>'; }, ` +
			strconv.FormatInt(delay.Milliseconds(), 10) + `);</script></body></html>`))
	})
	mux.Handle("/", d.srv.Config.Handler)
	d.srv.Config.Handler = mux
	return d
}

// The company's Okta draws its account box late, next to a logo link
// named 「Okta」 to www.okta.com: the login waits for the box and fills it,
// and never follows the vendor's link (it used to, and stopped on Okta's
// home page: 「找不到账号框、密码框或单点登录按钮」).
func TestOktaWidgetDrawnLate(t *testing.T) {
	needChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	d := lateIDP(t, "me@corp", "right", 2500*time.Millisecond)
	// zadig sends the browser straight to the identity provider.
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("session"); err == nil && c.Value == "good" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(`<html><head><title>Zadig</title></head><body><p>项目 3 个</p></body></html>`))
			return
		}
		if r.URL.Path == "/cb" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "good", Path: "/"})
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		http.Redirect(w, r, d.srv.URL+"/authorize?back=http://"+r.Host, http.StatusFound)
	}))
	t.Cleanup(direct.Close)
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "okta", "name": "Okta", "kind": LoginOkta, "username": "me@corp", "password": "right"})
	act(t, s, map[string]string{"op": "save_site", "id": "zadig", "name": "Zadig", "url": direct.URL, "env": EnvNonProd, "account": "okta"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if r := s.Do(ctx, Request{Cmd: "text", Site: "zadig"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "项目 3 个") {
		t.Fatalf("after the login: %+v", r)
	}
	if n, remember := d.counts(); n != 1 || !remember {
		t.Fatalf("password pages %d, remember %v", n, remember)
	}
}

// A login page with only the vendor's links (its account box never
// comes): the login stops on that page and says so; it does not go to
// www.okta.com.
func TestVendorLinkIsNotASignOnButton(t *testing.T) {
	needChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	d := lateIDP(t, "me@corp", "right", time.Hour)
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, d.srv.URL+"/authorize?back=http://"+r.Host, http.StatusFound)
	}))
	t.Cleanup(direct.Close)
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "okta", "name": "Okta", "kind": LoginOkta, "username": "me@corp", "password": "right"})
	act(t, s, map[string]string{"op": "save_site", "id": "zadig", "name": "Zadig", "url": direct.URL, "env": EnvNonProd, "account": "okta"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	r := s.Do(ctx, Request{Cmd: "text", Site: "zadig"}, Caller{})
	if r.Code != ExitLogin || !strings.Contains(r.Text, "BCT - 登录") || strings.Contains(r.Text, "okta.com") {
		t.Fatalf("stopped at %+v", r)
	}
}

// tlsOnly is a listener that answers TLS and drops a plain HTTP request
// without a byte, like the address zadig's login sends the browser to on
// http:// (ERR_EMPTY_RESPONSE).
type tlsOnly struct{ net.Listener }

func (l tlsOnly) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		b := make([]byte, 1)
		if n, err := c.Read(b); err != nil || n != 1 || b[0] != 0x16 {
			c.Close()
			continue
		}
		c.SetReadDeadline(time.Time{})
		return &peeked{Conn: c, first: b}, nil
	}
}

type peeked struct {
	net.Conn
	first []byte
}

func (c *peeked) Read(b []byte) (int, error) {
	if len(c.first) > 0 {
		n := copy(b, c.first)
		c.first = c.first[n:]
		return n, nil
	}
	return c.Conn.Read(b)
}

// zadig's login sends the browser to http://…/dex/auth, which answers
// nothing on http://: the login goes on at the same address on https://.
func TestLoginGoesOnOverHTTPS(t *testing.T) {
	needChrome(t)
	testFlags = []string{"--ignore-certificate-errors"}
	t.Cleanup(func() { testFlags = nil })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	d := newIDP(t, "me@corp", "right")
	var siteURL string
	dex := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, d.srv.URL+"/authorize?back="+siteURL, http.StatusFound)
	}))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dex.Listener = tlsOnly{l}
	dex.StartTLS()
	t.Cleanup(dex.Close)
	dexHTTP := "http://" + l.Addr().String() + "/dex/auth/oauth"
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/cb":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "good", Path: "/"})
			http.Redirect(w, r, "/", http.StatusFound)
		case func() bool { c, err := r.Cookie("session"); return err == nil && c.Value == "good" }():
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(`<html><head><title>Zadig</title></head><body><p>项目 3 个</p></body></html>`))
		default:
			http.Redirect(w, r, dexHTTP, http.StatusFound)
		}
	}))
	t.Cleanup(site.Close)
	siteURL = site.URL
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "okta", "name": "Okta", "kind": LoginOkta, "username": "me@corp", "password": "right"})
	act(t, s, map[string]string{"op": "save_site", "id": "zadig", "name": "Zadig", "url": site.URL, "env": EnvNonProd, "account": "okta"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if r := s.Do(ctx, Request{Cmd: "text", Site: "zadig"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "项目 3 个") {
		t.Fatalf("after the login: %+v", r)
	}
}

// After the password the company's Okta asks for a second step the
// automatic login cannot do; the reply and the console say which one,
// from the page's words: a security key or Touch ID (WebAuthn), a push to
// the phone, a code; another page says a second step in general.
func TestSecondStepIsNamed(t *testing.T) {
	needChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	pages := map[string]string{
		"webauthn": `<div class="okta-sign-in"><h2>通过安全密钥或生物特征识别身份验证器进行验证</h2><p>ming.zhong@osl.com</p>
			<p>系统将提示您使用安全密钥或生物识别验证（Windows Hello、Touch ID 等）。请按照说明完成验证。</p><a href="#">无法验证？</a><a href="#">返回登录</a></div>`,
		"push":  `<h2>Get a push notification</h2><p>Okta Verify</p><a href="#">Send push</a>`,
		"code":  `<h2>请输入验证码</h2><p>我们已把验证码发到你的手机</p>`,
		"other": `<h2>请稍候</h2>`,
	}
	want := map[string]string{
		"webauthn": "登录服务要用安全密钥或 Touch ID 验证",
		"push":     "登录服务要在手机上确认",
		"code":     "登录服务要填手机上的验证码",
		"other":    "要二次验证",
	}
	for kind, body := range pages {
		mux := http.NewServeMux()
		mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(`<html><head><title>osl - 登录</title></head><body><form method="post" action="/verify">
				<input type="text" name="identifier" autocomplete="username"><input type="password" name="pw"><input type="submit" value="登录"></form></body></html>`))
		})
		var verifies atomic.Int32
		mux.HandleFunc("/verify", func(w http.ResponseWriter, r *http.Request) {
			verifies.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(`<html><head><title>osl - 登录</title></head><body>` + body + `</body></html>`))
		})
		okta := httptest.NewServer(mux)
		t.Cleanup(okta.Close)
		site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, okta.URL+"/authorize", http.StatusFound)
		}))
		t.Cleanup(site.Close)
		s, _, _ := newService(t)
		act(t, s, map[string]string{"op": "save_account", "id": "okta", "name": "Okta", "kind": LoginOkta, "username": "me@corp", "password": "right"})
		act(t, s, map[string]string{"op": "save_site", "id": "zadig", "name": "Zadig", "url": site.URL, "env": EnvNonProd, "account": "okta"})
		act(t, s, map[string]string{"op": "enable", "value": "1"})
		r := s.Do(ctx, Request{Cmd: "text", Site: "zadig"}, Caller{})
		how := "在电脑上登录一次"
		if kind == "webauthn" {
			// The dedicated Chrome has no passkey: the curl import, and no
			// automatic login again until the owner did something.
			how = "粘贴 curl 导入登录"
		} else if !strings.Contains(r.Text, "提交密码以后") {
			t.Errorf("%s: %+v", kind, r)
		}
		if r.Code != ExitLogin || !strings.Contains(r.Text, want[kind]) || !strings.Contains(r.Text, "「osl - 登录」") || !strings.Contains(r.Text, how) {
			t.Errorf("%s: %+v", kind, r)
		}
		if kind == "webauthn" {
			n := verifies.Load()
			s.mu.Lock()
			s.fails["okta"] = loginFailure{at: time.Now().Add(-time.Hour), err: s.fails["okta"].err} // past retryAfter
			s.mu.Unlock()
			r2 := s.Do(ctx, Request{Cmd: "text", Site: "zadig"}, Caller{})
			if verifies.Load() != n || r2.Code != ExitLogin || !strings.Contains(r2.Text, "粘贴 curl 导入登录") {
				t.Errorf("tried again after a passkey page: %d logins, %+v", verifies.Load()-n, r2)
			}
			if l := s.View(ctx).Sites[0].Login; l == nil || l.Short != "要 Touch ID，这里用不了：粘贴 curl 导入登录" {
				t.Errorf("console short %+v", l)
			}
		}
		if kind != "webauthn" && strings.Contains(r.Text, "Touch ID 验证") {
			t.Errorf("%s says Touch ID: %s", kind, r.Text)
		}
		if l := s.View(ctx).Sites[0].Login; l == nil || l.State != "login" || !strings.Contains(l.Text, want[kind]) {
			t.Errorf("%s: console %+v", kind, l)
		}
		s.Close()
	}
}
