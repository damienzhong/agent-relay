package wt

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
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
