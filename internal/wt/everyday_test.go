package wt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeChrome is the owner's everyday Chrome: a browser with its own
// cookie jar (logged in when the test says so) that loads pages with an
// http client and answers the scripts wt runs in them.
type fakeChrome struct {
	mu      sync.Mutex
	client  *http.Client
	tabs    map[int64]*fakeTab
	next    int64
	opened  []string // url|host of every Open
	shown   []string
	closed  int
	failErr error             // Open fails with it
	store   map[string]string // the everyday Chrome's localStorage
}

type fakeTab struct {
	href, title, body string
	results           map[string]string
}

func newFakeChrome() *fakeChrome {
	jar, _ := cookiejar.New(nil)
	return &fakeChrome{client: &http.Client{Jar: jar, Timeout: 10 * time.Second}, tabs: map[int64]*fakeTab{}, store: map[string]string{}}
}

// setStore sets a localStorage entry of the fake everyday Chrome.
func (f *fakeChrome) setStore(k, v string) { f.mu.Lock(); f.store[k] = v; f.mu.Unlock() }

var jwtRE = regexp.MustCompile(`^eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*$`)

// pickToken mirrors tokenJS: the value at key, or the best JWT (access <
// token/auth < id_token < other), looking into JSON objects one level.
func (f *fakeChrome) pickToken(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	rank := func(k string) int {
		switch {
		case regexp.MustCompile(`(?i)access`).MatchString(k):
			return 0
		case regexp.MustCompile(`(?i)(^|[_.-])id_?token`).MatchString(k):
			return 2
		case regexp.MustCompile(`(?i)token|auth|jwt|bearer`).MatchString(k):
			return 1
		}
		return 3
	}
	if key != "" {
		v := f.store[key]
		if v == "" {
			return ""
		}
		if strings.HasPrefix(v, "{") {
			var o map[string]string
			if json.Unmarshal([]byte(v), &o) == nil {
				for _, iv := range o {
					if jwtRE.MatchString(iv) {
						return iv
					}
				}
			}
		}
		return v // a named key's value is used as-is (opaque tokens too)
	}
	best, bestRank := "", 9
	take := func(name, val string) {
		if jwtRE.MatchString(val) {
			if r := rank(name); r < bestRank {
				bestRank, best = r, val
			}
		}
	}
	for k, v := range f.store {
		take(k, v)
		if strings.HasPrefix(v, "{") {
			var o map[string]string
			if json.Unmarshal([]byte(v), &o) == nil {
				for ik, iv := range o {
					take(ik, iv)
				}
			}
		}
	}
	return best
}

// login gives the jar the site's session cookie, as the owner logged in.
func (f *fakeChrome) login(raw string) {
	u, _ := url.Parse(raw)
	f.client.Jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "good", Path: "/"}})
}

func (f *fakeChrome) Open(_ context.Context, u, host string) (tabRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, u+"|"+host)
	if f.failErr != nil {
		return tabRef{}, f.failErr
	}
	resp, err := f.client.Get(u)
	t := &fakeTab{results: map[string]string{}}
	if err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.href, t.body = resp.Request.URL.String(), string(b)
		if m := regexp.MustCompile(`<title>([^<]*)</title>`).FindStringSubmatch(t.body); m != nil {
			t.title = m[1]
		}
	} else {
		t.href = "chrome-error://chromewebdata/"
	}
	f.next++
	f.tabs[f.next] = t
	return tabRef{window: 1, tab: f.next}, nil
}

func (f *fakeChrome) Loading(context.Context, tabRef) (bool, error) { return false, nil }

var tagRE = regexp.MustCompile(`<[^>]+>`)

