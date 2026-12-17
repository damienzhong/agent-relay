package wt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/egress"
)

// View is the console's 「工作站点」 page.
type View struct {
	Enabled    bool          `json:"enabled"`
	Chrome     bool          `json:"chrome"` // Google Chrome is installed
	Running    bool          `json:"running"`
	Headed     bool          `json:"headed"` // Chrome has a window for a login
	Accounts   []AccountView `json:"accounts"`
	Sites      []SiteView    `json:"sites"`
	LoginKinds []string      `json:"login_kinds"`
	Skill      string        `json:"skill"` // ours, conflict, none
	SkillPath  string        `json:"skill_path"`
	// Egress is the outbound limit of phone tasks: on, the owner's hosts
	// and the ones always allowed.
	Egress         bool     `json:"egress"`
	EgressAllow    []string `json:"egress_allow"`
	EgressDefaults []string `json:"egress_defaults"`
	// EgressBlocked are the hosts phone tasks were refused lately and that
	// are still not allowed.
	EgressBlocked []Blocked `json:"egress_blocked"`
	// Writes are the writes from this Mac waiting for the owner (the
	// console's 等你处理 answers them too).
	Writes []PendingWrite `json:"writes"`
	// Codes are the logins waiting for the owner's one-time code.
	Codes []PendingCode `json:"codes"`
}

// AccountView is an account without its password.
type AccountView struct {
	Account
	HasPassword bool `json:"has_password"`
	HasOTP      bool `json:"has_otp"`
	Sites       int  `json:"sites"` // how many sites use it
}

// SiteView is a site with its last login check.
type SiteView struct {
	Site
	// Login is the last login check (the site's own Check is its path).
	Login *Check `json:"login,omitempty"`
	// Checking: a background check runs now.
	Checking bool `json:"checking,omitempty"`
}

// View builds the page.
func (s *Service) View(ctx context.Context) View {
	c := s.st.get()
	running, headed := s.br.Running()
	v := View{Enabled: c.Enabled, Chrome: s.cfg.Chrome != "", Running: running, Headed: headed, LoginKinds: LoginKinds,
		SkillPath: s.skillFile()}
	v.Skill = s.skillState()
	v.Egress, v.EgressAllow, v.EgressDefaults = !c.EgressOff, c.EgressAllow, egress.Defaults
	v.EgressBlocked = s.recentBlocked(c.EgressAllow)
	v.Writes = s.Writes()
	v.Codes = s.Codes()
	used := map[string]int{}
	for _, st := range c.Sites {
		used[st.Account]++
	}
	for _, a := range c.Accounts {
		av := AccountView{Account: a, Sites: used[a.ID]}
		if s.cfg.Secrets != nil {
			if p, err := s.cfg.Secrets.Get(secretService, a.ID); err == nil && p != "" {
				av.HasPassword = true
			}
			_, av.HasOTP = s.otpOf(a.ID)
		}
		v.Accounts = append(v.Accounts, av)
	}
	checks := s.lastChecks()
	s.mu.Lock()
	checking := map[string]bool{}
	for k, v := range s.checking {
		checking[k] = v
	}
	s.mu.Unlock()
	for _, st := range c.Sites {
		sv := SiteView{Site: st, Checking: checking[st.ID]}
		if ch, ok := checks[st.ID]; ok {
			ch.Short = short(ch)
			sv.Login = &ch
		}
		v.Sites = append(v.Sites, sv)
	}
	return v
}

// accountSites are site and the other sites of its account, site first.
func (s *Service) accountSites(site Site) []Site {
	out := []Site{site}
	if site.Account == "" {
		return out
	}
	for _, st := range s.st.get().Sites {
		if st.ID != site.ID && st.Account == site.Account {
			out = append(out, st)
		}
	}
	return out
}

// checkSoon checks the sites in the background (a site just saved, every
// site when 工作站点 is turned on), one check per site at a time; only
// when the periodic checks are on (CheckEvery), so the tests stay
// without a browser of their own.
func (s *Service) checkSoon(ids ...string) {
	if s.cfg.CheckEvery <= 0 || !s.st.get().Enabled {
		return
	}
	s.checkNow(ids...)
}

