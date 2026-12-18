// Package wt lets the AI reach the owner's work sites with the owner's
// login (控制台「工作站点」): the sites the owner registered, through a
// dedicated Chrome that keeps their logins (and logs in again by itself).
// Reads go through; a write waits for the owner's yes on the exact request.
// The AI runs `agentrelay wt …` (from a phone task or the Kiro IDE); the
// command asks the background over control.sock, so the AI never sees a
// cookie or a password. Accounts' passwords are in AgentRelay's secret
// file; the sites and accounts themselves in <data dir>/wt.json.
package wt

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/egress"
)

// ConfigFile is the sites and accounts file in the data directory.
const ConfigFile = "wt.json"

// Login kinds of an account: how a site that uses it is logged in to.
const (
	LoginOkta   = "okta"
	LoginGoogle = "google"
	LoginForm   = "form"   // LDAP and other user name / password forms
	LoginManual = "manual" // the owner logs in once on the computer; no password kept
	LoginNone   = "none"   // the site needs no login
)

// LoginKinds are the kinds the console offers, in its order.
var LoginKinds = []string{LoginOkta, LoginGoogle, LoginForm, LoginManual, LoginNone}

// Environments of a site.
const (
	EnvProd    = "prod"
	EnvNonProd = "nonprod"
)

// Account is a login the sites can share. Its password is in the secret
// file (SecretService, the account's ID), never here.
type Account struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Username string `json:"username,omitempty"`
	// LoginURL is where the login starts when the site does not send the
	// browser there itself (an Okta organisation, say); "" none.
	LoginURL string `json:"login_url,omitempty"`
	// TwoFactor is what the automatic login does on a one-time code page:
	// TwoFactorNone, TwoFactorAsk or TwoFactorTOTP (its secret is in the
	// secret file, otpService).
	TwoFactor string `json:"two_factor,omitempty"`
}

// Site is a work site the AI may reach.
type Site struct {
	// ID is what the AI names it by: `agentrelay wt text logs-qa`.
	ID   string `json:"id"`
	Name string `json:"name"`
	// URL is the site's address; the AI's paths are under its host.
	URL string `json:"url"`
	Env string `json:"env"`
	// Account is the ID of the account it logs in with; "" needs none.
	Account string `json:"account,omitempty"`
	// Check is the path whose page shows whether the login holds; "" is
	// URL itself.
	Check string `json:"check,omitempty"`
	// ReadPOST are paths whose POST only reads (a search, a query); a
	// trailing * matches the rest.
	ReadPOST []string `json:"read_post,omitempty"`
	// Hosts are more hosts of the site (an API on another subdomain).
	Hosts []string `json:"hosts,omitempty"`
	// Imported is when the owner last pasted curls for it (粘贴 curl 导入
	// 登录, ms); 0 never.
	Imported int64 `json:"imported,omitempty"`
	// Keep: visited in the background every KeepEvery so its login does
	// not run out for being idle (on with an import); KeepURLs are the
	// other hosts an import brought (its Okta), visited first.
	Keep     bool     `json:"keep,omitempty"`
	KeepURLs []string `json:"keep_urls,omitempty"`
	// Browser is where it is read: BrowserDedicated, BrowserEveryday or
	// BrowserCurl (no browser: the pasted request over HTTP).
	Browser string `json:"browser,omitempty"`
	// TokenAuth: a single-page app whose login is a token in the browser's
	// localStorage, sent as Authorization: Bearer, not a cookie. Only the
	// everyday Chrome can read it (the owner is logged in there). TokenKey
	// is the localStorage key; "" finds a JWT by itself.
	TokenAuth bool   `json:"token_auth,omitempty"`
	TokenKey  string `json:"token_key,omitempty"`
	// TokenImported is read only: a dedicated site whose 粘贴 curl 导入登录
	// kept an Authorization token (tokenService) before 粘贴 curl（不开浏览
	// 器）; migrateTokenSites makes it a BrowserCurl site.
	TokenImported bool `json:"token_imported,omitempty"`
}

// Config is the file.
type Config struct {
	Enabled  bool      `json:"enabled"`
	Accounts []Account `json:"accounts"`
	Sites    []Site    `json:"sites"`
	// EgressOff turns off the outbound limit of phone tasks
	// (internal/egress), which is on while 工作站点 is on.
	EgressOff bool `json:"egress_off,omitempty"`
	// EgressAllow are the hosts the owner added to egress.Defaults.
	EgressAllow []string `json:"egress_allow,omitempty"`
}

var egressRE = regexp.MustCompile(`^(\*\.)?[a-z0-9*]([a-z0-9*-]*[a-z0-9*])?(\.[a-z0-9*]([a-z0-9*-]*[a-z0-9*])?)+$`)

