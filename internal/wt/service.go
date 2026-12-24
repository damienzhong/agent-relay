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
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/netproxy"
	"agentrelay/internal/redact"
)

// Exit codes of `agentrelay wt` (the design's, plus usage and off).
const (
	ExitOK          = 0
	ExitUsage       = 2 // a bad command, or a site that is not registered
	ExitRefused     = 3 // not allowed: a write the owner did not agree to, an address of another host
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

// Caller is who runs a command: a phone task's process (Phone, PID the
// process on control.sock) or anything else on this Mac (the Kiro IDE).
type Caller struct {
	Phone bool
	PID   int
}

func (c Caller) from() string {
	if c.Phone {
		return "phone"
	}
	return "ide"
}

// Write is a write request as wt will send it, for the owner's yes: the
// confirmation shows this, not what the AI says about it.
type Write struct {
	Site    Site
	Method  string
	URL     string
	Headers []string
	Body    string
}

// ConfirmPrefix starts a write's Summary; the approval card draws what
// follows (internal/card).
const ConfirmPrefix = "工作站点写操作："

// maxConfirmBody bounds the request body a confirmation shows.
const maxConfirmBody = 800

// Summary is the write in words, credentials screened: the site and its
// environment, the method and full address, the headers the AI added and
// the body.
func (w Write) Summary() string {
	env := "非生产"
	if w.Site.Env == EnvProd {
		env = "生产"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s（%s）· %s\n%s %s", ConfirmPrefix, w.Site.Name, w.Site.ID, env, w.Method, redact.Screen(w.URL))
	if len(w.Headers) > 0 {
		b.WriteString("\n请求头：" + redact.Screen(strings.Join(w.Headers, "；")))
	}
	if body := strings.TrimSpace(w.Body); body != "" {
		body = redact.Screen(body)
		if r := []rune(body); len(r) > maxConfirmBody {
			body = string(r[:maxConfirmBody]) + fmt.Sprintf("…（共 %d 字）", len(r))
		}
		b.WriteString("\n请求体：" + body)
	} else {
		b.WriteString("\n请求体：（没有）")
	}
	return b.String()
}

// Verdict is the owner's answer about a Write; Why says why not.
type Verdict struct {
	OK  bool
	Why string
	// TimedOut: nobody answered; NotShown: the dialog could not be shown
	// (the phone or the console may still answer).
	TimedOut, NotShown bool
}

// How long the owner has to answer a write: on the phone (the approval
// card of a phone task), and for a write from this Mac (the IDE) the
// dialog together with the card in the notification chat and the
// console. No answer is a no.
const PhoneWait = 10 * time.Minute

// IDEWait is a var for tests.
var IDEWait = 10 * time.Minute

// ReadWait bounds the reading part of one command (pages, a login).
const ReadWait = 3 * time.Minute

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
	// Confirm asks the owner about a write: in the task's chat for a
	// phone task, with a dialog on this Mac otherwise (ctx ends when the
	// owner answered elsewhere: the dialog goes away). Nil (and no
	// AskPhone) refuses every write.
	Confirm func(ctx context.Context, c Caller, w Write) Verdict
	// AllowWrite reports whether a write may go through without asking the
	// owner at all (the owner's 完全权限 covers non-prod work-site writes,
	// say). Nil, or false, asks as usual.
	AllowWrite func(c Caller, w Write) bool
	// AskPhone shows a write from this Mac in the notification chat too,
	// with 允许 and 不允许 (DecideWrite takes the answer by id); false:
	// there is no notification chat. Nil: only the dialog.
	AskPhone func(ctx context.Context, id int64, w Write) bool
	// TellPhone says in the notification chat how a write asked there
	// ended when it was not answered there.
	TellPhone func(ctx context.Context, text string)
	// AskCode asks the owner in the notification chat for a site's
	// one-time code (the reply comes back through AnswerCode); nil: only
	// the console's 等你处理.
	AskCode func(ctx context.Context, text string)
	// Notify tells the owner in the notification chat that a site's login
	// is gone (once until it holds again); nil: no notice.
	Notify func(ctx context.Context, text string)
	// CheckEvery is how often Run checks every site's login; 0: Run
	// does nothing.
	CheckEvery time.Duration
	Logf       func(format string, args ...any)
}

// Service is safe for concurrent use.
type Service struct {
	cfg  Options
	st   *store
	br   *Browser
	tabs chromeTabs // the owner's everyday Chrome (用平时的 Chrome)

	mu      sync.Mutex
	checks  map[string]Check
	alerted map[string]bool         // sites whose lost login the owner was told of
	locks   map[string]*sync.Mutex  // accounts' logins (loginLock)
	fails   map[string]loginFailure // accounts' last failed automatic login
	// checking are the sites a background check runs for (checkSoon);
	// bg ends those checks when the service closes.
	blocked  []Blocked // hosts the outbound limit refused lately (Blocked)
	checking map[string]bool
	// writes are the writes from this Mac waiting for the owner (asked.go).
	writes    map[int64]*pendingWrite
	lastWrite int64
	// codes are the logins waiting for the owner's one-time code (otp.go).
	codes    map[int64]*codeAsk
	lastCode int64
	bg       context.Context
	stop     context.CancelFunc
	// curlMu keeps the pasted curls' cookies from being written by two
	// requests at once (curlsite.go).
	curlMu sync.Mutex
}

// Check is the last login check of a site.
type Check struct {
	State string `json:"state"` // ok, login, unreachable, failed
	Text  string `json:"text"`
	At    int64  `json:"at"` // ms
	// Short is Text in a few words for the console's row (View sets it);
	// Text is its 详细说明.
	Short string `json:"short,omitempty"`
}

// shorts are the few words of a check's text, by what it says: the first
// that matches.
var shorts = []struct{ has, short string }{
	{"登录窗口开着", "等你在登录窗口里登录好"},
	{"专用 Chrome 用不了你平时 Chrome 里登记的 Touch ID", "要 Touch ID，这里用不了：粘贴 curl 导入登录"},
	{"要在平时的 Chrome 里登录", "在平时的 Chrome 里登录一下"},
	{"保存的 curl 失效了", "curl 失效了，重新粘贴一条"},
	{"还没粘贴 curl", "还没粘贴 curl"},
	{"允许 Apple 事件中的 JavaScript", "要在 Chrome 里打开「允许 Apple 事件中的 JavaScript」"},
	{"隐私与安全性 → 自动化", "要在系统设置里允许 AgentRelay 控制 Chrome"},
	{"平时的 Chrome 没在运行", "平时的 Chrome 没开"},
	{"安全密钥或 Touch ID", "要你用 Touch ID 或安全密钥验证一次"},
	{"在手机上确认", "要你在手机上确认一次"},
	{"手机上的验证码", "要你填一次验证码"},
	{"二次验证", "要你做一次二次验证"},
	{"密码可能不对", "密码可能不对，改好账号的密码"},
	{"填了账号以后页面提示", "账号可能不对"},
	{"找不到账号框", "认不出登录页，要你登录一次"},
	{"需要登录", "登录过期了"},
	{"自动重新登录没成功", "自动登录没成功，要你登录一次"},
}

// short is ch's few words.
func short(ch Check) string {
	switch ch.State {
	case "ok":
		return "已登录"
	case "unreachable":
		return "访问不到（多半是没连 VPN）"
	}
	for _, s := range shorts {
		if strings.Contains(ch.Text, s.has) {
			return s.short
		}
	}
	if ch.State == "login" {
		return "要登录"
	}
	return "出错了"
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
	bg, stop := context.WithCancel(context.Background())
	s := &Service{cfg: cfg, st: st, tabs: appleChrome{}, checks: map[string]Check{}, alerted: map[string]bool{}, checking: map[string]bool{}, bg: bg, stop: stop,
		br: &Browser{Bin: cfg.Chrome, Dir: filepath.Join(cfg.DataDir, "wt-chrome"), IdleAfter: 10 * time.Minute,
			HeadedFor: 10 * time.Minute, HeadedWait: 2 * time.Minute, Logf: cfg.Logf}}
	s.migrateTokenSites()
	return s, nil
}

// Close stops the dedicated Chrome.
func (s *Service) Close() {
	s.stop()
	s.br.Close()
}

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

// Do runs a command for c.
func (s *Service) Do(ctx context.Context, req Request, c Caller) Reply {
	from := c.from()
	conf := s.st.get()
	if !conf.Enabled {
		return Reply{Code: ExitOff, Text: "「工作站点」没有打开：请用户在 AgentRelay 控制台的「工作站点」里打开。"}
	}
	switch req.Cmd {
	case "sites":
		return Reply{Text: sitesText(conf)}
	case "status":
		rctx, cancel := context.WithTimeout(ctx, ReadWait)
		defer cancel()
		return s.status(rctx, conf, req.Sites, from)
	case "text", "shot", "fetch":
	default:
		return Reply{Code: ExitUsage, Text: "不认识的命令：" + req.Cmd}
	}
	site, ok := conf.Site(req.Site)
	if !ok {
		return Reply{Code: ExitUsage, Text: "没有登记站点「" + req.Site + "」。登记过的站点：\n" + sitesText(conf)}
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
	write := site.IsWrite(method, u)
	if write {
		for _, h := range req.Headers {
			if k, _, _ := strings.Cut(h, ":"); strings.EqualFold(strings.TrimSpace(k), "Cookie") {
				return Reply{Code: ExitRefused, Text: "不能自己带 Cookie，登录态由 wt 提供"}
			}
		}
		w := Write{Site: site, Method: method, URL: u.String(), Headers: req.Headers, Body: req.Data}
		if s.cfg.AllowWrite != nil && s.cfg.AllowWrite(c, w) {
			// The owner's 完全权限 lets this write go without asking.
			s.audit(ctx, from, target, "write_approved")
		} else if r, ok := s.confirm(ctx, c, w, target); !ok {
			return r
		}
	}
	rctx, cancel := context.WithTimeout(withAsk(ctx), ReadWait+CodeWait)
	defer cancel()
	var r Reply
	switch {
	case site.Browser == BrowserEveryday && req.Cmd == "text":
		r = s.everydayText(rctx, site, u)
	case site.Browser == BrowserEveryday && req.Cmd == "shot":
		r = Reply{Code: ExitUsage, Text: "站点 " + site.ID + " 用的是用户平时的 Chrome，那里截不了图；用 text 读页面的文字"}
	case site.Browser == BrowserEveryday:
		r = s.everydayFetch(rctx, site, u, method, req)
	case site.Browser == BrowserCurl && req.Cmd == "text":
		r = s.curlText(rctx, site, u)
	case site.Browser == BrowserCurl && req.Cmd == "shot":
		r = Reply{Code: ExitUsage, Text: "站点 " + site.ID + " 用用户粘贴的 curl 访问，不开浏览器，截不了图；用 text 读页面或 fetch 调它的接口"}
	case site.Browser == BrowserCurl:
		r = s.curlFetch(rctx, site, u, method, req)
	case req.Cmd == "text":
		r = s.text(rctx, site, u)
	case req.Cmd == "shot":
		r = s.shot(rctx, site, u, req.Full)
	case req.Cmd == "fetch":
		r = s.fetch(rctx, site, u, method, req)
	}
	if site.Env == EnvProd && r.Code == ExitOK && req.Cmd != "shot" {
		r.Text = Mask(r.Text)
	}
	decision := outcome(r.Code)
	if write && r.Code == ExitOK {
		decision = "written"
	}
	s.audit(ctx, from, target, decision)
	return r
}

// confirm asks the owner about w; ok is false with the reply when they
// did not agree.
func (s *Service) confirm(ctx context.Context, c Caller, w Write, target string) (Reply, bool) {
	how := "这台电脑上弹出的确认框"
	if c.Phone {
		how = "手机上的确认卡片"
	} else if s.cfg.AskPhone != nil {
		how = "电脑上的确认框和通知聊天里的确认卡片"
	}
	if !c.Phone && (s.cfg.Confirm != nil || s.cfg.AskPhone != nil) {
		return s.finish(ctx, c, w, target, how, s.askEverywhere(ctx, c, w))
	}
	if s.cfg.Confirm == nil {
		s.audit(ctx, c.from(), target, "refused")
		return Reply{Code: ExitRefused, Text: "这是写操作（" + w.Method + " " + w.URL + "），这里没法找用户确认，没有发。"}, false
	}
	return s.finish(ctx, c, w, target, how, s.cfg.Confirm(ctx, c, w))
}

func (s *Service) finish(ctx context.Context, c Caller, w Write, target, how string, v Verdict) (Reply, bool) {
	if v.OK {
		s.audit(ctx, c.from(), target, "write_approved")
		return Reply{}, true
	}
	s.audit(ctx, c.from(), target, "write_declined")
	why := v.Why
	if why == "" {
		why = "用户没有同意"
	}
	return Reply{Code: ExitRefused, Text: "写操作没有发出（" + w.Method + " " + w.URL + "）：" + why + "（是用" + how +
		"问的用户）。不要换个方法再发，停下来告诉用户你想做什么、为什么。"}, false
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
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s", st.ID, env, st.Name, st.URL)
		if st.Browser == BrowserEveryday {
			b.WriteString("\t用用户平时的 Chrome（不能截图）")
		}
		if st.Browser == BrowserCurl {
			b.WriteString("\t用用户粘贴的 curl 请求（不开浏览器，不能截图）")
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// failure turns a browser error into a reply.
func failure(err error) Reply {
	var un ErrUnreachable
	switch {
	case errors.Is(err, ErrNoChrome):
		return Reply{Code: ExitBrowser, Text: "这台电脑没有装 Google Chrome，请用户先安装。"}
	case errors.As(err, &un):
		return Reply{Code: ExitUnreachable, Text: "访问不到（" + un.Text + "），多半是没连 VPN 或内网 DNS。"}
	case strings.Contains(err.Error(), "start Chrome") || strings.Contains(err.Error(), "DevTools") || strings.Contains(err.Error(), "Chrome quit"):
		return Reply{Code: ExitBrowser, Text: "专用 Chrome 没能启动：" + err.Error()}
	}
	return Reply{Code: ExitBrowser, Text: "出错了：" + err.Error()}
}

// loginNeeded tells whether the page asked for (asked) ended where a
// login is wanted: off the site, on a login page of its own (a path like
// /login the AI did not ask for), or with a password field.
func loginNeeded(site Site, asked *url.URL, st pageState) (bool, string) {
	u, err := url.Parse(st.Href)
	if err != nil {
		return true, st.Href
	}
	if !site.Owns(u.Host) {
		return true, "跳到了 " + u.Host
	}
	if loginPage(u, asked) {
		return true, "跳到了登录页 " + u.Path
	}
	if st.Password {
		return true, "页面要输入密码"
	}
	return false, ""
}

var loginPathRE = regexp.MustCompile(`(?i)(^|/)(login|log-in|logon|signin|sign-in|sign_in|sso|cas|oauth2?|saml2?|auth|authorize|authenticate)(/|\.|$)`)

// loginPage reports whether u is a login page asked was not.
func loginPage(u, asked *url.URL) bool {
	return loginPathRE.MatchString(u.Path) && (asked == nil || !loginPathRE.MatchString(asked.Path))
}

var (
	htmlSkip     = regexp.MustCompile(`(?is)<(script|style|noscript|template)\b.*?</(script|style|noscript|template)\s*>|<!--.*?-->`)
	htmlTagOpen  = regexp.MustCompile(`(?s)<(/?)([a-zA-Z][a-zA-Z0-9-]*)((?:"[^"]*"|'[^']*'|[^>"'])*)>`)
	htmlAttr     = regexp.MustCompile(`(?is)([a-zA-Z_:][-a-zA-Z0-9_:.]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?`)
	hiddenStyle  = regexp.MustCompile(`(?i)display\s*:\s*none|visibility\s*:\s*hidden`)
	hiddenClass  = map[string]bool{"modal": true, "hidden": true, "hide": true, "d-none": true, "is-hidden": true}
	voidElements = map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true, "input": true,
		"link": true, "meta": true, "source": true, "track": true, "wbr": true}
)

// attrs are the attributes of a tag's text (names in lower case).
func attrs(tag string) map[string]string {
	out := map[string]string{}
	for _, m := range htmlAttr.FindAllStringSubmatch(tag, -1) {
		v := m[2] + m[3] + m[4]
		out[strings.ToLower(m[1])] = v
	}
	return out
}

// hiddenTag reports whether an element's own attributes hide it and what
// is inside: a hidden attribute, display:none, or a class a page's CSS
// hides (Bootstrap's modal, hidden, d-none).
func hiddenTag(a map[string]string) bool {
	if _, ok := a["hidden"]; ok {
		return true
	}
	if hiddenStyle.MatchString(a["style"]) {
		return true
	}
	for _, c := range strings.Fields(strings.ToLower(a["class"])) {
		if hiddenClass[c] {
			return true
		}
	}
	return false
}

// passwordForm reports whether an HTML body shows a password field. A
// field inside something the page keeps hidden does not count: Archery
// and other Django admin pages carry a hidden "enter your password"
// dialog in every page.
func passwordForm(contentType string, b []byte) bool {
	if !strings.Contains(strings.ToLower(contentType), "html") {
		return false
	}
	s := htmlSkip.ReplaceAllString(string(b), "")
	var open []struct {
		name   string
		hidden bool
	}
	hidden := 0
	for _, m := range htmlTagOpen.FindAllStringSubmatch(s, -1) {
		name := strings.ToLower(m[2])
		if m[1] == "/" {
			for i := len(open) - 1; i >= 0; i-- {
				if open[i].name == name {
					for _, o := range open[i:] {
						if o.hidden {
							hidden--
						}
					}
					open = open[:i]
					break
				}
			}
			continue
		}
		a := attrs(m[3])
		if name == "input" {
			if hidden == 0 && strings.EqualFold(strings.TrimSpace(a["type"]), "password") && !hiddenTag(a) {
				return true
			}
			continue
		}
		if voidElements[name] || strings.HasSuffix(strings.TrimSpace(m[3]), "/") {
			continue
		}
		h := hiddenTag(a)
		open = append(open, struct {
			name   string
			hidden bool
		}{name, h})
		if h {
			hidden++
		}
	}
	return false
}

// Django's CSRF check: an unsafe request carries the csrftoken cookie's
// value in this header (and, on https, a Referer of the site itself).
const (
	csrfCookie = "csrftoken"
	csrfHeader = "X-CSRFToken"
)

// addCSRF sets the CSRF header of a Django site on an unsafe request from
// the csrftoken cookie; a site without that cookie is left alone.
func addCSRF(h http.Header, method string, u *url.URL, cookies []*http.Cookie) {
	switch strings.ToUpper(method) {
	case "GET", "HEAD", "OPTIONS", "TRACE":
		return
	}
	for _, c := range cookies {
		if c.Name == csrfCookie && c.Value != "" {
			h.Set(csrfHeader, c.Value)
			if h.Get("Referer") == "" {
				h.Set("Referer", u.Scheme+"://"+u.Host+"/")
			}
			return
		}
	}
}

func loginReply(site Site, why string) Reply {
	return Reply{Code: ExitLogin, Text: "站点 " + site.ID + " 需要登录（" + why + "）。请用户在 AgentRelay 控制台「工作站点」里" + loginHow(site) + "。"}
}

// loginHow is how the owner gets the site logged in again: an imported
// login is imported again.
func loginHow(site Site) string {
	if site.Browser == BrowserCurl {
		return "给这个站点重新「粘贴 curl」（在平时的 Chrome 里打开它，复制一条它的请求的 cURL）"
	}
	if site.Imported != 0 {
		return "给这个站点重新「粘贴 curl 导入登录」（在平时的 Chrome 里打开它，复制一条请求的 cURL）"
	}
	return "点这个站点的「在电脑上登录一次」"
}

// record keeps the site's login state as the last access found it, and
// tells the owner once when it is lost (Options.Notify).
func (s *Service) record(site Site, state, text string) {
	s.mu.Lock()
	s.checks[site.ID] = Check{State: state, Text: text, At: time.Now().UnixMilli()}
	tell := state == "login" && !s.alerted[site.ID]
	switch state {
	case "login":
		s.alerted[site.ID] = true
	case "ok":
		delete(s.alerted, site.ID)
		delete(s.fails, site.Account)
	}
	s.mu.Unlock()
	if tell && s.cfg.Notify != nil {
		how := "请在电脑上打开 AgentRelay 控制台「工作站点」，" + loginHow(site) + "。"
		switch {
		case site.Browser == BrowserEveryday:
			how = "这个站点用的是你平时的 Chrome：在平时的 Chrome 里打开 " + site.URL + " 登录一下。"
		case strings.Contains(text, PasskeyHelp):
			how = ""
		}
		msg := "工作站点「" + site.Name + "」（" + site.ID + "）的登录失效了：" + text + "。AI 用到它时会拿不到内容。" + how
		go s.cfg.Notify(context.Background(), msg)
	}
}

// visit opens u and runs fn on the page when the login holds. When it
// does not and the account allows it, Chrome logs in again by itself and
// opens u once more; otherwise (or when that fails) the reply says the
// site needs a login, with a screenshot of the login page.
func (s *Service) visit(ctx context.Context, site Site, u *url.URL, fn func(p *page, st pageState) (Reply, error)) Reply {
	for attempt := 0; ; attempt++ {
		var r Reply
		var need bool
		var why string
		err := s.br.withPage(ctx, func(p *page, _ string) error {
			if err := p.navigate(ctx, u.String()); err != nil {
				return err
			}
			st, err := p.state(ctx)
			if err != nil {
				return err
			}
			if need, why = loginNeeded(site, u, st); need {
				if attempt > 0 || !s.canRelogin(site) {
					if img, err := p.screenshot(ctx, false); err == nil {
						r.File, _ = s.saveShot(site.ID+"-login", img)
					}
				}
				return nil
			}
			r, err = fn(p, st)
			return err
		})
		if err != nil {
			return failure(err)
		}
		if !need {
			s.record(site, "ok", "已登录")
			return r
		}
		if attempt == 0 {
			if tried, shot, lerr := s.relogin(ctx, site); tried {
				if lerr != nil {
					out := reloginReply(site, shot, lerr)
					s.record(site, "login", "自动重新登录没成功（"+stuckText(lerr)+"）")
					return out
				}
				continue
			}
		}
		out := loginReply(site, why)
		if r.File != "" {
			out.File = r.File
			out.Text += "\n登录页的截图：" + r.File
		}
		s.record(site, "login", "需要登录（"+why+"）")
		return out
	}
}

// canRelogin reports whether the site's account logs in by itself.
func (s *Service) canRelogin(site Site) bool {
	if site.Browser == BrowserCurl {
		return false // a pasted curl is renewed by a new paste only
	}
	_, _, ok := s.autoAccount(s.st.get(), site)
	return ok
}

func stuckText(err error) string {
	var stuck ErrLoginStuck
	if errors.As(err, &stuck) {
		return stuck.Where
	}
	return failure(err).Text
}

func (s *Service) text(ctx context.Context, site Site, u *url.URL) Reply {
	return s.visit(ctx, site, u, func(p *page, st pageState) (Reply, error) {
		text, err := p.text(ctx)
		if err != nil {
			return Reply{}, err
		}
		return Reply{Text: "# " + st.Title + "\n" + st.Href + "\n\n" + text}, nil
	})
}

// shotKeep is how long screenshots are kept.
const shotKeep = 7 * 24 * time.Hour

func (s *Service) shot(ctx context.Context, site Site, u *url.URL, full bool) Reply {
	return s.visit(ctx, site, u, func(p *page, _ pageState) (Reply, error) {
		img, err := p.screenshot(ctx, full)
		if err != nil {
			return Reply{}, err
		}
		file, err := s.saveShot(site.ID, img)
		if err != nil {
			return Reply{}, err
		}
		return Reply{File: file, Text: file}, nil
	})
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

// fetch calls the site with the browser's cookies. A login that no
// longer holds (sent off the site, or 401) is renewed by itself when the
// account allows it, and the request sent once more: the site did not
// take the first one.
func (s *Service) fetch(ctx context.Context, site Site, u *url.URL, method string, req Request) Reply {
	for attempt := 0; ; attempt++ {
		r, why := s.fetchOnce(ctx, site, u, method, req)
		if why == "" {
			if r.Code == ExitOK {
				s.record(site, "ok", "已登录")
			}
			return r
		}
		if attempt == 0 {
			if tried, shot, lerr := s.relogin(ctx, site); tried {
				if lerr != nil {
					s.record(site, "login", "自动重新登录没成功（"+stuckText(lerr)+"）")
					return reloginReply(site, shot, lerr)
				}
				continue
			}
		}
		s.record(site, "login", "需要登录（"+why+"）")
		return loginReply(site, why)
	}
}

// fetchOnce sends the request; why is set when the login does not hold.
func (s *Service) fetchOnce(ctx context.Context, site Site, u *url.URL, method string, req Request) (Reply, string) {
	var cookies []*http.Cookie
	var ua string
	err := s.br.withPage(ctx, func(p *page, agent string) error {
		var err error
		cookies, err = p.cookies(ctx, u.String())
		ua = agent
		return err
	})
	if err != nil {
		return failure(err), ""
	}
	var body io.Reader
	if req.Data != "" {
		body = strings.NewReader(req.Data)
	}
	hr, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return Reply{Code: ExitUsage, Text: "请求写得不对：" + err.Error()}, ""
	}
	for _, h := range req.Headers {
		k, v, ok := strings.Cut(h, ":")
		if !ok || strings.TrimSpace(k) == "" {
			return Reply{Code: ExitUsage, Text: "请求头要写成「名字: 值」：" + h}, ""
		}
		if strings.EqualFold(strings.TrimSpace(k), "Cookie") {
			return Reply{Code: ExitRefused, Text: "不能自己带 Cookie，登录态由 wt 提供"}, ""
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
	if hr.Header.Get(csrfHeader) == "" {
		addCSRF(hr.Header, method, u, cookies)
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
		return Reply{Code: ExitUnreachable, Text: "访问不到：" + shortErr(err) + "（多半是没连 VPN 或内网 DNS）"}, ""
	}
	defer resp.Body.Close()
	if left != "" {
		return Reply{}, "跳到了 " + left
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return Reply{}, "接口回了 401"
	}
	if loginPage(resp.Request.URL, u) {
		return Reply{}, "跳到了登录页 " + resp.Request.URL.Path
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if !loginPage(u, nil) && passwordForm(resp.Header.Get("Content-Type"), b) {
		return Reply{}, "回来的是要输入密码的页面"
	}
	more := ""
	if len(b) > maxBody {
		b, more = b[:maxBody], "\n…（内容太长，后面没有取）"
	}
	head := fmt.Sprintf("HTTP %d %s\n", resp.StatusCode, resp.Header.Get("Content-Type"))
	if !utf8Text(b) {
		return Reply{Text: head + fmt.Sprintf("（不是文本，%d 字节，没有显示）", len(b))}, ""
	}
	return Reply{Text: head + "\n" + string(b) + more}, ""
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

// check opens the site's check page (logging in again by itself when the
// account allows it) and records whether the login holds.
func (s *Service) check(ctx context.Context, site Site) Check {
	u, err := site.Resolve(site.Check)
	if err != nil {
		ch := Check{State: "failed", Text: err.Error(), At: time.Now().UnixMilli()}
		s.mu.Lock()
		s.checks[site.ID] = ch
		s.mu.Unlock()
		return ch
	}
	var r Reply
	if site.Browser == BrowserEveryday {
		r = s.everydayVisit(ctx, site, u, func(*everydayPage, everydayState) (Reply, error) { return Reply{}, nil })
	} else if site.Browser == BrowserCurl {
		r = s.curlCheck(ctx, site, u)
	} else {
		r = s.visit(ctx, site, u, func(*page, pageState) (Reply, error) { return Reply{}, nil })
	}
	if r.Code == ExitOK || r.Code == ExitLogin {
		s.mu.Lock()
		ch := s.checks[site.ID]
		s.mu.Unlock()
		return ch
	}
	ch := Check{State: "failed", Text: r.Text, At: time.Now().UnixMilli()}
	if r.Code == ExitUnreachable {
		ch.State = "unreachable"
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