// checkNow starts background checks of the sites (all when ids is empty)
// that are not being checked already, and says how many it started. The
// console shows each one as 「正在检查」 until it is done.
func (s *Service) checkNow(ids ...string) int {
	c := s.st.get()
	var sites []Site
	s.mu.Lock()
	for _, st := range c.Sites {
		if (len(ids) == 0 || contains(ids, st.ID)) && !s.checking[st.ID] {
			s.checking[st.ID] = true
			sites = append(sites, st)
		}
	}
	s.mu.Unlock()
	if len(sites) == 0 {
		return 0
	}
	go func() {
		for _, st := range sites {
			if s.bg.Err() == nil {
				ctx, cancel := context.WithTimeout(s.bg, ReadWait)
				s.check(ctx, st)
				cancel()
			}
			s.mu.Lock()
			delete(s.checking, st.ID)
			s.mu.Unlock()
		}
	}()
	return len(sites)
}

// checkAsking checks site in the background, allowed to ask the owner
// for a code (the console's 检查 of an account that asks).
func (s *Service) checkAsking(site Site) {
	s.mu.Lock()
	if s.checking[site.ID] {
		s.mu.Unlock()
		return
	}
	s.checking[site.ID] = true
	s.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(withAsk(s.bg), ReadWait+CodeWait)
		s.check(ctx, site)
		cancel()
		s.mu.Lock()
		delete(s.checking, site.ID)
		s.mu.Unlock()
	}()
}

