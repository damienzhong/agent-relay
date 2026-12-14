package wt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/netproxy"
)

// Exit codes of `agentrelay wt` (the design's, plus usage and off).
const (
	ExitOK          = 0
	ExitUsage       = 2 // a bad command, or a site that is not registered
	ExitRefused     = 3 // not allowed: a write (first phase), an address of another host
	ExitLogin       = 4 // the login does not hold
	ExitBrowser     = 5 // Chrome could not be started
	ExitUnreachable = 6 // the site does not answer (VPN, DNS)
	ExitOff         = 7 // 工作站点 is turned off
)

// Request is one `agentrelay wt` command.
type Request struct {
	Cmd     string   `json:"cmd"` // sites, status, text, shot, fetch
	Site    string   `json:"site,omitempty"`
	Sites   []string `json:"sites,omitempty"` // status
	Path    string   `json:"path,omitempty"`
	Method  string   `json:"method,omitempty"`
	Data    string   `json:"data,omitempty"`
	Headers []string `json:"headers,omitempty"` // "Name: value"
	Full    bool     `json:"full,omitempty"`
}

// Reply is what the command prints and exits with.
type Reply struct {
	Code int    `json:"code"`
	Text string `json:"text"`
	// File is a screenshot's path.
	File string `json:"file,omitempty"`
}

// SecretStore keeps the accounts' passwords (AgentRelay's secret file).
type SecretStore interface {
	Get(service, account string) (string, error)
	Set(service, account, value string) error
	Delete(service, account string) error
}

// secretService is the secret file's service of the accounts' passwords.
const secretService = "agentrelay-wt"

// Audit records an access (task.Store.AppendAudit, wrapped by the app).
type Audit func(ctx context.Context, target, decision, from string)

// Options wire a Service.
type Options struct {
	DataDir    string // the data directory: wt.json and the Chrome profile
	Home       string
	Executable string // agentrelay, for the skill
	ShotsDir   string // where screenshots go; "" is ~/Library/Caches/AgentRelay/wt-shots
	Secrets    SecretStore
	Audit      Audit
	Proxy      func(ctx context.Context) netproxy.Settings
	Chrome     string // the Chrome executable; "" finds it
	// SkillsDir is where the skill goes; "" is ~/.kiro/skills.
	SkillsDir string
	Logf      func(format string, args ...any)
}

// Service is safe for concurrent use.
type Service struct {
	cfg Options
	st  *store
	br  *Browser

	mu     sync.Mutex
	checks map[string]Check
}

// Check is the last login check of a site.
type Check struct {
	State string `json:"state"` // ok, login, unreachable, failed
	Text  string `json:"text"`
	At    int64  `json:"at"` // ms
}

// New opens the configuration.
func New(cfg Options) (*Service, error) {
	if cfg.DataDir == "" || cfg.Home == "" {
		return nil, errors.New("wt: DataDir and Home are required")
	}
	if cfg.ShotsDir == "" {
		cfg.ShotsDir = filepath.Join(cfg.Home, "Library", "Caches", "AgentRelay", "wt-shots")
	}
	if cfg.SkillsDir == "" {
		cfg.SkillsDir = filepath.Join(cfg.Home, ".kiro", "skills")
	}
	if cfg.Chrome == "" {
		cfg.Chrome = FindChrome(cfg.Home)
	}
	st, err := openStore(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, st: st, checks: map[string]Check{},
		br: &Browser{Bin: cfg.Chrome, Dir: filepath.Join(cfg.DataDir, "wt-chrome"), IdleAfter: 10 * time.Minute,
			HeadedFor: 20 * time.Minute, Logf: cfg.Logf}}
	return s, nil
}

// Close stops the dedicated Chrome.
func (s *Service) Close() { s.br.Close() }

func (s *Service) logf(format string, args ...any) {
	if s.cfg.Logf != nil {
		s.cfg.Logf(format, args...)
	}
}

// ShotsDir is where screenshots go (attachments may send from there).
func (s *Service) ShotsDir() string { return s.cfg.ShotsDir }

