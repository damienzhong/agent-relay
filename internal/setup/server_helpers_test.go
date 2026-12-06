package setup

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// page is a browser on the setup page: the server, the session cookie and
// the anti-forgery token.
type page struct {
	t      *testing.T
	f      *fixture
	srv    *Server
	cookie *http.Cookie
	csrf   string
}

func newPage(t *testing.T, f *fixture) *page {
	t.Helper()
	srv, err := Listen(f.svc, ServerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return &page{t: t, f: f, srv: srv}
}

func (p *page) origin() string { return "http://" + p.srv.Addr() }

// ticket issues a ticket the way control.sock does and returns the
// fragment.
func (p *page) ticket() string {
	p.t.Helper()
	u, err := p.srv.IssueTicket()
	if err != nil {
		p.t.Fatal(err)
	}
	prefix := p.origin() + "/setup#"
	if !strings.HasPrefix(u, prefix) {
		p.t.Fatalf("ticket URL %q", u)
	}
	return strings.TrimPrefix(u, prefix)
}

type reqOpt func(r *http.Request)

func withHost(h string) reqOpt   { return func(r *http.Request) { r.Host = h } }
func withOrigin(o string) reqOpt { return func(r *http.Request) { setOrDel(r.Header, "Origin", o) } }
func withCSRF(c string) reqOpt   { return func(r *http.Request) { setOrDel(r.Header, CSRFHeader, c) } }
func withType(ct string) reqOpt {
	return func(r *http.Request) { setOrDel(r.Header, "Content-Type", ct) }
}
func withFetchSite(s string) reqOpt {
	return func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", s) }
}
func withCookie(c *http.Cookie) reqOpt {
	return func(r *http.Request) { r.Header.Del("Cookie"); r.AddCookie(c) }
}

func setOrDel(h http.Header, k, v string) {
	if v == "" {
		h.Del(k)
		return
	}
	h.Set(k, v)
}

// do sends a request like the page's fetch: same origin, JSON, the
// session cookie and the token; opts change that.
func (p *page) do(method, path string, body any, opts ...reqOpt) (*http.Response, []byte) {
	p.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			p.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, p.origin()+path, rd)
	if err != nil {
		p.t.Fatal(err)
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Origin", p.origin())
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if p.csrf != "" {
			req.Header.Set(CSRFHeader, p.csrf)
		}
	}
	if p.cookie != nil {
		req.AddCookie(p.cookie)
	}
	for _, o := range opts {
		o(req)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

// open trades a fresh ticket for a session, as the page does on load.
func (p *page) open() {
	p.t.Helper()
	resp, b := p.do(http.MethodPost, "/api/session", map[string]string{"ticket": p.ticket()})
	if resp.StatusCode != http.StatusOK {
		p.t.Fatalf("exchange: %d %s", resp.StatusCode, b)
	}
	for _, c := range resp.Cookies() {
		if c.Name == SessionCookie {
			p.cookie = c
		}
	}
	var out struct{ CSRF string }
	if err := json.Unmarshal(b, &out); err != nil || out.CSRF == "" || p.cookie == nil {
		p.t.Fatalf("exchange answer %s cookie %v", b, p.cookie)
	}
	p.csrf = out.CSRF
}

// state is GET /api/state.
func (p *page) state() (View, []byte) {
	p.t.Helper()
	resp, b := p.do(http.MethodGet, "/api/state", nil)
	if resp.StatusCode != http.StatusOK {
		p.t.Fatalf("state: %d %s", resp.StatusCode, b)
	}
	var v View
	if err := json.Unmarshal(b, &v); err != nil {
		p.t.Fatal(err)
	}
	return v, b
}

// action posts an action and returns the answer's error text.
func (p *page) action(a ActionRequest) string {
	p.t.Helper()
	resp, b := p.do(http.MethodPost, "/api/action", a)
	if resp.StatusCode != http.StatusOK {
		p.t.Fatalf("action %+v: %d %s", a, resp.StatusCode, b)
	}
	var out struct{ Error string }
	_ = json.Unmarshal(b, &out)
	p.f.wait()
	return out.Error
}