// Egress is the outbound limit of phone tasks: on while 工作站点 is on
// and the owner did not turn it off; allow the hosts the owner added.
func (s *Service) Egress() (on bool, allow []string) {
	c := s.st.get()
	return c.Enabled && !c.EgressOff, c.EgressAllow
}

// saveEgress sets the limit and the owner's hosts (one per line, or
// separated by commas or spaces).
func (s *Service) saveEgress(on bool, list string) error {
	var hosts []string
	seen := map[string]bool{}
	for _, h := range strings.FieldsFunc(list, func(r rune) bool { return r == '\n' || r == ',' || r == ' ' || r == '，' || r == '\t' }) {
		h = strings.ToLower(strings.TrimSpace(h))
		if u, err := url.Parse(h); err == nil && u.Host != "" {
			h = u.Hostname() // an address pasted whole
		}
		h = strings.TrimSuffix(h, ".")
		if h == "" || seen[h] {
			continue
		}
		if !egressRE.MatchString(h) {
			return ErrInvalid{"「" + h + "」不是一个域名（可以写 example.com，或 *.example.com）"}
		}
		seen[h] = true
		hosts = append(hosts, h)
	}
	return s.st.update(func(c *Config) error {
		c.EgressOff, c.EgressAllow = !on, hosts
		return nil
	})
}

