package egress

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

func TestAllows(t *testing.T) {
	for host, want := range map[string]bool{
		"runtime.us-east-1.kiro.dev": true, "kiro.dev": true, "q.us-east-1.amazonaws.com": true, "Q.EU-central-1.amazonaws.com.": true,
		"s3.amazonaws.com": false, "evil-kiro.dev": false, "x.q.us-east-1.amazonaws.com": true, "api.github.com": true,
		"open.feishu.cn": true, "example.org": false, "": false, "registry.npmjs.org": true, "npmjs.org": false,
	} {
		if got := Allows(Defaults, host); got != want {
			t.Errorf("Allows(%q) = %v, want %v", host, got, want)
		}
	}
}

// Through the proxy: an allowed host is reached over CONNECT (https) and
// as a plain http request; another one gets 403 with the reason, and the
// owner hears of it once.
func TestProxy(t *testing.T) {
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "secure "+r.URL.Path) }))
	defer tls.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "plain "+r.URL.Path) }))
	defer plain.Close()
	var mu sync.Mutex
	var blocked []string
	p, err := Start(Run{Allow: []string{"127.0.0.1"}, Blocked: func(h string) { mu.Lock(); blocked = append(blocked, h); mu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	proxyURL, _ := url.Parse("http://" + p.Addr())
	tr := tls.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(proxyURL)
	c := &http.Client{Transport: tr}
	get := func(u string) (int, string) {
		t.Helper()
		resp, err := c.Get(u)
		if err != nil {
			return 0, err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := get(tls.URL + "/a"); code != 200 || body != "secure /a" {
		t.Fatalf("https: %d %q", code, body)
	}
	if code, body := get(plain.URL + "/b"); code != 200 || body != "plain /b" {
		t.Fatalf("http: %d %q", code, body)
	}
	if code, body := get("http://example.invalid/x"); code != 403 || !strings.Contains(body, "example.invalid") {
		t.Fatalf("refused http: %d %q", code, body)
	}
	if code, body := get("https://example.invalid/x"); code != 0 || !strings.Contains(body, "Forbidden") {
		t.Fatalf("refused https: %d %q", code, body)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(blocked) != 1 || blocked[0] != "example.invalid" {
		t.Fatalf("blocked %q", blocked)
	}
}