// Enabled reports whether 工作站点 is on.
func (s *Service) Enabled() bool { return s.st.get().Enabled }

func (s *Service) audit(ctx context.Context, from, target, decision string) {
	if s.cfg.Audit != nil {
		s.cfg.Audit(ctx, target, decision, from)
	}
}

// Do runs a command; phone says it came from a phone task.
func (s *Service) Do(ctx context.Context, req Request, phone bool) Reply {
	from := "ide"
	if phone {
		from = "phone"
	}
	c := s.st.get()
	if !c.Enabled {
		return Reply{Code: ExitOff, Text: "「工作站点」没有打开：请主人在 AgentRelay 控制台的「工作站点」里打开。"}
	}
	switch req.Cmd {
	case "sites":
		return Reply{Text: sitesText(c)}
	case "status":
		return s.status(ctx, c, req.Sites, from)
	case "text", "shot", "fetch":
	default:
		return Reply{Code: ExitUsage, Text: "不认识的命令：" + req.Cmd}
	}
	site, ok := c.Site(req.Site)
	if !ok {
		return Reply{Code: ExitUsage, Text: "没有登记站点「" + req.Site + "」。登记过的站点：\n" + sitesText(c)}
	}
	u, err := site.Resolve(req.Path)
	if err != nil {
		s.audit(ctx, from, site.ID+" "+req.Path, "refused")
		return Reply{Code: ExitRefused, Text: err.Error()}
	}
	method := strings.ToUpper(req.Method)
	if method == "" {
		method = "GET"
	}
	if req.Cmd != "fetch" {
		method = "GET"
	}
	target := site.ID + " " + method + " " + u.RequestURI()
	if site.IsWrite(method, u) {
		s.audit(ctx, from, target, "refused")
		return Reply{Code: ExitRefused, Text: "这是写操作（" + method + " " + u.Path + "），现在只支持读。要做这一步，请告诉主人具体要发的请求，由主人自己操作。"}
	}
	var r Reply
	switch req.Cmd {
	case "text":
		r = s.text(ctx, site, u)
	case "shot":
		r = s.shot(ctx, site, u, req.Full)
	case "fetch":
		r = s.fetch(ctx, site, u, method, req)
	}
	s.audit(ctx, from, target, outcome(r.Code))
	return r
}

func outcome(code int) string {
	switch code {
	case ExitOK:
		return "read"
	case ExitLogin:
		return "login_needed"
	case ExitUnreachable:
		return "unreachable"
	case ExitRefused:
		return "refused"
	}
	return "failed"
}

