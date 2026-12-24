package wt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSite is a work site with a login: / and /api/* want the session
// cookie (else / sends the browser to /login, a form with a password
// field, and /api/* answers 401); /login?ok=1 sets it.
func fakeSite(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	logged := func(r *http.Request) bool {
		c, err := r.Cookie("session")
		return err == nil && c.Value == "good"
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !logged(r) {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><head><title>内部系统</title></head><body><h1>欢迎</h1><p>今天有 3 条报错</p></body></html>`))
	})
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ok") == "1" {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "good", Path: "/", Expires: time.Now().Add(time.Hour)})
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<html><body><form><input name="u"><input type="password" name="p"></form></body></html>`))
	})
	mux.HandleFunc("/api/people", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"email":"zhang.san@corp.example","phone":"13812345678"},{"phone":"+86 139-0000-1111"}]`))
	})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if !logged(r) {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"path":"` + r.URL.Path + `","method":"` + r.Method + `"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

type memSecrets struct {
	mu sync.Mutex
	m  map[string]string
}

func (m *memSecrets) Get(s, a string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.m[s+"/"+a], nil
}
func (m *memSecrets) Set(s, a, v string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[s+"/"+a] = v
	return nil
}
func (m *memSecrets) Delete(s, a string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.m, s+"/"+a)
	return nil
}

func newService(t *testing.T) (*Service, string, *[]string) {
	t.Helper()
	return newServiceAt(t, t.TempDir())
}

// newServiceAt is newService on root's data, as AgentRelay started again.
func newServiceAt(t *testing.T, root string) (*Service, string, *[]string) {
	t.Helper()
	home := filepath.Join(root, "home")
	var audits []string
	var mu sync.Mutex
	s, err := New(Options{DataDir: filepath.Join(root, "data"), Home: home, Executable: "/Applications/AgentRelay.app/Contents/MacOS/agentrelay",
		Chrome: FindChrome(os.Getenv("HOME")), Secrets: &memSecrets{m: map[string]string{}},
		Audit: func(_ context.Context, target, decision, from string) {
			mu.Lock()
			audits = append(audits, from+" "+decision+" "+target)
			mu.Unlock()
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, home, &audits
}

func act(t *testing.T, s *Service, args map[string]string) string {
	t.Helper()
	msg, err := s.Action(context.Background(), args)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return msg
}

// The console: accounts and sites are checked, a password goes to the
// secret file only, the skill follows the switch and the sites.
func TestConsoleAccountsSitesAndSkill(t *testing.T) {
	s, home, _ := newService(t)
	ctx := context.Background()
	if r := s.Do(ctx, Request{Cmd: "sites"}, Caller{}); r.Code != ExitOff {
		t.Fatalf("off: %+v", r)
	}
	act(t, s, map[string]string{"op": "save_account", "id": "okta", "name": "公司 Okta", "kind": LoginOkta, "username": "me@corp", "password": "s3cret"})
	if a, err := (Account{ID: "Bad ID", Name: "x", Kind: LoginForm}).Normalize(); err != nil || a.ID != "bad-id" {
		t.Fatalf("a typed id is made to fit: %q %v", a.ID, err)
	}
	act(t, s, map[string]string{"op": "save_site", "id": "logs-qa", "name": "日志 QA", "url": "https://logs.qa.example.com/", "env": EnvNonProd,
		"account": "okta", "read_post": "/api/search, /api/query/*"})
	if _, err := s.Action(ctx, map[string]string{"op": "save_site", "id": "x", "url": "ftp://x", "env": EnvProd}); err == nil {
		t.Fatal("bad url accepted")
	}
	if _, err := s.Action(ctx, map[string]string{"op": "delete_account", "id": "okta"}); err == nil {
		t.Fatal("an account in use was deleted")
	}
	v := s.View(ctx)
	if len(v.Accounts) != 1 || !v.Accounts[0].HasPassword || v.Accounts[0].Sites != 1 || len(v.Sites) != 1 ||
		v.Sites[0].URL != "https://logs.qa.example.com" || strings.Join(v.Sites[0].ReadPOST, " ") != "/api/search /api/query/*" {
		t.Fatalf("view %+v", v)
	}
	b, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, ConfigFile))
	if strings.Contains(string(b), "s3cret") {
		t.Fatal("the password went into wt.json")
	}
	skill := filepath.Join(home, ".kiro", "skills", SkillName, "SKILL.md")
	if _, err := os.Stat(skill); err == nil {
		t.Fatal("the skill was written while off")
	}
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	sk, err := os.ReadFile(skill)
	if err != nil || !strings.Contains(string(sk), "`logs-qa`") || !strings.Contains(string(sk), "'/Applications/AgentRelay.app/Contents/MacOS/agentrelay' wt text") {
		t.Fatalf("skill %v:\n%s", err, sk)
	}
	if r := s.Do(ctx, Request{Cmd: "sites"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "logs-qa\t非生产\t日志 QA") {
		t.Fatalf("sites %+v", r)
	}
	act(t, s, map[string]string{"op": "enable", "value": "0"})
	if _, err := os.Stat(filepath.Dir(skill)); err == nil {
		t.Fatal("the skill stayed after turning off")
	}
	// A skill of that name AgentRelay did not write is left alone.
	os.MkdirAll(filepath.Dir(skill), 0o755)
	os.WriteFile(skill, []byte("the owner's own"), 0o644)
	if _, err := s.Action(ctx, map[string]string{"op": "enable", "value": "1"}); err == nil {
		t.Fatal("the owner's skill was overwritten")
	}
	if b, _ := os.ReadFile(skill); string(b) != "the owner's own" {
		t.Fatalf("skill changed: %s", b)
	}
}

// Reads and writes: GET and the read-only POSTs read; other methods and
// GETs that name a write are writes; addresses of other hosts are refused.
func TestIsWriteAndResolve(t *testing.T) {
	st, _ := Site{ID: "a", URL: "https://a.example.com", Env: EnvProd, ReadPOST: []string{"/api/search", "/q/*"}, Hosts: []string{"api.a.example.com"}}.Normalize()
	for _, c := range []struct {
		method, path string
		write        bool
	}{
		{"GET", "/jobs", false}, {"GET", "/jobinfo/trigger", true}, {"GET", "/x?action=delete", true}, {"GET", "/restarts-history", false},
		{"POST", "/api/search", false}, {"POST", "/q/sql", false}, {"POST", "/api/save", true}, {"DELETE", "/jobs/1", true},
	} {
		u, err := st.Resolve(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := st.IsWrite(c.method, u); got != c.write {
			t.Errorf("%s %s write=%v", c.method, c.path, got)
		}
	}
	if _, err := st.Resolve("https://evil.example.net/x"); err == nil {
		t.Error("another host resolved")
	}
	if u, err := st.Resolve("https://api.a.example.com/v1"); err != nil || u.Host != "api.a.example.com" {
		t.Errorf("an extra host: %v %v", u, err)
	}
	if _, err := st.Resolve("https://user:pw@a.example.com/"); err == nil {
		t.Error("credentials in the address resolved")
	}
}

// The dedicated Chrome against a local site: before the login the page
// is a login page (exit 4) and the API says 401; after it text, shot and
// fetch read; a write and another host are refused; every access is
// audited. Needs Google Chrome.
func TestBrowserReadsWithTheLogin(t *testing.T) {
	if testing.Short() || FindChrome(os.Getenv("HOME")) == "" {
		t.Skip("needs Google Chrome")
	}
	srv := fakeSite(t)
	s, _, audits := newService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	settle = 300 * time.Millisecond
	act(t, s, map[string]string{"op": "save_site", "id": "intra", "name": "内部系统", "url": srv.URL, "env": EnvProd, "read_post": "/api/search"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if r := s.Do(ctx, Request{Cmd: "text", Site: "intra"}, Caller{Phone: true}); r.Code != ExitLogin || !strings.Contains(r.Text, "需要登录") {
		t.Fatalf("before the login: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/data"}, Caller{Phone: true}); r.Code != ExitLogin {
		t.Fatalf("api before the login: %+v", r)
	}
	if msg := act(t, s, map[string]string{"op": "check", "id": "intra"}); !strings.Contains(msg, "需要登录") {
		t.Fatalf("check: %s", msg)
	}
	// The login, as the owner would do it in the window.
	if err := s.br.withPage(ctx, func(p *page, _ string) error { return p.navigate(ctx, srv.URL+"/login?ok=1") }); err != nil {
		t.Fatal(err)
	}
	if r := s.Do(ctx, Request{Cmd: "text", Site: "intra"}, Caller{Phone: true}); r.Code != ExitOK || !strings.Contains(r.Text, "今天有 3 条报错") || !strings.Contains(r.Text, "# 内部系统") {
		t.Fatalf("text: %+v", r)
	}
	r := s.Do(ctx, Request{Cmd: "shot", Site: "intra"}, Caller{})
	if fi, err := os.Stat(r.File); r.Code != ExitOK || err != nil || fi.Size() < 1000 {
		t.Fatalf("shot %+v %v", r, err)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/data?x=1"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, `"method":"GET"`) {
		t.Fatalf("fetch: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/search", Method: "POST", Data: `{"q":"err"}`}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, `"method":"POST"`) {
		t.Fatalf("read-only POST: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/save", Method: "POST", Data: "x=1"}, Caller{}); r.Code != ExitRefused {
		t.Fatalf("write: %+v", r)
	}
	u, _ := url.Parse(srv.URL)
	other := strings.Replace(srv.URL, u.Hostname(), "localhost", 1)
	if r := s.Do(ctx, Request{Cmd: "text", Site: "intra", Path: other + "/"}, Caller{}); r.Code != ExitRefused {
		t.Fatalf("another host: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/x", Headers: []string{"Cookie: a=b"}}, Caller{}); r.Code != ExitRefused {
		t.Fatalf("own cookie: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "status"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "intra\t已登录") {
		t.Fatalf("status: %+v", r)
	}
	if len(*audits) < 8 || !strings.HasPrefix((*audits)[0], "phone login_needed intra GET /") {
		t.Fatalf("audits %q", *audits)
	}
}

// The view's JSON keeps the site's check path apart from its last login
// check.
func TestSiteViewJSON(t *testing.T) {
	b, _ := json.Marshal(SiteView{Site: Site{ID: "a", Check: "/health"}, Login: &Check{State: "ok"}})
	if !strings.Contains(string(b), `"check":"/health"`) || !strings.Contains(string(b), `"login":{"state":"ok"`) {
		t.Fatalf("json %s", b)
	}
}

// 「在电脑上登录一次」: Chrome starts with a window on the site, keeps the
// profile, and closes on 登录好了; the next use starts it headless again.
// It shows a window, so it runs only with AR_HEADED=1.
func TestHeadedLogin(t *testing.T) {
	if os.Getenv("AR_HEADED") == "" || FindChrome(os.Getenv("HOME")) == "" {
		t.Skip("shows a Chrome window: set AR_HEADED=1")
	}
	srv := fakeSite(t)
	s, _, _ := newService(t)
	ctx := context.Background()
	act(t, s, map[string]string{"op": "save_site", "id": "intra", "url": srv.URL, "env": EnvNonProd, "check": "/login?ok=1"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	act(t, s, map[string]string{"op": "login", "id": "intra"})
	if running, headed := s.br.Running(); !running || !headed {
		t.Fatalf("running %v headed %v", running, headed)
	}
	time.Sleep(2 * time.Second) // the window loads /login?ok=1, which sets the cookie
	act(t, s, map[string]string{"op": "login_done"})
	if running, _ := s.br.Running(); running {
		t.Fatal("still running after 登录好了")
	}
	settle = 300 * time.Millisecond
	if r := s.Do(ctx, Request{Cmd: "text", Site: "intra"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, "今天有 3 条报错") {
		t.Fatalf("after the login: %+v", r)
	}
	if _, headed := s.br.Running(); headed {
		t.Fatal("the next use did not start headless")
	}
}

// A write waits for the owner: the confirmation gets the request exactly
// as it will be sent (from the phone with the task's process, or on this
// Mac); yes sends it, no refuses with the reason. Production output is
// masked.
func TestWritesWaitForTheOwner(t *testing.T) {
	needChrome(t)
	srv := fakeSite(t)
	s, _, audits := newService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var asked []Write
	var callers []Caller
	answer := Verdict{OK: true}
	s.cfg.Confirm = func(_ context.Context, c Caller, w Write) Verdict {
		asked, callers = append(asked, w), append(callers, c)
		return answer
	}
	act(t, s, map[string]string{"op": "save_site", "id": "intra", "name": "内部系统", "url": srv.URL, "env": EnvProd})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if err := s.br.withPage(ctx, func(p *page, _ string) error { return p.navigate(ctx, srv.URL+"/login?ok=1") }); err != nil {
		t.Fatal(err)
	}
	r := s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/save?x=1", Method: "post", Data: `{"token":"ghp_abcdefghijklmnopqrstuvwxyz0123456789","v":2}`,
		Headers: []string{"X-Trace: 1"}}, Caller{Phone: true, PID: 42})
	if r.Code != ExitOK || !strings.Contains(r.Text, `"method":"POST"`) {
		t.Fatalf("approved write: %+v", r)
	}
	if len(asked) != 1 || callers[0] != (Caller{Phone: true, PID: 42}) {
		t.Fatalf("asked %+v %+v", asked, callers)
	}
	sum := asked[0].Summary()
	for _, want := range []string{ConfirmPrefix + "内部系统（intra）· 生产\nPOST " + srv.URL + "/api/save?x=1", "请求头：X-Trace: 1", `"v":2`} {
		if !strings.Contains(sum, want) {
			t.Fatalf("summary lacks %q:\n%s", want, sum)
		}
	}
	if strings.Contains(sum, "ghp_abcdefghij") {
		t.Fatalf("a token in the summary:\n%s", sum)
	}
	answer = Verdict{Why: "用户不同意"}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/jobs/1", Method: "DELETE"}, Caller{}); r.Code != ExitRefused ||
		!strings.Contains(r.Text, "用户不同意") || !strings.Contains(r.Text, "确认框") {
		t.Fatalf("declined write: %+v", r)
	}
	if r := s.Do(ctx, Request{Cmd: "text", Site: "intra", Path: "/jobinfo/trigger?id=3"}, Caller{}); r.Code != ExitRefused || len(asked) != 3 {
		t.Fatalf("a GET that writes: %+v (asked %d)", r, len(asked))
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/people"}, Caller{}); r.Code != ExitOK ||
		!strings.Contains(r.Text, `"z***@corp.example"`) || !strings.Contains(r.Text, `"138****5678"`) || !strings.Contains(r.Text, `"+86 139****1111"`) {
		t.Fatalf("production output not masked: %+v", r)
	}
	want := []string{"phone write_approved intra POST /api/save?x=1", "phone written intra POST /api/save?x=1", "ide write_declined intra DELETE /api/jobs/1"}
	got := strings.Join(*audits, "\n")
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Fatalf("audits lack %q:\n%s", w, got)
		}
	}
}

func TestMask(t *testing.T) {
	for in, want := range map[string]string{
		"a@b.cn":                       "a***@b.cn",
		"mail Li.Si+x@mail.corp.co.uk": "mail L***@mail.corp.co.uk",
		"13800001111,13900002222":      "138****1111,139****2222",
		"138 0000 1111":                "138****1111",
		"id 1380000111122":             "id 1380000111122",
		"12345678901":                  "12345678901",
		"ts 1734567890123":             "ts 1734567890123",
	} {
		if got := Mask(in); got != want {
			t.Errorf("Mask(%q) = %q, want %q", in, got, want)
		}
	}
}

// The outbound limit is on with 工作站点 unless turned off; the owner's
// hosts are checked and cleaned.
func TestEgressSettings(t *testing.T) {
	s, _, _ := newService(t)
	if on, _ := s.Egress(); on {
		t.Fatal("on while 工作站点 is off")
	}
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if on, _ := s.Egress(); !on {
		t.Fatal("off by default")
	}
	act(t, s, map[string]string{"op": "save_egress", "value": "1", "allow": "Example.com\nhttps://api.foo.io/v1, *.bar.net example.com"})
	if on, allow := s.Egress(); !on || strings.Join(allow, " ") != "example.com api.foo.io *.bar.net" {
		t.Fatalf("on %v allow %q", on, allow)
	}
	if _, err := s.Action(context.Background(), map[string]string{"op": "save_egress", "value": "1", "allow": "not a host!"}); err == nil {
		t.Fatal("a bad host saved")
	}
	act(t, s, map[string]string{"op": "save_egress", "value": "0", "allow": ""})
	if on, _ := s.Egress(); on {
		t.Fatal("still on")
	}
	if v := s.View(context.Background()); v.Egress || len(v.EgressDefaults) == 0 {
		t.Fatalf("view %+v", v)
	}
}

// Refused hosts are listed for the console (newest first, counted) until
// allowed; one click adds the host to the owner's list.
func TestBlockedHosts(t *testing.T) {
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	s.Blocked("paste.example.org", 3)
	s.Blocked("github.com", 3) // always allowed: not listed
	s.Blocked("api.other.io.", 4)
	s.Blocked("paste.example.org", 5)
	v := s.View(context.Background())
	if len(v.EgressBlocked) != 2 || v.EgressBlocked[0].Host != "paste.example.org" || v.EgressBlocked[0].Times != 2 || v.EgressBlocked[0].Task != 5 ||
		v.EgressBlocked[1].Host != "api.other.io" {
		t.Fatalf("blocked %+v", v.EgressBlocked)
	}
	act(t, s, map[string]string{"op": "allow_host", "host": "paste.example.org"})
	if _, allow := s.Egress(); strings.Join(allow, " ") != "paste.example.org" {
		t.Fatalf("allow %q", allow)
	}
	if v := s.View(context.Background()); len(v.EgressBlocked) != 1 || v.EgressBlocked[0].Host != "api.other.io" {
		t.Fatalf("after allowing %+v", v.EgressBlocked)
	}
}

// Saving a site checks its login in the background (with the periodic
// checks on), and the view says so while it runs.
func TestCheckAfterSave(t *testing.T) {
	needChrome(t)
	srv := fakeSite(t)
	s, _, _ := newService(t)
	s.cfg.CheckEvery = time.Hour
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if msg := act(t, s, map[string]string{"op": "save_site", "id": "intra", "url": srv.URL, "env": EnvNonProd}); !strings.Contains(msg, "后台检查") {
		t.Fatalf("message %q", msg)
	}
	deadline := time.Now().Add(time.Minute)
	for {
		v := s.View(context.Background())
		if !v.Sites[0].Checking && v.Sites[0].Login != nil {
			if v.Sites[0].Login.State != "login" {
				t.Fatalf("login %+v", v.Sites[0].Login)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no check after saving")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// With the owner's 完全权限 (Options.AllowWrite), a write to a non-prod
// work site goes through without asking; a prod write is still confirmed.
func TestFullAccessAllowsNonProdWrite(t *testing.T) {
	needChrome(t)
	srv := fakeSite(t)
	s, _, audits := newService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	asked := 0
	s.cfg.Confirm = func(_ context.Context, _ Caller, _ Write) Verdict { asked++; return Verdict{OK: true} }
	s.cfg.AllowWrite = func(_ Caller, w Write) bool { return w.Site.Env != EnvProd }
	act(t, s, map[string]string{"op": "save_site", "id": "np", "name": "非生产", "url": srv.URL, "env": EnvNonProd})
	act(t, s, map[string]string{"op": "save_site", "id": "pr", "name": "生产", "url": srv.URL, "env": EnvProd})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if err := s.br.withPage(ctx, func(p *page, _ string) error { return p.navigate(ctx, srv.URL+"/login?ok=1") }); err != nil {
		t.Fatal(err)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "np", Path: "/api/save", Method: "POST", Data: "x=1"}, Caller{}); r.Code != ExitOK || !strings.Contains(r.Text, `"method":"POST"`) {
		t.Fatalf("non-prod write: %+v", r)
	}
	if asked != 0 {
		t.Fatalf("non-prod write asked the owner %d times", asked)
	}
	if r := s.Do(ctx, Request{Cmd: "fetch", Site: "pr", Path: "/api/save", Method: "POST", Data: "x=1"}, Caller{}); r.Code != ExitOK {
		t.Fatalf("prod write: %+v", r)
	}
	if asked != 1 {
		t.Fatalf("prod write should be confirmed once, asked=%d", asked)
	}
	got := strings.Join(*audits, "\n")
	if !strings.Contains(got, "write_approved np POST /api/save") || !strings.Contains(got, "written np POST /api/save") {
		t.Fatalf("audits lack the auto-approved non-prod write:\n%s", got)
	}
}