// Action is a change on the page: args["op"] says which.
func (s *Service) Action(ctx context.Context, args map[string]string) (string, error) {
	switch args["op"] {
	case "enable":
		on := args["value"] == "1"
		if err := s.st.update(func(c *Config) error { c.Enabled = on; return nil }); err != nil {
			return "", err
		}
		if on {
			if err := s.writeSkill(); err != nil {
				return "", err
			}
			s.checkSoon()
			return "工作站点已打开，正在后台检查各站点的登录", nil
		}
		s.br.Close()
		return "工作站点已关闭", s.removeSkill()
	case "save_account":
		if err := s.saveAccount(args); err != nil {
			return "", err
		}
		a, _ := s.st.get().Account(strings.TrimSpace(args["id"]))
		saved := "已保存账号「" + a.Name + "」（代号 " + a.ID + "）"
		if needsPassword(a.Kind) {
			if s.hasPassword(a.ID) {
				saved += "，密码已存好"
			} else {
				saved += "，还没存密码，登录失效时不能自动登录"
			}
		}
		var ids []string
		for _, st := range s.st.get().Sites {
			if st.Account == strings.TrimSpace(args["id"]) {
				ids = append(ids, st.ID)
			}
		}
		if len(ids) > 0 {
			s.checkSoon(ids...)
			return saved + "。正在后台用它检查站点的登录", nil
		}
		return saved + "。下面添加站点时选它", nil
	case "delete_account":
		return "账号已删除", s.deleteAccount(args["id"])
	case "save_site":
		if err := s.saveSite(args); err != nil {
			return "", err
		}
		id := strings.TrimSpace(args["id"])
		st, _ := s.st.get().Site(id)
		s.checkSoon(id)
		return "已保存站点「" + st.Name + "」（代号 " + id + "），正在后台检查它的登录", nil
	case "answer_code": // the code in the console's 等你处理
		id, err := strconv.ParseInt(args["id"], 10, 64)
		if err != nil {
			return "", ErrInvalid{"这个登录已经不等验证码了"}
		}
		return s.answerCode(id, args["code"])
	case "delete_site":
		return "站点已删除", s.deleteSite(args["id"])
	case "import_curl":
		return s.importCurl(ctx, args["id"], args["curl"])
	case "show_everyday": // 在平时的 Chrome 里打开, for the owner to log in there
		site, ok := s.st.get().Site(args["id"])
		if !ok {
			return "", ErrInvalid{"没有这个站点"}
		}
		if err := s.tabs.Show(ctx, site.URL); err != nil {
			return "", ErrInvalid{everydayFailure(err).Text}
		}
		return "已经在平时的 Chrome 里打开「" + site.Name + "」。登录好以后回来点「检查」", nil
	case "check":
		c := s.st.get()
		if id := args["id"]; id != "" {
			site, ok := c.Site(id)
			if !ok {
				return "", ErrInvalid{"没有这个站点"}
			}
			// An account that asks for its code: in the background, so the
			// owner can answer in 等你处理 meanwhile.
			if a, ok := c.Account(site.Account); ok && a.TwoFactor == TwoFactorAsk {
				s.checkAsking(site)
				return "正在后台检查「" + site.Name + "」；要验证码时会在通知私聊和「概览 → 等你处理」里问你", nil
			}
			ch := s.check(withAsk(ctx), site)
			return site.Name + "：" + ch.Text, nil
		}
		// Every site, in the background: one by one they can take
		// minutes, and the page follows each row's state meanwhile.
		if s.checkNow() == 0 {
			return "已经在检查了，结果会出现在各站点的「登录」一栏", nil
		}
		return "正在后台一个个检查，结果会出现在各站点的「登录」一栏", nil
	case "login":
		site, ok := s.st.get().Site(args["id"])
		if !ok {
			return "", ErrInvalid{"没有这个站点"}
		}
		if site.Browser == BrowserCurl {
			return "", ErrInvalid{"这个站点用粘贴的 curl 访问，不开浏览器，也不用在电脑上登录：登录失效了就给它重新粘贴一条 curl"}
		}
		u, err := site.Resolve(site.Check)
		if err != nil {
			return "", err
		}
		// Logged in: back on the site, off its login page, no password box.
		done := func(href string) bool {
			v, err := url.Parse(href)
			return err == nil && (v.Scheme == "https" || v.Scheme == "http") && site.Owns(v.Host) && !loginPage(v, u)
		}
		// Logged in: the site's state as the console shows it, from the
		// headless Chrome, and that of the other sites of its account (one
		// Okta login holds for them too).
		loggedIn := func() {
			s.forgetFail(site.Account)
			go func() {
				for _, st := range s.accountSites(site) {
					ctx, cancel := context.WithTimeout(s.bg, ReadWait)
					s.check(ctx, st)
					cancel()
				}
			}()
		}
		if err := s.br.OpenForLogin(ctx, u.String(), done, loggedIn); err != nil {
			if errors.Is(err, ErrBusy) {
				return "", ErrInvalid{"专用 Chrome 正在替 AI 访问站点，过几秒再点"}
			}
			return "", ErrInvalid{failure(err).Text}
		}
		return "已经在电脑上打开专用 Chrome。登录好以后窗口会自己关掉", nil
	case "decide_write": // 允许 / 不允许 in the console's 等你处理
		id, err := strconv.ParseInt(args["id"], 10, 64)
		if err != nil || id <= 0 {
			return "", ErrInvalid{"没有这个确认"}
		}
		return s.DecideWrite(id, args["value"] == "approve", "console"), nil
	case "login_done":
		s.br.LoginDone()
		return "专用 Chrome 已关闭，下次用到时在后台打开", nil
	case "replace_skill":
		// The owner chose to put AgentRelay's skill in the place of one it
		// did not write: theirs goes to the Trash, never deleted.
		where, err := s.trashSkill()
		if err != nil {
			return "", err
		}
		if err := s.st.update(func(c *Config) error { c.Enabled = true; return nil }); err != nil {
			return "", err
		}
		if err := s.writeSkill(); err != nil {
			return "", err
		}
		s.checkSoon()
		return "原来的 skill 已挪进废纸篓（" + where + "），工作站点已打开", nil
	case "allow_host":
		h := strings.TrimSpace(args["host"])
		if err := s.allowHost(h); err != nil {
			return "", err
		}
		return "已放行 " + h + "：手机任务下一轮开始能连它", nil
	case "save_egress":
		if err := s.saveEgress(args["value"] == "1", args["allow"]); err != nil {
			return "", err
		}
		if args["value"] == "1" {
			return "已保存：手机任务只能连名单里的网站（下一轮开始生效）", nil
		}
		return "已关闭外发限制：手机任务可以连任何网站", nil
	}
	return "", ErrInvalid{"不认识的操作"}
}