func sitesText(c Config) string {
	if len(c.Sites) == 0 {
		return "还没有登记站点。"
	}
	var b strings.Builder
	for _, st := range c.Sites {
		env := "非生产"
		if st.Env == EnvProd {
			env = "生产"
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", st.ID, env, st.Name, st.URL)
	}
	return strings.TrimRight(b.String(), "\n")
}

// failure turns a browser error into a reply.
func failure(err error) Reply {
	var un ErrUnreachable
	switch {
	case errors.Is(err, ErrNoChrome):
		return Reply{Code: ExitBrowser, Text: "这台电脑没有装 Google Chrome，请主人先安装。"}
	case errors.As(err, &un):
		return Reply{Code: ExitUnreachable, Text: "访问不到（" + un.Text + "），多半是没连 VPN 或内网 DNS。"}
	case strings.Contains(err.Error(), "start Chrome") || strings.Contains(err.Error(), "DevTools") || strings.Contains(err.Error(), "Chrome quit"):
		return Reply{Code: ExitBrowser, Text: "专用 Chrome 没能启动：" + err.Error()}
	}
	return Reply{Code: ExitBrowser, Text: "出错了：" + err.Error()}
}

// loginNeeded tells whether the page left the site or asks for a password.
func loginNeeded(site Site, st pageState) (bool, string) {
	u, err := url.Parse(st.Href)
	if err != nil {
		return true, st.Href
	}
	if !site.Owns(u.Host) {
		return true, "跳到了 " + u.Host
	}
	if st.Password {
		return true, "页面要输入密码"
	}
	return false, ""
}

func loginReply(site Site, why string) Reply {
	return Reply{Code: ExitLogin, Text: "站点 " + site.ID + " 需要登录（" + why + "）。请主人在 AgentRelay 控制台「工作站点」里点这个站点的「在电脑上登录一次」。"}
}

func (s *Service) text(ctx context.Context, site Site, u *url.URL) Reply {
	var r Reply
	err := s.br.withPage(ctx, func(p *page, _ string) error {
		if err := p.navigate(ctx, u.String()); err != nil {
			return err
		}
		st, err := p.state(ctx)
		if err != nil {
			return err
		}
		if need, why := loginNeeded(site, st); need {
			r = loginReply(site, why)
			return nil
		}
		text, err := p.text(ctx)
		if err != nil {
			return err
		}
		r = Reply{Text: "# " + st.Title + "\n" + st.Href + "\n\n" + text}
		return nil
	})
	if err != nil {
		return failure(err)
	}
	return r
}

// shotKeep is how long screenshots are kept.
const shotKeep = 7 * 24 * time.Hour

func (s *Service) shot(ctx context.Context, site Site, u *url.URL, full bool) Reply {
	var r Reply
	err := s.br.withPage(ctx, func(p *page, _ string) error {
		if err := p.navigate(ctx, u.String()); err != nil {
			return err
		}
		st, err := p.state(ctx)
		if err != nil {
			return err
		}
		need, why := loginNeeded(site, st)
		img, err := p.screenshot(ctx, full)
		if err != nil {
			return err
		}
		file, err := s.saveShot(site.ID, img)
		if err != nil {
			return err
		}
		if need {
			r = loginReply(site, why)
			r.File = file
			r.Text += "\n登录页的截图：" + file
			return nil
		}
		r = Reply{File: file, Text: file}
		return nil
	})
	if err != nil {
		return failure(err)
	}
	return r
}

func (s *Service) saveShot(id string, img []byte) (string, error) {
	if err := os.MkdirAll(s.cfg.ShotsDir, 0o700); err != nil {
		return "", err
	}
	if es, err := os.ReadDir(s.cfg.ShotsDir); err == nil {
		for _, e := range es {
			if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && time.Since(fi.ModTime()) > shotKeep {
				_ = os.Remove(filepath.Join(s.cfg.ShotsDir, e.Name()))
			}
		}
	}
	name := id + "-" + time.Now().Format("20060102-150405.000") + ".jpg"
	path := filepath.Join(s.cfg.ShotsDir, strings.ReplaceAll(name, ":", ""))
	return path, os.WriteFile(path, img, 0o600)
}

// maxBody bounds a fetched body.
const maxBody = 2 << 20

func (s *Service) fetch(ctx context.Context, site Site, u *url.URL, method string, req Request) Reply {
	var cookies []*http.Cookie
	var ua string
	err := s.br.withPage(ctx, func(p *page, agent string) error {
		var err error
		cookies, err = p.cookies(ctx, u.String())
		ua = agent
		return err
	})
	if err != nil {
		return failure(err)
	}
	var body io.Reader
	if req.Data != "" {
		body = strings.NewReader(req.Data)
	}
	hr, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return Reply{Code: ExitUsage, Text: "请求写得不对：" + err.Error()}
	}
	for _, h := range req.Headers {
		k, v, ok := strings.Cut(h, ":")
		if !ok || strings.TrimSpace(k) == "" {
			return Reply{Code: ExitUsage, Text: "请求头要写成「名字: 值」：" + h}
		}
		if strings.EqualFold(strings.TrimSpace(k), "Cookie") {
			return Reply{Code: ExitRefused, Text: "不能自己带 Cookie，登录态由 wt 提供"}
		}
		hr.Header.Add(strings.TrimSpace(k), strings.TrimSpace(v))
	}
	if req.Data != "" && hr.Header.Get("Content-Type") == "" {
		ct := "application/x-www-form-urlencoded"
		if t := strings.TrimSpace(req.Data); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			ct = "application/json"
		}
		hr.Header.Set("Content-Type", ct)
	}
	if ua != "" {
		hr.Header.Set("User-Agent", ua)
	}
	for _, c := range cookies {
		hr.AddCookie(c)
	}
	var left string
	client := &http.Client{Timeout: 60 * time.Second, Transport: s.transport(ctx),
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if !site.Owns(r.URL.Host) {
				left = r.URL.Host
				return http.ErrUseLastResponse
			}
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return nil
		}}
	resp, err := client.Do(hr)
	if err != nil {
		return Reply{Code: ExitUnreachable, Text: "访问不到：" + shortErr(err) + "（多半是没连 VPN 或内网 DNS）"}
	}
	defer resp.Body.Close()
	if left != "" {
		return loginReply(site, "跳到了 "+left)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return loginReply(site, "接口回了 401")
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	more := ""
	if len(b) > maxBody {
		b, more = b[:maxBody], "\n…（内容太长，后面没有取）"
	}
	head := fmt.Sprintf("HTTP %d %s\n", resp.StatusCode, resp.Header.Get("Content-Type"))
	if !utf8Text(b) {
		return Reply{Text: head + fmt.Sprintf("（不是文本，%d 字节，没有显示）", len(b))}
	}
	return Reply{Text: head + "\n" + string(b) + more}
}

