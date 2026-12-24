// Package egress is the outbound limit of phone tasks (工作站点「外发限制」):
// while 工作站点 is on, a phone task's processes get an HTTP proxy of
// their own on 127.0.0.1 (HTTPS_PROXY and HTTP_PROXY) that lets
// through only the hosts on a list — the AI services, Lark, GitHub, the
// package registries, the task's own git remotes and what the owner
// added — and refuses the rest, so what the AI read on a work site does
// not leave the Mac by an address it was talked into. Allowed traffic
// goes on the way the run would have gone without it (the system proxy,
// or directly).
//
// It works through the proxy variables, which a program may ignore; the
// policy refuses the usual ways of turning them off (policy.WorkSites).
package egress

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/netproxy"
)

// Defaults are the hosts a phone task may always reach: a name allows
// itself and its subdomains; a * stands for one label (a region).
var Defaults = []string{
	// Kiro: its model service, sign-in and updates.
	"kiro.dev", "q.*.amazonaws.com", "codewhisperer.*.amazonaws.com", "oidc.*.amazonaws.com",
	"portal.sso.*.amazonaws.com", "client-telemetry.*.amazonaws.com", "cognito-identity.*.amazonaws.com",
	"sts.amazonaws.com", "awsapps.com",
	// Codex.
	"openai.com", "chatgpt.com",
	// Lark / Feishu.
	"larksuite.com", "feishu.cn", "larkoffice.com", "larksuitecdn.com", "feishucdn.com",
	// GitHub.
	"github.com", "githubusercontent.com", "githubassets.com", "ghcr.io",
	// Package registries.
	"registry.npmjs.org", "registry.yarnpkg.com", "registry.npmmirror.com", "pypi.org", "files.pythonhosted.org",
	"proxy.golang.org", "sum.golang.org", "goproxy.cn", "goproxy.io", "crates.io", "static.crates.io", "index.crates.io",
	"rubygems.org", "repo.maven.apache.org", "repo1.maven.org", "plugins.gradle.org", "services.gradle.org",
	"pub.dev", "cdn.cocoapods.org", "formulae.brew.sh",
}

// Allows reports whether host (no port) is on list.
func Allows(list []string, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return false
	}
	for _, p := range list {
		if match(strings.ToLower(strings.TrimSpace(p)), host) {
			return true
		}
	}
	return false
}

// match: pattern p (labels, * one label) is host or a parent of it.
func match(p, host string) bool {
	p = strings.TrimPrefix(strings.TrimPrefix(p, "*."), ".")
	if p == "" {
		return false
	}
	pl, hl := strings.Split(p, "."), strings.Split(host, ".")
	if len(hl) < len(pl) {
		return false
	}
	hl = hl[len(hl)-len(pl):]
	for i := range pl {
		if pl[i] != "*" && pl[i] != hl[i] {
			return false
		}
	}
	return true
}

// Run is one proxy for one run.
type Run struct {
	// Allow are the hosts it lets through (Defaults and the rest).
	Allow []string
	// Upstream is how allowed traffic goes on: the run's proxy settings
	// (the system proxy; empty: directly).
	Upstream netproxy.Settings
	// Blocked hears of each refused host, once per host.
	Blocked func(host string)
	Logf    func(format string, args ...any)
}

// Proxy is a started Run.
type Proxy struct {
	run  Run
	ln   net.Listener
	srv  *http.Server
	mu   sync.Mutex
	told map[string]bool
	wg   sync.WaitGroup
	ctx  context.Context
	stop context.CancelFunc
}

// Start listens on 127.0.0.1 (a port the system picks).
func Start(r Run) (*Proxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("egress: listen: %w", err)
	}
	ctx, stop := context.WithCancel(context.Background())
	p := &Proxy{run: r, ln: ln, told: map[string]bool{}, ctx: ctx, stop: stop}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		_ = p.srv.Serve(ln)
	}()
	return p, nil
}

// Addr is host:port of the proxy.
func (p *Proxy) Addr() string { return p.ln.Addr().String() }

