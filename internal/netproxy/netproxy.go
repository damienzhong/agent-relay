// Package netproxy reads the macOS system proxy (the one a proxy app such
// as Clash sets in 系统设置 → 网络 → 代理) and turns it into the proxy
// variables command line tools read. kiro-cli ignores the system proxy:
// without HTTPS_PROXY it connects directly and, from a network where
// Claude is not offered, lists no Claude model (P56). AgentRelay's
// executor processes, the setup page's kiro-cli calls and the health check
// all use System, so they take the same route.
//
// Only host and port are read; proxy passwords live in the keychain and
// never reach the variables or the logs.
package netproxy

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Settings is a proxy configuration. The zero value is no proxy.
type Settings struct {
	HTTP    string   // host:port of the proxy for http URLs, "" none
	HTTPS   string   // host:port of the proxy for https URLs, "" none
	NoProxy []string // NO_PROXY entries: host names, .suffixes, IPs, CIDRs
}

// alwaysDirect are reached without the proxy whatever the system lists.
var alwaysDirect = []string{"localhost", "127.0.0.1", "::1"}

// Empty reports whether no proxy is set.
func (s Settings) Empty() bool { return s.HTTP == "" && s.HTTPS == "" }

// noProxy is the NO_PROXY value: alwaysDirect, then the system's
// exceptions, without duplicates.
func (s Settings) noProxy() string {
	seen := map[string]bool{}
	var out []string
	for _, e := range append(append([]string(nil), alwaysDirect...), s.NoProxy...) {
		if e != "" && !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return strings.Join(out, ",")
}

// Vars are the environment variables for s, NAME=value, both spellings
// (curl reads only the lower-case http_proxy; others read either). None
// when s is empty.
func (s Settings) Vars() []string {
	if s.Empty() {
		return nil
	}
	var vs []string
	if s.HTTPS != "" {
		vs = append(vs, "HTTPS_PROXY=http://"+s.HTTPS, "https_proxy=http://"+s.HTTPS)
	}
	if s.HTTP != "" {
		vs = append(vs, "HTTP_PROXY=http://"+s.HTTP, "http_proxy=http://"+s.HTTP)
	}
	np := s.noProxy()
	return append(vs, "NO_PROXY="+np, "no_proxy="+np)
}

// For returns the proxy (host:port) an https connection to host goes
// through, "" for a direct connection.
func (s Settings) For(host string) string {
	if s.HTTPS == "" {
		return ""
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	ip, ipErr := netip.ParseAddr(host)
	for _, e := range append(append([]string(nil), alwaysDirect...), s.NoProxy...) {
		e = strings.ToLower(e)
		switch {
		case e == "*":
			return ""
		case strings.Contains(e, "/"):
			if p, err := netip.ParsePrefix(e); err == nil && ipErr == nil && p.Contains(ip) {
				return ""
			}
		case host == strings.TrimPrefix(e, "."):
			return ""
		case strings.HasSuffix(host, "."+strings.TrimPrefix(e, ".")):
			return ""
		}
	}
	return s.HTTPS
}

// Parse reads the output of `scutil --proxy`. A proxy is used only when
// its Enable key is 1 and its host and port are well formed. Automatic
// configuration (PAC) and SOCKS are not turned into variables.
func Parse(out string) Settings {
	keys := map[string]string{}
	var exceptions []string
	inList := false
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if inList {
			if line == "}" {
				inList = false
				continue
			}
			if _, v, ok := strings.Cut(line, " : "); ok {
				exceptions = append(exceptions, strings.TrimSpace(v))
			}
			continue
		}
		k, v, ok := strings.Cut(line, " : ")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "ExceptionsList" && strings.HasSuffix(v, "{") {
			inList = true
			continue
		}
		keys[k] = v
	}
	var s Settings
	s.HTTP = proxyAddr(keys, "HTTP")
	s.HTTPS = proxyAddr(keys, "HTTPS")
	if s.Empty() {
		return Settings{}
	}
	for _, e := range exceptions {
		if n := noProxyEntry(e); n != "" {
			s.NoProxy = append(s.NoProxy, n)
		}
	}
	return s
}

func proxyAddr(keys map[string]string, kind string) string {
	if keys[kind+"Enable"] != "1" {
		return ""
	}
	host, port := keys[kind+"Proxy"], keys[kind+"Port"]
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || !validHost(host) {
		return ""
	}
	return net.JoinHostPort(host, port)
}

func validHost(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return true
	}
	for _, r := range h {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// noProxyEntry turns one macOS exception into a NO_PROXY entry, "" when it
// has no equivalent: "*.local" and "*zhihu.com" become ".local" and
// "zhihu.com" (both match the domain and its subdomains), "10.*" and
// "192.168.*" become 10.0.0.0/8 and 192.168.0.0/16; "172.2*" and other
// wildcards inside a label are dropped.
func noProxyEntry(e string) string {
	e = strings.TrimSpace(e)
	if e == "" || len(e) > 253 {
		return ""
	}
	if _, err := netip.ParseAddr(e); err == nil {
		return e
	}
	if _, err := netip.ParsePrefix(e); err == nil {
		return e
	}
	if octets, ok := strings.CutSuffix(e, ".*"); ok {
		parts := strings.Split(octets, ".")
		if len(parts) >= 1 && len(parts) <= 3 {
			full := append(append([]string(nil), parts...), "0", "0", "0")[:4]
			if p, err := netip.ParsePrefix(strings.Join(full, ".") + "/" + strconv.Itoa(8*len(parts))); err == nil {
				return p.String()
			}
		}
	}
	e = strings.TrimPrefix(e, "*")
	if strings.Contains(e, "*") || e == "" || e == "." || !validHost(strings.TrimPrefix(e, ".")) {
		return ""
	}
	return strings.ToLower(e)
}

// scutil is the system tool that prints the proxy settings.
const scutil = "/usr/sbin/scutil"

// System returns the system proxy right now, the zero Settings when none
// is set or it cannot be read.
func System(ctx context.Context) Settings {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, scutil, "--proxy")
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		return Settings{}
	}
	return Parse(string(out))
}

// Manual is the proxy the owner typed in (控制台「网络代理」), for an owner
// whose proxy app only sets the variables in the terminal and leaves the
// system proxy off. addr is host:port or http://host:port; it carries
// both http and https. A user name or password, or another scheme
// (socks5://), is refused: passwords never reach the settings.
func Manual(addr string) (Settings, error) {
	v := strings.TrimSpace(addr)
	if i := strings.Index(v, "://"); i >= 0 {
		if !strings.EqualFold(v[:i], "http") {
			return Settings{}, errors.New("netproxy: only an http proxy")
		}
		v = v[i+3:]
	}
	v = strings.TrimSuffix(v, "/")
	if strings.ContainsAny(v, "@/?# ") {
		return Settings{}, errors.New("netproxy: host:port without a user name or path")
	}
	host, port, err := net.SplitHostPort(v)
	if err != nil || !validHost(host) {
		return Settings{}, errors.New("netproxy: not host:port")
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return Settings{}, errors.New("netproxy: bad port")
	}
	a := net.JoinHostPort(host, port)
	return Settings{HTTP: a, HTTPS: a}, nil
}

// Reachable reports whether something accepts connections at the proxy's
// address, within timeout.
func (s Settings) Reachable(ctx context.Context, timeout time.Duration) bool {
	addr := s.HTTPS
	if addr == "" {
		addr = s.HTTP
	}
	if addr == "" {
		return false
	}
	d := net.Dialer{Timeout: timeout}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