var (
	idRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)
	hostRE = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?$`)
)

// ErrInvalid wraps the reasons a site or account is refused; the message
// is for the owner.
type ErrInvalid struct{ Text string }

func (e ErrInvalid) Error() string { return e.Text }

// Normalize checks a and returns it cleaned.
func (a Account) Normalize() (Account, error) {
	a.ID, a.Name = strings.TrimSpace(a.ID), strings.TrimSpace(a.Name)
	a.Username, a.LoginURL = strings.TrimSpace(a.Username), strings.TrimSpace(a.LoginURL)
	a.ID = slugID(a.ID, a.Name, a.Kind)
	switch {
	case !idRE.MatchString(a.ID):
		return a, ErrInvalid{"账号的代号只能用小写字母、数字、点、横线，最多 48 个字"}
	case a.Name == "":
		return a, ErrInvalid{"账号要有名称"}
	case !contains(LoginKinds, a.Kind):
		return a, ErrInvalid{"不认识的登录方式"}
	case a.TwoFactor != TwoFactorNone && a.TwoFactor != TwoFactorAsk && a.TwoFactor != TwoFactorTOTP:
		return a, ErrInvalid{"不认识的二次验证方式"}
	}
	if a.LoginURL != "" {
		u, err := siteURL(withScheme(a.LoginURL))
		if err != nil {
			return a, ErrInvalid{"登录地址不是一个网址，例如 https://公司.okta.com"}
		}
		a.LoginURL = u.String()
	}
	if a.Kind == LoginManual || a.Kind == LoginNone {
		a.Username, a.TwoFactor = "", TwoFactorNone
	}
	return a, nil
}

// Normalize checks s and returns it cleaned.
func (s Site) Normalize() (Site, error) {
	s.ID, s.Name, s.URL = strings.TrimSpace(s.ID), strings.TrimSpace(s.Name), strings.TrimSpace(s.URL)
	s.Account, s.Check = strings.TrimSpace(s.Account), strings.TrimSpace(s.Check)
	host := ""
	if u, err := siteURL(withScheme(s.URL)); err == nil {
		host = strings.Split(u.Hostname(), ".")[0]
	}
	s.ID = slugID(s.ID, s.Name, host)
	if !idRE.MatchString(s.ID) {
		return s, ErrInvalid{"站点的代号只能用小写字母、数字、点、横线，最多 48 个字"}
	}
	if s.Name == "" {
		s.Name = s.ID
	}
	u, err := siteURL(withScheme(s.URL))
	if err != nil {
		return s, ErrInvalid{"站点地址不是一个网址，例如 https://grafana.公司.com"}
	}
	s.URL = strings.TrimRight(u.String(), "/")
	if s.Env != EnvProd && s.Env != EnvNonProd {
		return s, ErrInvalid{"环境要选生产或非生产"}
	}
	if s.Browser != BrowserDedicated && s.Browser != BrowserEveryday && s.Browser != BrowserCurl {
		return s, ErrInvalid{"要选专用 Chrome、平时的 Chrome 或粘贴 curl（不开浏览器）"}
	}
	s.TokenKey = strings.TrimSpace(s.TokenKey)
	if !s.TokenAuth {
		s.TokenKey = ""
	}
	if s.Browser == BrowserEveryday {
		// Keep-alive is for an imported-cookie login in the dedicated
		// Chrome; the everyday Chrome's login is kept alive by the owner's
		// own use, so it never runs the background keep-alive. An imported
		// token is a dedicated-Chrome thing too.
		s.Keep = false
		s.TokenImported = false
	}
	if s.Browser == BrowserCurl {
		// The pasted request is the login: no account logs in by itself,
		// and the token is in it (no localStorage to read).
		s.Account, s.TokenAuth, s.TokenKey, s.TokenImported = "", false, "", false
	}
	if s.Check != "" && !strings.HasPrefix(s.Check, "/") {
		s.Check = "/" + s.Check
	}
	var paths []string
	for _, p := range s.ReadPOST {
		if p = strings.TrimSpace(p); p != "" {
			if !strings.HasPrefix(p, "/") {
				p = "/" + p
			}
			paths = append(paths, p)
		}
	}
	s.ReadPOST = paths
	var hosts []string
	for _, h := range s.Hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		if !hostRE.MatchString(h) {
			return s, ErrInvalid{"「" + h + "」不是一个域名"}
		}
		hosts = append(hosts, h)
	}
	s.Hosts = hosts
	return s, nil
}

func siteURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || !hostRE.MatchString(u.Host) {
		return nil, errors.New("wt: not a site URL")
	}
	u.RawQuery, u.Fragment = "", ""
	return u, nil
}

// Host is the site's own host (host:port as in its URL), lower case.
func (s Site) Host() string {
	u, err := url.Parse(s.URL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

// Owns reports whether host belongs to the site: its own or one of Hosts.
func (s Site) Owns(host string) bool {
	host = strings.ToLower(host)
	return host == s.Host() || contains(s.Hosts, host)
}

// Resolve turns the AI's path (or full address) into an address of the
// site; an address of a host the site does not own is refused.
func (s Site) Resolve(p string) (*url.URL, error) {
	base, err := url.Parse(s.URL)
	if err != nil {
		return nil, err
	}
	if p == "" {
		return base, nil
	}
	ref, err := url.Parse(p)
	if err != nil {
		return nil, ErrInvalid{"地址写得不对"}
	}
	if ref.User != nil {
		return nil, ErrInvalid{"地址里不能带账号密码"}
	}
	if ref.IsAbs() {
		if (ref.Scheme != "https" && ref.Scheme != "http") || !s.Owns(ref.Host) {
			return nil, ErrInvalid{"「" + ref.Host + "」不是站点 " + s.ID + " 登记的地址，不访问"}
		}
		return ref, nil
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
		if ref, err = url.Parse(p); err != nil {
			return nil, ErrInvalid{"地址写得不对"}
		}
	}
	return base.ResolveReference(ref), nil
}

// writeWords in a GET path make it a write (the design's list).
var writeWords = regexp.MustCompile(`(?i)(^|[/_.\-?=&])(delete|remove|trigger|kill|publish|rollback|release|restart|deploy|stop|start)([/_.\-?=&]|$)`)

// IsWrite reports whether method on u writes: any method but GET and HEAD
// unless the site lists its path as a read-only POST, and a GET whose path
// or query names a write.
func (s Site) IsWrite(method string, u *url.URL) bool {
	method = strings.ToUpper(method)
	switch method {
	case "GET", "HEAD":
		return writeWords.MatchString(u.EscapedPath()) || writeWords.MatchString(u.RawQuery)
	case "POST":
		for _, p := range s.ReadPOST {
			if pre, ok := strings.CutSuffix(p, "*"); ok && strings.HasPrefix(u.Path, pre) || u.Path == p {
				return false
			}
		}
	}
	return true
}

// Site returns the site with id.
func (c Config) Site(id string) (Site, bool) {
	for _, s := range c.Sites {
		if s.ID == id {
			return s, true
		}
	}
	return Site{}, false
}

// Account returns the account with id.
func (c Config) Account(id string) (Account, bool) {
	for _, a := range c.Accounts {
		if a.ID == id {
			return a, true
		}
	}
	return Account{}, false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// store keeps Config in memory and writes it atomically (0600).
type store struct {
	path string
	mu   sync.Mutex
	c    Config
}

func openStore(dir string) (*store, error) {
	st := &store{path: filepath.Join(dir, ConfigFile)}
	b, err := os.ReadFile(st.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, &st.c); err != nil {
			return nil, fmt.Errorf("wt: %s is damaged: %w", ConfigFile, err)
		}
	}
	return st, nil
}

func (st *store) get() Config {
	st.mu.Lock()
	defer st.mu.Unlock()
	return clone(st.c)
}

func (st *store) update(fn func(c *Config) error) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	c := clone(st.c)
	if err := fn(&c); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, st.path); err != nil {
		return err
	}
	st.c = c
	return nil
}

func clone(c Config) Config {
	b, _ := json.Marshal(c)
	var out Config
	_ = json.Unmarshal(b, &out)
	return out
}

// Hosts are the registered sites' host names (lower case, no port, the
// sites' extra hosts included, loopback addresses left out) when 工作站点
// is on; nil when it is off. The policy refuses network tools that name
// them (policy.WorkSites).
func (s *Service) Hosts() []string { return s.hostsOf(func(Site) bool { return true }) }

// NonProdHosts are the hosts of the registered non-prod sites, as Hosts:
// with the owner's 完全权限 the AI may reach them directly (the owner's own
// cookie in a curl), not only through agentrelay wt.
func (s *Service) NonProdHosts() []string {
	return s.hostsOf(func(st Site) bool { return st.Env != EnvProd })
}

func (s *Service) hostsOf(keep func(Site) bool) []string {
	c := s.st.get()
	if !c.Enabled {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	add := func(hostport string) {
		h := strings.ToLower(hostport)
		if host, _, err := net.SplitHostPort(h); err == nil {
			h = host
		}
		h = strings.Trim(h, "[]")
		if h == "" || seen[h] || h == "localhost" || strings.HasSuffix(h, ".localhost") {
			return
		}
		if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
			return
		}
		seen[h] = true
		out = append(out, h)
	}
	for _, st := range c.Sites {
		if !keep(st) {
			continue
		}
		add(st.Host())
		for _, h := range st.Hosts {
			add(h)
		}
	}
	return out
}

// SkillDir is the skill's directory (~/.kiro/skills/work-platforms).
func (s *Service) SkillDir() string { return filepath.Join(s.cfg.SkillsDir, SkillName) }

// ProfileDir is the dedicated Chrome's profile, where the logins are.
func (s *Service) ProfileDir() string { return s.br.Dir }

// Blocked is a host the outbound limit refused to a phone task.
type Blocked struct {
	Host  string `json:"host"`
	Task  int64  `json:"task"` // the task number of the last refusal
	At    int64  `json:"at"`   // ms, the last refusal
	Times int    `json:"times"`
}

// maxBlocked bounds the hosts the console lists.
const maxBlocked = 20

// Blocked records that the outbound limit refused host to task (once per
// run, egress.Run.Blocked), for the console's list: the owner allows it
// there with one click. Kept in memory; the records page has them all.
func (s *Service) Blocked(host string, task int64) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UnixMilli()
	for i, b := range s.blocked {
		if b.Host == host {
			b.Task, b.At, b.Times = task, now, b.Times+1
			s.blocked = append(append([]Blocked{b}, s.blocked[:i]...), s.blocked[i+1:]...)
			return
		}
	}
	s.blocked = append([]Blocked{{Host: host, Task: task, At: now, Times: 1}}, s.blocked...)
	if len(s.blocked) > maxBlocked {
		s.blocked = s.blocked[:maxBlocked]
	}
}

// recentBlocked are the refused hosts not allowed since, newest first.
func (s *Service) recentBlocked(allow []string) []Blocked {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Blocked{}
	for _, b := range s.blocked {
		if !egress.Allows(egress.Defaults, b.Host) && !egress.Allows(allow, b.Host) {
			out = append(out, b)
		}
	}
	return out
}

// allowHost adds host to the owner's hosts.
func (s *Service) allowHost(host string) error {
	c := s.st.get()
	list := strings.Join(append(append([]string(nil), c.EgressAllow...), host), "\n")
	return s.saveEgress(!c.EgressOff, list)
}

// withScheme adds the scheme the owner left out: zsl.okta.com is
// https://zsl.okta.com; a site on this Mac (localhost, 127.x, [::1]) is
// http://. A value with a scheme is kept as it is (siteURL checks it).
func withScheme(raw string) string {
	if raw == "" || strings.Contains(raw, "://") {
		return raw
	}
	host := raw
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" || strings.HasPrefix(host, "127.") || host == "::1" {
		return "http://" + raw
	}
	return "https://" + raw
}

// slugID makes the 代号 the owner typed fit idRE: lower case, spaces and
// underscores become "-", other characters go. Typed empty (or nothing
// left, a Chinese name), it comes from name, then from fallback (the login
// kind, the site's host name).
func slugID(id string, from ...string) string {
	for _, v := range append([]string{id}, from...) {
		var b strings.Builder
		dash := false
		for _, r := range strings.ToLower(strings.TrimSpace(v)) {
			switch {
			case r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.':
				b.WriteRune(r)
				dash = false
			case r == '-' || r == '_' || r == ' ' || r == '/':
				if !dash && b.Len() > 0 {
					b.WriteByte('-')
					dash = true
				}
			}
		}
		out := strings.Trim(b.String(), "-.")
		if len(out) > 48 {
			out = strings.Trim(out[:48], "-.")
		}
		if out != "" {
			return out
		}
	}
	return ""
}
