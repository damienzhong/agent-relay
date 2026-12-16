package wt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Chrome's 以 cURL 格式复制 (bash): '…' quoting, \ line ends, the cookies
// in -b, a $'…' value; its cmd form with ^; several curls in one paste;
// a token in Authorization is noticed.
func TestParseCurls(t *testing.T) {
	mac := `curl 'https://zadig.corp.example/api/v1/projects?x=1' \
  -H 'accept: application/json, text/plain, */*' \
  -H 'accept-language: zh-CN,zh;q=0.9' \
  -b 'session=abc%3D%3D; _ga=GA1.1; theme=dark; session=last' \
  -H 'user-agent: Mozilla/5.0 (Macintosh) Chrome/159.0.0.0 Safari/537.36' \
  --data-raw $'{"name":"it\'s","n":"\u4e2d"}'
curl "https://okta.corp.example/api/v1/sessions/me" -H "Cookie: sid=okta1; DT=dev" -H 'authorization: Bearer xyz'`
	cs, err := ParseCurls(mac)
	if err != nil || len(cs) != 2 {
		t.Fatalf("%v %+v", err, cs)
	}
	a, b := cs[0], cs[1]
	if a.URL.String() != "https://zadig.corp.example/api/v1/projects?x=1" || a.Auth != "" ||
		a.UserAgent != "Mozilla/5.0 (Macintosh) Chrome/159.0.0.0 Safari/537.36" {
		t.Fatalf("first %+v", a)
	}
	want := []CurlCookie{{"session", "last"}, {"_ga", "GA1.1"}, {"theme", "dark"}}
	if len(a.Cookies) != 3 || a.Cookies[0] != want[0] || a.Cookies[1] != want[1] || a.Cookies[2] != want[2] {
		t.Fatalf("cookies %+v", a.Cookies)
	}
	if b.URL.Host != "okta.corp.example" || b.Auth != "Bearer xyz" || len(b.Cookies) != 2 || b.Cookies[0] != (CurlCookie{"sid", "okta1"}) {
		t.Fatalf("second %+v", b)
	}
	cmd := "curl ^\"https://a.example/x?a=1^&b=2^\" ^\n  -H ^\"cookie: k=v; j=^%^7B^\" ^\n  --data-raw ^\"^{^\\^\"a^\\^\":1^}^\""
	if cs, err := ParseCurls(cmd); err != nil || len(cs) != 1 || cs[0].URL.String() != "https://a.example/x?a=1&b=2" || cs[0].Cookies[0].Value != "v" ||
		cs[0].Cookies[1].Value != "%7B" {
		t.Fatalf("cmd form: %v %+v", err, cs)
	}
	if cs, err := ParseCurls("$ curl --url=https://b.example/ --cookie 'x=1'"); err != nil || cs[0].URL.Host != "b.example" || cs[0].Cookies[0] != (CurlCookie{"x", "1"}) {
		t.Fatalf("--url= and a prompt: %v %+v", err, cs)
	}
	for _, bad := range []string{"", "hello", "curl 'https://a.example/", "curl -H 'cookie: a=b'", "curl https://a.example -b cookies.txt"} {
		if _, err := ParseCurls(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

// The cookies go to the request's host, as session cookies the page's
// script can read, sent cross-site on https.
func TestCurlCookieParams(t *testing.T) {
	u, _ := url.Parse("https://okta.corp.example:8443/app/x")
	p := Curl{URL: u, Cookies: []CurlCookie{{"sid", "1"}, {"__Host-a", "2"}}}.cookieParams()
	if len(p) != 2 || p[0]["url"] != "https://okta.corp.example:8443/" || p[0]["secure"] != true || p[0]["sameSite"] != "None" ||
		p[0]["httpOnly"] != nil || p[0]["expires"] != nil {
		t.Fatalf("%+v", p)
	}
	h, _ := url.Parse("http://127.0.0.1:9000/")
	if q := (Curl{URL: h, Cookies: []CurlCookie{{"s", "1"}}}).cookieParams(); q[0]["secure"] != false || q[0]["sameSite"] != nil {
		t.Fatalf("http %+v", q)
	}
}

// 粘贴 curl 导入登录 against a local site: before it the site wants a
// login; the pasted cookies log the dedicated Chrome in, stay after
// AgentRelay starts again, and the site is kept alive with the other host
// the paste brought. A paste without cookies, or with a token only, says
// what to do. Needs Google Chrome.
func TestImportCurl(t *testing.T) {
	needChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	settle = 300 * time.Millisecond
	srv := fakeSite(t)
	var oktaHits atomic.Int32
	okta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("sid"); err == nil && c.Value == "okta1" {
			oktaHits.Add(1)
		}
		w.Write([]byte("ok"))
	}))
	t.Cleanup(okta.Close)
	root := t.TempDir()
	s, _, _ := newServiceAt(t, root)
	act(t, s, map[string]string{"op": "save_account", "id": "okta", "name": "Okta", "kind": LoginManual})
	act(t, s, map[string]string{"op": "save_site", "id": "intra", "name": "内部系统", "url": srv.URL, "env": EnvNonProd, "account": "okta"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if r := s.Do(ctx, Request{Cmd: "text", Site: "intra"}, Caller{}); r.Code != ExitLogin {
		t.Fatalf("before: %+v", r)
	}
	if _, err := s.Action(ctx, map[string]string{"op": "import_curl", "id": "intra", "curl": "curl '" + srv.URL + "/' -H 'accept: */*'"}); err == nil ||
		!strings.Contains(err.Error(), "没有 cookie") {
		t.Fatalf("no cookie: %v", err)
	}
	paste := "curl '" + srv.URL + "/api/x' -b 'session=good; theme=dark'\ncurl '" + okta.URL + "/api/v1/sessions/me' -H 'cookie: sid=okta1'"
	msg := act(t, s, map[string]string{"op": "import_curl", "id": "intra", "curl": paste})
	if !strings.Contains(msg, "已导入 3 个 cookie") || !strings.Contains(msg, "已登录") {
		t.Fatalf("import: %s", msg)
	}
	site, _ := s.st.get().Site("intra")
	if site.Imported == 0 || !site.Keep || len(site.KeepURLs) != 1 || site.KeepURLs[0] != okta.URL {
		t.Fatalf("site %+v", site)
	}
	if r := s.Do(ctx, Request{Cmd: "text", Site: "intra"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "今天有 3 条报错") {
		t.Fatalf("after: %+v", r)
	}
	// The form keeps what the import brought; 保持登录 is the form's.
	act(t, s, map[string]string{"op": "save_site", "old_id": "intra", "id": "intra", "name": "内部系统", "url": srv.URL, "env": EnvNonProd, "account": "okta", "keep": "1"})
	if site, _ := s.st.get().Site("intra"); site.Imported == 0 || !site.Keep || len(site.KeepURLs) != 1 {
		t.Fatalf("saved again %+v", site)
	}
	// Kept alive: the other host first, then the site.
	old := KeepEvery
	KeepEvery = 300 * time.Millisecond
	kctx, kcancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { s.keepAlive(kctx); close(done) }()
	waitUntil(t, "a keep-alive visit of the other host", 30*time.Second, func() bool { return oktaHits.Load() > 0 })
	kcancel()
	<-done
	KeepEvery = old
	s.Close()
	s2, _, _ := newServiceAt(t, root)
	if r := s2.Do(ctx, Request{Cmd: "text", Site: "intra"}, Caller{}); r.Code != ExitOK {
		t.Fatalf("after AgentRelay started again: %+v", r)
	}
	// Lost again: the owner hears to import again, not to log in.
	if r := loginReply(site, "跳到了登录页"); !strings.Contains(r.Text, "重新「粘贴 curl 导入登录」") {
		t.Fatalf("reply %s", r.Text)
	}
}

// A curl that carries an Authorization token imports the token (not just
// cookies) for a dedicated site: requests then replay it over HTTP (no
// page rendered, so a site that redirects its pages to Okta still works),
// the check probes with it, and once the token is gone the login is wanted
// again — with word to paste a fresh curl.
func TestImportTokenCurl(t *testing.T) {
	ctx := context.Background()
	const tok = "Bearer eyJhbG.payload.sig"
	var gotAuth string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/me", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if gotAuth != tok {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"user":"me"}`))
	})
	// The page always bounces to a login (an SSO redirect): proves the
	// token path never renders it.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/login", http.StatusFound) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "okta", "name": "Okta", "kind": LoginManual})
	act(t, s, map[string]string{"op": "save_site", "id": "zadig", "name": "zadig", "url": srv.URL, "env": EnvNonProd, "account": "okta", "check": "/api/me"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})

	msg := act(t, s, map[string]string{"op": "import_curl", "id": "zadig", "curl": "curl '" + srv.URL + "/api/me' -b 'sid=x' -H 'authorization: " + tok + "'"})
	if !strings.Contains(msg, "令牌") || !strings.Contains(msg, "能用") {
		t.Fatalf("import: %s", msg)
	}
	site, _ := s.st.get().Site("zadig")
	if !site.TokenImported || site.Keep {
		t.Fatalf("site %+v", site)
	}
	if s.siteToken("zadig") != tok {
		t.Fatalf("token not stored: %q", s.siteToken("zadig"))
	}
	if ch := s.check(ctx, site); ch.State != "ok" {
		t.Fatalf("check %+v", ch)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "zadig", Path: "/api/me"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, `"user":"me"`) {
		t.Fatalf("fetch %+v (auth %q)", r, gotAuth)
	}
	if gotAuth != tok {
		t.Fatalf("token not replayed: %q", gotAuth)
	}
	// A shot is not possible on a token site.
	if r := s.Do(ctx, Request{Cmd: "shot", Site: "zadig"}, Caller{}); r.Code != ExitUsage {
		t.Fatalf("shot %+v", r)
	}
	// The token is gone (expired): the login is wanted, with word to paste
	// a fresh curl.
	s.deleteSiteToken("zadig")
	r := s.Do(ctx, Request{Cmd: "fetch", Site: "zadig", Path: "/api/me"}, Caller{})
	if r.Code != ExitLogin || !strings.Contains(r.Text, "粘贴 curl 导入登录") {
		t.Fatalf("expired %+v", r)
	}
}