func (f *fakeChrome) Eval(_ context.Context, r tabRef, js string) (string, error) {
	f.mu.Lock()
	t := f.tabs[r.tab]
	f.mu.Unlock()
	if t == nil {
		return "", ErrEveryday{"AgentRelay 打开的标签页被关掉了"}
	}
	switch {
	case strings.HasPrefix(js, "(() => { const key = "):
		key := ""
		if m := regexp.MustCompile(`const key = "([^"]*)"`).FindStringSubmatch(js); m != nil {
			key = m[1]
		}
		b, _ := json.Marshal(f.pickToken(key))
		return string(b), nil
	case js == everydayStateJS:
		b, _ := json.Marshal(map[string]any{"href": t.href, "title": t.title, "password": strings.Contains(t.body, `type="password"`),
			"text": strings.TrimSpace(tagRE.ReplaceAllString(t.body, " "))})
		return string(b), nil
	case strings.Contains(js, "fetch(a.url"):
		start := strings.Index(js, "const a = ") + len("const a = ")
		end := strings.Index(js[start:], "; window.__agentrelay")
		var a struct {
			ID, URL, Method, Body string
			Headers               map[string]string
		}
		if err := json.Unmarshal([]byte(js[start:start+end]), &a); err != nil {
			return "", err
		}
		var body io.Reader
		if a.Body != "" {
			body = strings.NewReader(a.Body)
		}
		req, _ := http.NewRequest(a.Method, a.URL, body)
		for k, v := range a.Headers {
			req.Header.Set(k, v)
		}
		res := map[string]any{}
		if resp, err := f.client.Do(req); err != nil {
			res["error"] = "TypeError: Failed to fetch"
		} else {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			res = map[string]any{"status": resp.StatusCode, "type": resp.Header.Get("Content-Type"), "url": resp.Request.URL.String(), "body": string(b)}
		}
		out, _ := json.Marshal(res)
		f.mu.Lock()
		t.results[a.ID] = string(out)
		f.mu.Unlock()
		return "started", nil
	case strings.HasPrefix(js, "JSON.stringify((window.__agentrelay"):
		id := regexp.MustCompile(`\["?([^"\]]+)"?\]`).FindStringSubmatch(js)
		f.mu.Lock()
		defer f.mu.Unlock()
		if id != nil {
			if v, ok := t.results[id[1]]; ok {
				return v, nil
			}
		}
		return "null", nil
	}
	return "", errors.New("fake: unknown script " + js)
}

func (f *fakeChrome) Close(r tabRef) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.tabs, r.tab)
	f.closed++
}

func (f *fakeChrome) Show(_ context.Context, u string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shown = append(f.shown, u)
	return nil
}