func (s *Service) transport(ctx context.Context) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if s.cfg.Proxy != nil {
		p := s.cfg.Proxy(ctx)
		t.Proxy = func(r *http.Request) (*url.URL, error) {
			if via := p.For(r.URL.Hostname()); via != "" {
				return &url.URL{Scheme: "http", Host: via}, nil
			}
			return nil, nil
		}
	}
	return t
}

func utf8Text(b []byte) bool {
	return !bytes.ContainsRune(b, 0) && strings.ToValidUTF8(string(b), "\uFFFD") == string(b)
}

func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 && i+2 < len(s) {
		s = s[i+2:]
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

// status checks the logins of ids (every site when none).
func (s *Service) status(ctx context.Context, c Config, ids []string, from string) Reply {
	if len(ids) == 0 {
		for _, st := range c.Sites {
			ids = append(ids, st.ID)
		}
	}
	var b strings.Builder
	code := ExitOK
	for _, id := range ids {
		site, ok := c.Site(id)
		if !ok {
			fmt.Fprintf(&b, "%s\t没有登记\n", id)
			code = ExitUsage
			continue
		}
		ch := s.check(ctx, site)
		fmt.Fprintf(&b, "%s\t%s\n", id, ch.Text)
		if ch.State != "ok" && code == ExitOK {
			code = ExitLogin
		}
	}
	s.audit(ctx, from, "status "+strings.Join(ids, ","), "read")
	return Reply{Code: code, Text: strings.TrimRight(b.String(), "\n")}
}

// check opens the site's check page and records whether the login holds.
func (s *Service) check(ctx context.Context, site Site) Check {
	ch := Check{At: time.Now().UnixMilli()}
	u, err := site.Resolve(site.Check)
	if err != nil {
		ch.State, ch.Text = "failed", err.Error()
	} else if err := s.br.withPage(ctx, func(p *page, _ string) error {
		if err := p.navigate(ctx, u.String()); err != nil {
			return err
		}
		st, err := p.state(ctx)
		if err != nil {
			return err
		}
		if need, why := loginNeeded(site, st); need {
			ch.State, ch.Text = "login", "需要登录（"+why+"）"
		} else {
			ch.State, ch.Text = "ok", "已登录"
		}
		return nil
	}); err != nil {
		r := failure(err)
		ch.State, ch.Text = "failed", r.Text
		if r.Code == ExitUnreachable {
			ch.State = "unreachable"
		}
	}
	s.mu.Lock()
	s.checks[site.ID] = ch
	s.mu.Unlock()
	return ch
}

func (s *Service) lastChecks() map[string]Check {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]Check, len(s.checks))
	for k, v := range s.checks {
		out[k] = v
	}
	return out
}

func sortedIDs(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
