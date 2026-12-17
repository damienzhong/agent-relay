package wt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// curlSiteServer is a site whose API wants a token, a site header and a
// session cookie, and renews the cookie on each call; its page bounces to
// a login (an SSO redirect) and its HTML page is plain.
func curlSiteServer(t *testing.T) (*httptest.Server, func() http.Header) {
	t.Helper()
	var mu sync.Mutex
	var last http.Header
	ok := func(r *http.Request) bool {
		c, err := r.Cookie("sid")
		return err == nil && strings.HasPrefix(c.Value, "s") && r.Header.Get("Authorization") == "Bearer tok" && r.Header.Get("baseSiteCode") == "300"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		last = r.Header.Clone()
		mu.Unlock()
		if !ok(r) {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		c, _ := r.Cookie("sid")
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: c.Value + "x", Path: "/"})
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"method":"` + r.Method + `","path":"` + r.URL.Path + `"}`))
	})
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		if !ok(r) {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><head><title>发布单</title><script>var x=1</script></head><body><h1>发布单</h1><table><tr><td>#12</td><td>已上线</td></tr></table><p>共 1 条 &amp; 没有更多</p></body></html>`))
	})
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("login")) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, func() http.Header { mu.Lock(); defer mu.Unlock(); return last }
}

// 粘贴 curl（不开浏览器）: the pasted request is kept whole (cookies, the
// token, the site's own headers) and every request is sent with it over
// HTTP, never starting Chrome; the cookies the site sets are kept; text
// reads the page's HTML; a shot is refused; a request the site turns away
// says to paste a fresh curl; the site needs no account.
func TestCurlSite(t *testing.T) {
	ctx := context.Background()
	srv, last := curlSiteServer(t)
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "okta", "name": "Okta", "kind": LoginManual})
	act(t, s, map[string]string{"op": "save_site", "id": "kms", "name": "KMS", "url": srv.URL, "env": EnvNonProd, "account": "okta",
		"browser": BrowserCurl, "check": "/api/me"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	site := mustSite(t, s, "kms")
	if site.Browser != BrowserCurl || site.Account != "" {
		t.Fatalf("site %+v", site)
	}
	// Nothing pasted yet: a login is wanted, with word to paste one.
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "kms", Path: "/api/x"}, Caller{}); r.Code != ExitLogin || !strings.Contains(r.Text, "粘贴") {
		t.Fatalf("before the paste: %+v", r)
	}
	if _, err := s.Action(ctx, map[string]string{"op": "login", "id": "kms"}); err == nil {
		t.Fatal("在电脑上登录一次 opened for a curl site")
	}
	paste := "curl '" + srv.URL + "/api/me' -H 'authorization: Bearer tok' -H 'baseSiteCode: 300' -H 'accept-encoding: gzip' -H 'if-none-match: \"a\"' -b 'sid=s1'"
	msg := act(t, s, map[string]string{"op": "import_curl", "id": "kms", "curl": paste})
	if !strings.Contains(msg, "能用") || !strings.Contains(msg, "1 个 cookie") {
		t.Fatalf("import: %s", msg)
	}
	if site := mustSite(t, s, "kms"); site.Imported == 0 || !site.Keep {
		t.Fatalf("after the paste %+v", site)
	}
	r := s.Do(ctx, Request{Cmd: "fetch", Site: "kms", Path: "/api/keys", Headers: []string{"baseSiteCode: 300", "X-Trace: 1"}}, Caller{})
	if r.Code != ExitOK || !strings.Contains(r.Text, `"path":"/api/keys"`) {
		t.Fatalf("fetch %+v", r)
	}
	h := last()
	if h.Get("X-Trace") != "1" || len(h.Values("baseSiteCode")) != 1 || h.Get("If-None-Match") != "" {
		t.Fatalf("headers sent %v", h)
	}
	// The cookie the site set is kept: it was renewed twice by now.
	if p, _ := s.curlProfileOf("kms"); !strings.Contains(strings.Join(p.Cookies[originOf(mustURL(t, srv.URL))][0][:], "="), "sid=s1xx") {
		t.Fatalf("cookies kept %+v", p.Cookies)
	}
	if r := s.Do(ctx, Request{Cmd: "text", Site: "kms", Path: "/page"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "# 发布单") ||
		!strings.Contains(r.Text, "#12\t已上线") || !strings.Contains(r.Text, "共 1 条 & 没有更多") || strings.Contains(r.Text, "var x") {
		t.Fatalf("text %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "shot", Site: "kms"}, Caller{}); r.Code != ExitUsage {
		t.Fatalf("shot %+v", r)
	}
	if ch := s.check(ctx, mustSite(t, s, "kms")); ch.State != "ok" {
		t.Fatalf("check %+v", ch)
	}
	if running, _ := s.br.Running(); running {
		t.Fatal("the dedicated Chrome was started")
	}
	// The site no longer takes it: paste a fresh one.
	p, _ := s.curlProfileOf("kms")
	p.Headers = [][2]string{{"baseSiteCode", "300"}}
	if err := s.saveCurlProfile("kms", p); err != nil {
		t.Fatal(err)
	}
	r = s.Do(ctx, Request{Cmd: "text", Site: "kms", Path: "/page"}, Caller{})
	if r.Code != ExitLogin || !strings.Contains(r.Text, "重新粘贴") {
		t.Fatalf("turned away %+v", r)
	}
	if l := s.View(ctx).Sites[0].Login; l == nil || l.Short != "curl 失效了，重新粘贴一条" {
		t.Fatalf("console %+v", l)
	}
	// Another way to reach it forgets the pasted curl.
	act(t, s, map[string]string{"op": "save_site", "old_id": "kms", "id": "kms", "name": "KMS", "url": srv.URL, "env": EnvNonProd})
	if _, ok := s.curlProfileOf("kms"); ok {
		t.Fatal("the pasted curl was kept for the dedicated Chrome")
	}
}

// A paste with none of the site's requests, or with neither a cookie nor a
// token, is refused with the reason.
func TestCurlSiteRefusals(t *testing.T) {
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_site", "id": "kms", "name": "KMS", "url": "https://kms.example.com", "env": EnvNonProd, "browser": BrowserCurl})
	ctx := context.Background()
	if _, err := s.Action(ctx, map[string]string{"op": "import_curl", "id": "kms", "curl": "curl 'https://other.example.com/x' -b 'a=1'"}); err == nil ||
		!strings.Contains(err.Error(), "没有一条是这个站点") {
		t.Fatalf("other site: %v", err)
	}
	if _, err := s.Action(ctx, map[string]string{"op": "import_curl", "id": "kms", "curl": "curl 'https://kms.example.com/x' -H 'accept: */*'"}); err == nil ||
		!strings.Contains(err.Error(), "既没有 cookie 也没有") {
		t.Fatalf("nothing to keep: %v", err)
	}
}

// A site whose 粘贴 curl 导入登录 kept a token for the dedicated Chrome
// becomes a 粘贴 curl（不开浏览器） site when AgentRelay starts: the token is
// its pasted request's Authorization.
func TestMigrateTokenSites(t *testing.T) {
	root := t.TempDir()
	s, _, _ := newServiceAt(t, root)
	act(t, s, map[string]string{"op": "save_account", "id": "okta", "name": "Okta", "kind": LoginManual})
	act(t, s, map[string]string{"op": "save_site", "id": "zadig", "name": "zadig", "url": "https://zadig.example.com", "env": EnvNonProd, "account": "okta"})
	if err := s.st.update(func(c *Config) error { c.Sites[0].TokenImported = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.cfg.Secrets.Set(tokenService, "zadig", "Bearer old"); err != nil {
		t.Fatal(err)
	}
	s.migrateTokenSites()
	site := mustSite(t, s, "zadig")
	if site.Browser != BrowserCurl || site.TokenImported || site.Account != "" || !site.Keep {
		t.Fatalf("site %+v", site)
	}
	if p, ok := s.curlProfileOf("zadig"); !ok || len(p.Headers) != 1 || p.Headers[0] != [2]string{"Authorization", "Bearer old"} {
		t.Fatalf("profile %+v %v", p, ok)
	}
	if s.siteToken("zadig") != "" {
		t.Fatal("the old token was kept")
	}
}

func TestHTMLText(t *testing.T) {
	title, text := htmlText([]byte("<title>T &amp; U</title><style>a{}</style><div>一</div><div>二<br>三</div><!-- x -->"))
	if title != "T & U" || text != "一\n二\n三" {
		t.Fatalf("%q %q", title, text)
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