// Settings are the run's proxy settings through p: everything but this
// Mac itself goes to it.
func (p *Proxy) Settings() netproxy.Settings {
	return netproxy.Settings{HTTP: p.Addr(), HTTPS: p.Addr()}
}

// Close stops the proxy and its tunnels.
func (p *Proxy) Close() {
	p.stop()
	_ = p.srv.Close()
	p.wg.Wait()
}

func (p *Proxy) logf(format string, args ...any) {
	if p.run.Logf != nil {
		p.run.Logf(format, args...)
	}
}

// refuse answers 403 with the reason, for the AI.
func (p *Proxy) refuse(w http.ResponseWriter, host string) {
	p.mu.Lock()
	first := !p.told[host]
	p.told[host] = true
	p.mu.Unlock()
	if first {
		p.logf("egress: refused %s", host)
		if p.run.Blocked != nil {
			p.run.Blocked(host)
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	io.WriteString(w, "AgentRelay 外发限制：手机任务不能连 "+host+"（不在能连的网站名单里）。"+
		"要访问工作站点请用 agentrelay wt；确实需要这个网站，请用户在 AgentRelay 控制台「工作站点」的「手机任务能连的网站」里加上。\n")
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.tunnel(w, r)
		return
	}
	if !r.URL.IsAbs() || (r.URL.Scheme != "http" && r.URL.Scheme != "https") {
		http.Error(w, "egress: not a proxy request", http.StatusBadRequest)
		return
	}
	host := r.URL.Hostname()
	if !Allows(p.run.Allow, host) {
		p.refuse(w, host)
		return
	}
	out := r.Clone(r.Context())
	out.RequestURI = ""
	for _, h := range []string{"Proxy-Authorization", "Proxy-Connection", "Connection", "Keep-Alive", "Te", "Trailer", "Upgrade"} {
		out.Header.Del(h)
	}
	t := &http.Transport{Proxy: p.upstream, ResponseHeaderTimeout: 2 * time.Minute}
	defer t.CloseIdleConnections()
	resp, err := t.RoundTrip(out)
	if err != nil {
		http.Error(w, "egress: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (p *Proxy) upstream(r *http.Request) (*url.URL, error) {
	s := p.run.Upstream
	via := s.HTTPS
	if r.URL.Scheme == "http" {
		via = s.HTTP
	}
	if via == "" || (netproxy.Settings{HTTPS: via, NoProxy: s.NoProxy}).For(r.URL.Hostname()) == "" {
		return nil, nil // directly, or an exception of the system proxy
	}
	return &url.URL{Scheme: "http", Host: via}, nil
}

// tunnel is CONNECT host:port: refused off the list, otherwise a TCP
// tunnel the way the run would have connected.
func (p *Proxy) tunnel(w http.ResponseWriter, r *http.Request) {
	addr := r.Host
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host, addr = addr, net.JoinHostPort(addr, "443")
	}
	if !Allows(p.run.Allow, host) {
		p.refuse(w, host)
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, 30*time.Second)
	up, err := netproxy.Dial(ctx, p.run.Upstream, addr)
	cancel()
	if err != nil {
		http.Error(w, "egress: "+err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		up.Close()
		http.Error(w, "egress: no tunnel", http.StatusInternalServerError)
		return
	}
	down, buf, err := hj.Hijack()
	if err != nil {
		up.Close()
		return
	}
	if _, err := io.WriteString(down, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		up.Close()
		down.Close()
		return
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		pipe(p.ctx, down, up, buf.Reader)
	}()
}

// pipe copies both ways until either side ends or ctx does.
func pipe(ctx context.Context, down, up net.Conn, pending io.Reader) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(up, io.MultiReader(pending, down))
		closeWrite(up)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(down, up)
		closeWrite(down)
		done <- struct{}{}
	}()
	select {
	case <-done:
		select {
		case <-done:
		case <-time.After(30 * time.Second):
		case <-ctx.Done():
		}
	case <-ctx.Done():
	}
	down.Close()
	up.Close()
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}