// 用平时的 Chrome: a site set to the everyday Chrome is read there — its
// text, fetch with its cookies, a write still asked — never in the
// dedicated Chrome; before the owner logged in there it says to log in
// there; a shot is refused; every tab opened is closed again; 在平时的
// Chrome 里打开 shows the site.
func TestEverydayChrome(t *testing.T) {
	settle = 10 * time.Millisecond
	srv := fakeSite(t)
	s, _, _ := newService(t)
	fc := newFakeChrome()
	s.tabs = fc
	var notes []string
	var nmu sync.Mutex
	s.cfg.Notify = func(_ context.Context, text string) { nmu.Lock(); notes = append(notes, text); nmu.Unlock() }
	ctx := context.Background()
	act(t, s, map[string]string{"op": "save_site", "id": "intra", "name": "内部系统", "url": srv.URL, "env": EnvProd, "browser": BrowserEveryday})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if _, err := s.Action(ctx, map[string]string{"op": "save_site", "id": "x", "url": srv.URL, "env": EnvProd, "browser": "safari"}); err == nil {
		t.Fatal("an unknown browser was saved")
	}
	if r := s.Do(ctx, Request{Cmd: "sites"}, Caller{}); !strings.Contains(r.Text, "用主人平时的 Chrome") {
		t.Fatalf("sites %q", r.Text)
	}
	r := s.Do(ctx, Request{Cmd: "text", Site: "intra"}, Caller{Phone: true})
	if r.Code != ExitLogin || !strings.Contains(r.Text, "在平时的 Chrome 里打开 "+srv.URL) {
		t.Fatalf("before the login: %+v", r)
	}
	if l := s.View(ctx).Sites[0].Login; l == nil || l.State != "login" || l.Short != "在平时的 Chrome 里登录一下" {
		t.Fatalf("console %+v", l)
	}
	waitUntil(t, "the notice", 5*time.Second, func() bool { nmu.Lock(); defer nmu.Unlock(); return len(notes) == 1 })
	if !strings.Contains(notes[0], "这个站点用的是你平时的 Chrome") || strings.Contains(notes[0], "在电脑上登录一次") {
		t.Fatalf("notice %q", notes[0])
	}
	fc.login(srv.URL)
	r = s.Do(ctx, Request{Cmd: "text", Site: "intra"}, Caller{Phone: true})
	if r.Code != ExitOK || !strings.Contains(r.Text, "今天有 3 条报错") || !strings.Contains(r.Text, "# 内部系统") {
		t.Fatalf("text: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/data?x=1"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, `"method":"GET"`) || !strings.Contains(r.Text, "HTTP 200") {
		t.Fatalf("fetch: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/people"}, Caller{}); r.Code != ExitOK || strings.Contains(r.Text, "13812345678") {
		t.Fatalf("prod output is masked: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/save", Method: "POST", Data: "x=1"}, Caller{}); r.Code != ExitRefused {
		t.Fatalf("write: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "shot", Site: "intra"}, Caller{}); r.Code != ExitUsage || !strings.Contains(r.Text, "截不了图") {
		t.Fatalf("shot: %+v", r)
	}
	if ch := s.check(ctx, mustSite(t, s, "intra")); ch.State != "ok" {
		t.Fatalf("check %+v", ch)
	}
	if running, _ := s.br.Running(); running {
		t.Fatal("the dedicated Chrome was started")
	}
	fc.mu.Lock()
	if fc.closed != len(fc.opened) || len(fc.tabs) != 0 {
		t.Errorf("tabs left open: opened %d closed %d", len(fc.opened), fc.closed)
	}
	u, _ := url.Parse(srv.URL)
	if !strings.HasSuffix(fc.opened[0], "|"+u.Hostname()) {
		t.Errorf("the window is looked for by the site's host: %q", fc.opened[0])
	}
	fc.mu.Unlock()
	// The owner's Chrome said why it cannot: the reply says it.
	fc.failErr = everydayErr("execution error: Google Chrome got an error: Executing JavaScript through AppleScript is turned off. (12)", errors.New("exit 1"))
	if r := s.Do(ctx, Request{Cmd: "text", Site: "intra"}, Caller{}); r.Code != ExitBrowser || !strings.Contains(r.Text, "允许 Apple 事件中的 JavaScript") {
		t.Fatalf("js off: %+v", r)
	}
	if msg := act(t, s, map[string]string{"op": "show_everyday", "id": "intra"}); !strings.Contains(msg, "已经在平时的 Chrome 里打开") || len(fc.shown) != 1 {
		t.Fatalf("show: %s %v", msg, fc.shown)
	}
}

func mustSite(t *testing.T, s *Service, id string) Site {
	t.Helper()
	site, ok := s.st.get().Site(id)
	if !ok {
		t.Fatalf("no site %s", id)
	}
	return site
}

// What osascript says comes back in words.
func TestEverydayErrors(t *testing.T) {
	for in, want := range map[string]string{
		"execution error: Google Chrome got an error: Executing JavaScript through AppleScript is turned off. (12)": "允许 Apple 事件中的 JavaScript",
		"execution error: Not authorized to send Apple events to Google Chrome. (-1743)":                            "自动化",
		"execution error: Google Chrome got an error: Can’t get window id 5. (-1728)":                               "被关掉了",
		"weird": "平时的 Chrome 出错了：weird",
	} {
		if got := everydayErr(in, errors.New("exit 1")).Error(); !strings.Contains(got, want) {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// A token single-page app via the everyday Chrome: the login is a JWT in
// localStorage (not a cookie), sent as Authorization: Bearer. The page
// opening is not "logged in" — only the token is; the fetch carries the
// token; no token means a login is needed.
func TestEverydayTokenSPA(t *testing.T) {
	settle = 10 * time.Millisecond
	mux := http.NewServeMux()
	var gotAuth string
	// The SPA shell always loads (200, no redirect); the API wants the token.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><head><title>KMS</title></head><body><div id=app>加载中</div></body></html>`))
	})
	mux.HandleFunc("/api/keys", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if gotAuth != "Bearer eyJhbG.payload.sig" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"keys":3}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	s, _, _ := newService(t)
	fc := newFakeChrome()
	s.tabs = fc
	ctx := context.Background()
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	act(t, s, map[string]string{"op": "save_site", "id": "kms", "name": "KMS", "url": srv.URL, "env": "nonprod",
		"browser": BrowserEveryday, "token_auth": "1"})
	if st, _ := s.st.get().Site("kms"); !st.TokenAuth || st.Browser != BrowserEveryday {
		t.Fatalf("site %+v", st)
	}

	// No token in the store, but the page shows real content (the SPA keeps
	// its token in memory): reading still works — a missing token does not
	// hard-fail. The fetch then has no bearer and the API answers 401.
	r := s.Do(ctx, Request{Cmd: "text", Site: "kms"}, Caller{})
	if r.Code != ExitOK || !strings.Contains(r.Text, "KMS") {
		t.Fatalf("no token, content shows: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "kms", Path: "/api/keys"}, Caller{}); r.Code != ExitLogin {
		t.Fatalf("no token, api wants login: %+v", r)
	}

	// The owner is logged in: an access_token JWT sits in localStorage,
	// alongside an id_token that must not be picked.
	fc.setStore("kms-oidc", `{"id_token":"eyJpZC.x.y","access_token":"eyJhbG.payload.sig"}`)
	if r := s.Do(ctx, Request{Cmd: "text", Site: "kms"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "KMS") {
		t.Fatalf("text with token: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "kms", Path: "/api/keys"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, `"keys":3`) {
		t.Fatalf("fetch with token: %+v (auth %q)", r, gotAuth)
	}
	if gotAuth != "Bearer eyJhbG.payload.sig" {
		t.Fatalf("the access token was not used: %q", gotAuth)
	}
}

// A keyed token need not be a JWT: when the owner names the localStorage
// key, its value is used as the bearer as-is (opaque tokens too).
func TestEverydayTokenByKey(t *testing.T) {
	settle = 10 * time.Millisecond
	mux := http.NewServeMux()
	var gotAuth string
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><head><title>APP</title></head><body>ok</body></html>`))
	})
	mux.HandleFunc("/api/x", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if gotAuth != "Bearer opaque-123" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"ok":1}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s, _, _ := newService(t)
	fc := newFakeChrome()
	s.tabs = fc
	ctx := context.Background()
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	act(t, s, map[string]string{"op": "save_site", "id": "app", "name": "APP", "url": srv.URL, "env": "nonprod",
		"browser": BrowserEveryday, "token_auth": "1", "token_key": "my_tok"})
	if st, _ := s.st.get().Site("app"); st.TokenKey != "my_tok" {
		t.Fatalf("key not kept: %+v", st)
	}
	fc.setStore("my_tok", "opaque-123") // not a JWT
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "app", Path: "/api/x"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, `"ok":1`) {
		t.Fatalf("opaque token by key: %+v (auth %q)", r, gotAuth)
	}
}

// ssoChrome is an everyday Chrome whose tab reports a sequence of hrefs on
// successive page-state reads (the last repeats): a fresh tab mid silent
// single-sign-on, bounced to the Okta host before it settles.
type ssoChrome struct {
	hrefs  []string
	n      int
	closed int
}

func (c *ssoChrome) Open(context.Context, string, string) (tabRef, error) {
	return tabRef{window: 1, tab: 1}, nil
}
func (c *ssoChrome) Loading(context.Context, tabRef) (bool, error) { return false, nil }
func (c *ssoChrome) Eval(_ context.Context, _ tabRef, js string) (string, error) {
	if js == everydayStateJS {
		h := c.hrefs[len(c.hrefs)-1]
		if c.n < len(c.hrefs) {
			h = c.hrefs[c.n]
		}
		c.n++
		b, _ := json.Marshal(map[string]any{"href": h, "title": "", "password": false, "text": "ok"})
		return string(b), nil
	}
	return "", errors.New("ssoChrome: unexpected script " + js)
}
func (c *ssoChrome) Close(tabRef)                       { c.closed++ }
func (c *ssoChrome) Show(context.Context, string) error { return nil }

// A non-token everyday site whose fresh tab is still bouncing through Okta
// must not be judged "needs login": the check re-reads the page and, once
// it settles back on the site, reports logged in. A page that stays on the
// Okta host does report a login is needed.
func TestEverydaySilentSSO(t *testing.T) {
	settle = 10 * time.Millisecond
	old := everydayRetry
	everydayRetry = 10 * time.Millisecond
	defer func() { everydayRetry = old }()
	ctx := context.Background()
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	act(t, s, map[string]string{"op": "save_site", "id": "zadig", "name": "zadig",
		"url": "https://zadig.example.com", "env": EnvNonProd, "browser": BrowserEveryday})

	// Bounced to Okta twice, then settles back on the site: logged in.
	s.tabs = &ssoChrome{hrefs: []string{
		"https://okta.bct.host/app/sso/saml",
		"https://okta.bct.host/app/sso/saml",
		"https://zadig.example.com/v1/projects",
	}}
	if ch := s.check(ctx, mustSite(t, s, "zadig")); ch.State != "ok" {
		t.Fatalf("silent SSO should settle to logged-in: %+v", ch)
	}

	// Stays on the Okta host: a login is needed.
	s.tabs = &ssoChrome{hrefs: []string{"https://okta.bct.host/login"}}
	if ch := s.check(ctx, mustSite(t, s, "zadig")); ch.State != "login" {
		t.Fatalf("stuck on Okta should need login: %+v", ch)
	}
}