func (s *Service) saveAccount(args map[string]string) error {
	a, err := Account{ID: args["id"], Name: args["name"], Kind: args["kind"], Username: args["username"],
		LoginURL: args["login_url"], TwoFactor: args["two_factor"]}.Normalize()
	if err != nil {
		return err
	}
	var otp *otpConfig
	if a.TwoFactor == TwoFactorTOTP {
		if raw := strings.TrimSpace(args["otp"]); raw != "" {
			c, err := ParseOTP(raw)
			if err != nil {
				return err
			}
			otp = &c
		} else if _, ok := s.otpOf(strings.TrimSpace(args["old_id"])); !ok {
			if _, ok := s.otpOf(a.ID); !ok {
				return ErrInvalid{"二次验证选了「用密钥自动算」：要粘贴 OTP 密钥（二维码里的 otpauth://totp/… 链接，或者其中的 secret）"}
			}
		}
	}
	old := strings.TrimSpace(args["old_id"])
	err = s.st.update(func(c *Config) error {
		idx := -1
		for i, x := range c.Accounts {
			if x.ID == a.ID && x.ID != old {
				return ErrInvalid{"已经有代号是「" + a.ID + "」的账号"}
			}
			if old != "" && x.ID == old {
				idx = i
			}
		}
		if idx < 0 {
			c.Accounts = append(c.Accounts, a)
		} else {
			c.Accounts[idx] = a
			if old != a.ID {
				for i := range c.Sites {
					if c.Sites[i].Account == old {
						c.Sites[i].Account = a.ID
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.forgetFail(a.ID)
	if s.cfg.Secrets == nil {
		return nil
	}
	if old != "" && old != a.ID {
		for _, svc := range []string{secretService, otpService} {
			if p, err := s.cfg.Secrets.Get(svc, old); err == nil && p != "" {
				if err := s.cfg.Secrets.Set(svc, a.ID, p); err != nil {
					return err
				}
			}
			_ = s.cfg.Secrets.Delete(svc, old)
		}
	}
	switch {
	case a.TwoFactor != TwoFactorTOTP:
		_ = s.cfg.Secrets.Delete(otpService, a.ID)
	case otp != nil:
		b, _ := json.Marshal(otp)
		if err := s.cfg.Secrets.Set(otpService, a.ID, string(b)); err != nil {
			return err
		}
	}
	switch {
	case a.Kind == LoginManual || a.Kind == LoginNone:
		_ = s.cfg.Secrets.Delete(secretService, a.ID)
	case args["password"] != "":
		if err := s.cfg.Secrets.Set(secretService, a.ID, args["password"]); err != nil {
			return err
		}
	}
	return s.refreshSkill()
}

func (s *Service) deleteAccount(id string) error {
	err := s.st.update(func(c *Config) error {
		for _, st := range c.Sites {
			if st.Account == id {
				return ErrInvalid{"还有站点在用这个账号（" + st.Name + "），先改掉这些站点"}
			}
		}
		out := c.Accounts[:0]
		for _, a := range c.Accounts {
			if a.ID != id {
				out = append(out, a)
			}
		}
		c.Accounts = out
		return nil
	})
	if err == nil && s.cfg.Secrets != nil {
		_ = s.cfg.Secrets.Delete(secretService, id)
		_ = s.cfg.Secrets.Delete(otpService, id)
	}
	return err
}

func (s *Service) saveSite(args map[string]string) error {
	split := func(v string) []string {
		return strings.FieldsFunc(v, func(r rune) bool { return r == '\n' || r == ',' || r == ' ' || r == '，' })
	}
	st, err := Site{ID: args["id"], Name: args["name"], URL: args["url"], Env: args["env"], Account: args["account"],
		Check: args["check"], ReadPOST: split(args["read_post"]), Hosts: split(args["hosts"]), Browser: args["browser"],
		TokenAuth: args["token_auth"] == "1", TokenKey: args["token_key"]}.Normalize()
	if err != nil {
		return err
	}
	st.Keep = args["keep"] == "1"
	old := strings.TrimSpace(args["old_id"])
	var prev Site
	err = s.st.update(func(c *Config) error {
		if st.Account != "" {
			if _, ok := c.Account(st.Account); !ok {
				return ErrInvalid{"没有这个账号"}
			}
		}
		idx := -1
		for i, x := range c.Sites {
			if x.ID == st.ID && x.ID != old {
				return ErrInvalid{"已经有代号是「" + st.ID + "」的站点"}
			}
			if old != "" && x.ID == old {
				idx = i
			}
		}
		if idx < 0 {
			c.Sites = append(c.Sites, st)
		} else {
			// What an import brought stays; 保持登录 is the form's. Another
			// way to reach the site keeps nothing of the old one's login.
			was := c.Sites[idx]
			st.Imported, st.KeepURLs, st.Keep = was.Imported, was.KeepURLs, was.Keep
			if was.Browser != st.Browser {
				st.Imported, st.KeepURLs = 0, nil
			}
			if v, ok := args["keep"]; ok {
				st.Keep = v == "1"
			}
			c.Sites[idx] = st
			prev = was
		}
		return nil
	})
	if err != nil {
		return err
	}
	if old != "" && old != st.ID {
		s.mu.Lock()
		delete(s.checks, old)
		s.mu.Unlock()
		if p, ok := s.curlProfileOf(old); ok && st.Browser == BrowserCurl {
			_ = s.saveCurlProfile(st.ID, p) // the pasted curl follows a rename
		}
		s.deleteCurlProfile(old)
	}
	if prev.Browser == BrowserCurl && st.Browser != BrowserCurl {
		s.deleteCurlProfile(st.ID) // not read that way any more
	}
	return s.refreshSkill()
}

func (s *Service) deleteSite(id string) error {
	if err := s.st.update(func(c *Config) error {
		out := c.Sites[:0]
		for _, st := range c.Sites {
			if st.ID != id {
				out = append(out, st)
			}
		}
		c.Sites = out
		return nil
	}); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.checks, id)
	s.mu.Unlock()
	s.deleteCurlProfile(id)
	s.deleteSiteToken(id)
	return s.refreshSkill()
}

// IsInvalid reports whether err is a reason for the owner (ErrInvalid).
func IsInvalid(err error) (string, bool) {
	var e ErrInvalid
	if errors.As(err, &e) {
		return e.Text, true
	}
	return "", false
}

// StatusLine is the sites' logins as the last accesses and checks found
// them, for /status and the daily status: "" when 工作站点 is off or has
// no site.
func (s *Service) StatusLine() string {
	c := s.st.get()
	if !c.Enabled || len(c.Sites) == 0 {
		return ""
	}
	checks := s.lastChecks()
	ok, unknown := 0, 0
	var login, away, bad []string
	for _, st := range c.Sites {
		ch, has := checks[st.ID]
		switch {
		case !has:
			unknown++
		case ch.State == "ok":
			ok++
		case ch.State == "login":
			login = append(login, st.ID)
		case ch.State == "unreachable":
			away = append(away, st.ID)
		default:
			bad = append(bad, st.ID)
		}
	}
	parts := []string{fmt.Sprintf("%d 个站点，%d 个已登录", len(c.Sites), ok)}
	if len(login) > 0 {
		parts = append(parts, strings.Join(login, "、")+" 要登录")
	}
	if len(away) > 0 {
		parts = append(parts, strings.Join(away, "、")+" 访问不到")
	}
	if len(bad) > 0 {
		parts = append(parts, strings.Join(bad, "、")+" 出错")
	}
	if unknown > 0 {
		parts = append(parts, fmt.Sprintf("%d 个还没检查过", unknown))
	}
	return strings.Join(parts, "；")
}

// startCheck is how long after the start Run checks every site once: the
// console shows each site's login without the owner pressing 检查.
const startCheck = 30 * time.Second

// Run checks every site's login shortly after the start and then every
// CheckEvery while 工作站点 is on (a lost login renews by itself where the
// account allows it, and the owner hears of the rest), until ctx ends.
func (s *Service) Run(ctx context.Context) {
	every := s.cfg.CheckEvery
	if every <= 0 {
		return
	}
	go s.keepAlive(ctx)
	t := time.NewTimer(startCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			t.Reset(every)
		}
		c := s.st.get()
		if !c.Enabled {
			continue
		}
		for _, site := range c.Sites {
			cctx, cancel := context.WithTimeout(ctx, ReadWait)
			s.check(cctx, site)
			cancel()
			if ctx.Err() != nil {
				return
			}
		}
	}
}

// needsPassword reports whether accounts of kind log in with a password.
func needsPassword(kind string) bool {
	return kind == LoginOkta || kind == LoginGoogle || kind == LoginForm
}

func (s *Service) hasPassword(id string) bool {
	if s.cfg.Secrets == nil {
		return false
	}
	p, err := s.cfg.Secrets.Get(secretService, id)
	return err == nil && p != ""
}
