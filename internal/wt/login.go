package wt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Automatic login (第三期): when a site's login no longer holds and its
// account keeps a user name and a password (Okta, Google, LDAP and other
// forms), the dedicated Chrome logs in again by itself the way a person
// would: the user name (and 下一步 when the password comes on its own
// page), the password, 「记住我」, submit; a single sign-on button only on a
// page that has no account box once it is drawn (an Okta page draws its
// box with script after it loaded), and never a link to an identity
// vendor's own site (the 「Okta」 logo link to www.okta.com). One account logs in once at a time
// (loginLocks); a password page that comes back after the password was
// submitted stops it, so a wrong password is never tried twice.

// loginSteps bounds the pages one login goes through.
const loginSteps = 12

// probeJS describes the page for the next login step. Elements it may
// act on get a data-ar-login mark: user, password, remember, submit, sso.
const probeJS = `(() => {
  for (const e of document.querySelectorAll('[data-ar-login]')) e.removeAttribute('data-ar-login');
  const vis = e => { if (!e || e.disabled) return false; const r = e.getBoundingClientRect(); const s = getComputedStyle(e);
    return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none'; };
  const words = e => [e.name, e.id, e.autocomplete, e.placeholder, e.getAttribute('aria-label'), e.className].join(' ');
  const inputs = Array.from(document.querySelectorAll('input')).filter(vis);
  // A one-time code box (OTP, 验证码): marked so, and not taken for the
  // account or the password.
  const codeRe = /otp|totp|2fa|mfa|one-time|passcode|verif|token|验证码|动态码|动态口令|口令|安全码/i;
  const pageCode = /验证码|otp|verification code|one-time|authenticator|two-factor|2fa|mfa|动态口令|安全码/i.test(document.body ? document.body.innerText : '');
  const texty = inputs.filter(e => ['text', 'tel', 'number', '', 'password'].includes(e.type));
  let code = inputs.find(e => e.autocomplete === 'one-time-code') || texty.find(e => codeRe.test(words(e)) && (e.type !== 'password' || pageCode));
  if (!code && pageCode && texty.length === 1 && !inputs.find(e => e.type === 'password')) code = texty[0];
  let pw = inputs.find(e => e.type === 'password' && e !== code);
  const userRe = /user|email|login|account|identifier|uname|uid|mail|账号|帐号|用户|邮箱/i;
  let user = inputs.find(e => e !== code && (e.type === 'email' || ((e.type === 'text' || e.type === '' || e.type === 'tel') && userRe.test(words(e)))));
  if (!user && pw) user = inputs.find(e => (e.type === 'text' || e.type === '' || e.type === 'email') && e !== pw && e !== code);
  if (user) user.setAttribute('data-ar-login', 'user');
  if (pw) pw.setAttribute('data-ar-login', 'password');
  if (code) code.setAttribute('data-ar-login', 'code');
  const rememberRe = /remember|keep me|stay signed|记住|保持登录|自动登录|下次自动/i;
  const remember = Array.from(document.querySelectorAll('input[type=checkbox]')).find(e => {
    const l = (e.labels && e.labels[0] ? e.labels[0].innerText : '') + ' ' + words(e) + ' ' + (e.parentElement ? e.parentElement.innerText : '');
    return rememberRe.test(l);
  });
  if (remember && !remember.checked) remember.setAttribute('data-ar-login', 'remember');
  const field = pw || user || code;
  const label = e => (e.innerText || e.value || e.getAttribute('aria-label') || '').trim();
  const clickable = Array.from(document.querySelectorAll('button, input[type=submit], input[type=button], a, [role=button]')).filter(vis);
  let submit = null;
  if (field) {
    const form = field.form || field.closest('form');
    if (form) submit = Array.from(form.querySelectorAll('button[type=submit], input[type=submit], button:not([type])')).find(vis);
    if (!submit) submit = clickable.find(e => /^(next|sign in|log ?in|login|continue|submit|verify|下一步|登录|登 录|继续|确定|提交)$/i.test(label(e)));
    if (submit) submit.setAttribute('data-ar-login', 'submit');
  }
  let sso = null;
  if (!field) {
    const prefer = new RegExp(%s, 'i');
    const generic = /(sign in|log ?in|continue|login) (with|via|using) |^\s*(sso|okta|saml|single sign[- ]?on|企业登录|单点登录|统一登录|sso ?登录|google)\b/i;
    // Not a sign-on button: a link to an identity vendor's own site (the
    // logo link, 帮助, 隐私政策), one that opens another tab, the footer.
    const vendor = new RegExp(%s, 'i');
    const away = e => { if (e.closest('footer')) return true; const a = e.closest('a[href]'); if (!a) return false;
      if (a.target === '_blank') return true;
      try { const u = new URL(a.href, location.href); return /^https?:$/.test(u.protocol) && vendor.test(u.hostname); } catch (_) { return false; } };
    const ok = e => label(e).length < 60 && !away(e);
    sso = clickable.find(e => prefer.test(label(e)) && ok(e)) || clickable.find(e => generic.test(label(e)) && ok(e));
    if (sso) sso.setAttribute('data-ar-login', 'sso');
  }
  const err = Array.from(document.querySelectorAll('[role=alert], .error, .errors, .alert, .o-form-error-container, [class*=error], [class*=Error]'))
    .filter(vis).map(e => e.innerText.trim()).filter(t => t && t.length < 300)[0] || '';
  return {href: location.href, title: document.title, user: !!user, userValue: user ? user.value : '', password: !!pw, code: !!code,
    remember: !!(remember && !remember.checked), submit: !!submit, sso: sso ? label(sso).slice(0, 60) : '', error: err,
    text: (document.body ? document.body.innerText : '').slice(0, 1500)};
})()`

// loginProbe is what probeJS returns.
type loginProbe struct {
	Href      string `json:"href"`
	Title     string `json:"title"`
	User      bool   `json:"user"`
	UserValue string `json:"userValue"`
	Password  bool   `json:"password"`
	Code      bool   `json:"code"` // a one-time code box (OTP)
	Remember  bool   `json:"remember"`
	Submit    bool   `json:"submit"`
	SSO       string `json:"sso"`
	Error     string `json:"error"`
	Text      string `json:"text"`
}

// ssoWords are the button labels tried first for an account's kind.
var ssoWords = map[string]string{
	LoginOkta:   `okta|sso|saml|single sign|企业登录|单点登录|统一登录`,
	LoginGoogle: `google`,
	LoginForm:   `ldap|账号密码|密码登录|password`,
}

// vendorHosts are identity vendors' own sites (home page, help, privacy):
// a login page links to them, and they are never a step of a login. A
// company's own tenant (bct.okta.com, login.microsoftonline.com,
// accounts.google.com) is not among them.
const vendorHosts = `^(www\.)?(okta|auth0|onelogin|pingidentity|duo|duosecurity|jumpcloud|google|microsoft)\.com$`

var vendorHostRE = regexp.MustCompile(`(?i)` + vendorHosts)

func (p *page) probe(ctx context.Context, kind string) (loginProbe, error) {
	words, _ := json.Marshal(ssoWords[kind])
	if string(words) == `""` {
		words = []byte(`"^$"`)
	}
	vendor, _ := json.Marshal(vendorHosts)
	var pr loginProbe
	return pr, p.eval(ctx, fmt.Sprintf(probeJS, words, vendor), &pr)
}

// fieldWait is how long a login page without an account or password box
// is watched for one before its sign-on button is pressed: an Okta page
// draws its box with script after it loaded.
var fieldWait = 8 * time.Second

// awaitField probes the page until it has an account or password box,
// fieldWait at most, and returns the last probe.
func (p *page) awaitField(ctx context.Context, kind string, pr loginProbe) (loginProbe, error) {
	deadline := time.Now().Add(fieldWait)
	for !pr.User && !pr.Password && !pr.Code && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return pr, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		now, err := p.probe(ctx, kind)
		if err != nil {
			return pr, err
		}
		pr = now
	}
	return pr, nil
}

// fill replaces the marked field's value with text, typed as input
// events the page cannot tell from a person's.
func (p *page) fill(ctx context.Context, mark, text string) error {
	var ok bool
	js := fmt.Sprintf(`(() => { const e = document.querySelector('[data-ar-login=%q]'); if (!e) return false;
		e.focus(); e.select && e.select(); const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
		set.call(e, ''); e.dispatchEvent(new Event('input', {bubbles: true})); return true; })()`, mark)
	if err := p.eval(ctx, js, &ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("wt: no %s field", mark)
	}
	if err := p.call(ctx, "Input.insertText", map[string]any{"text": text}, nil); err != nil {
		return err
	}
	return p.eval(ctx, fmt.Sprintf(`(() => { const e = document.querySelector('[data-ar-login=%q]');
		if (e) e.dispatchEvent(new Event('change', {bubbles: true})); return true; })()`, mark), &ok)
}

// click presses the marked element with the mouse at its centre.
func (p *page) click(ctx context.Context, mark string) error {
	var r struct {
		X, Y float64
		OK   bool
	}
	js := fmt.Sprintf(`(() => { const e = document.querySelector('[data-ar-login=%q]'); if (!e) return {OK: false};
		e.scrollIntoView({block: 'center'}); const b = e.getBoundingClientRect();
		return {X: b.left + b.width / 2, Y: b.top + b.height / 2, OK: true}; })()`, mark)
	if err := p.eval(ctx, js, &r); err != nil {
		return err
	}
	if !r.OK {
		return fmt.Errorf("wt: no %s button", mark)
	}
	for _, typ := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
		ev := map[string]any{"type": typ, "x": r.X, "y": r.Y}
		if typ != "mouseMoved" {
			ev["button"], ev["clickCount"] = "left", 1
		}
		if err := p.call(ctx, "Input.dispatchMouseEvent", ev, nil); err != nil {
			return err
		}
	}
	return nil
}

// enter presses Enter in the focused field.
func (p *page) enter(ctx context.Context) error {
	for _, typ := range []string{"keyDown", "keyUp"} {
		ev := map[string]any{"type": typ, "key": "Enter", "code": "Enter", "windowsVirtualKeyCode": 13}
		if typ == "keyDown" {
			ev["text"] = "\r"
		}
		if err := p.call(ctx, "Input.dispatchKeyEvent", ev, nil); err != nil {
			return err
		}
	}
	return nil
}

// changed waits until the page is another one than before (address or
// fields), 15 seconds at most, then lets it settle.
func (p *page) changed(ctx context.Context, before loginProbe, kind string) {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
		var ready string
		if err := p.eval(ctx, `document.readyState`, &ready); err != nil || ready != "complete" {
			continue
		}
		now, err := p.probe(ctx, kind)
		if err != nil {
			continue
		}
		if now.Href != before.Href || now.Password != before.Password || now.User != before.User || now.SSO != before.SSO ||
			(now.Error != "" && now.Error != before.Error) {
			break
		}
	}
	select {
	case <-time.After(settle):
	case <-ctx.Done():
	}
}

// ErrLoginStuck: the automatic login stopped; Where says at what, for
// the owner. Password: the password was refused.
type ErrLoginStuck struct {
	Where    string
	Password bool
	// Passkey: the login service wants a passkey (Touch ID, a security
	// key). The dedicated Chrome has none (the owner's is in the profile of
	// their everyday Chrome), so trying again cannot help: the automatic
	// login waits, like after a refused password, until the owner logs in
	// or imports the login.
	Passkey bool
	// Later: stopped only because nobody may be asked now (a background
	// check of an account that asks for its code); the next command tries
	// again at once.
	Later bool
}

func (e ErrLoginStuck) Error() string { return "wt: login stuck: " + e.Where }

// login logs in to site with acct on p: it opens start (the site's check
// page) and goes through the login pages until the browser is back on
// the site without a password field. code gives the one-time code a code
// page asks for ("" when the account has no 二次验证 set; nil: none).
func (p *page) login(ctx context.Context, site Site, acct Account, password, start string, code func(ctx context.Context, where string) (string, error)) error {
	if err := p.navigate(ctx, start); err != nil {
		return err
	}
	asked, err := url.Parse(start)
	if err != nil {
		return err
	}
	// A tab in the background gets no frames, and Chrome then answers
	// each mouse event only after 5 seconds. Not in the owner's login
	// window: that would pull it in front of what the owner is doing.
	if !p.headed {
		_ = p.call(ctx, "Page.bringToFront", nil, nil)
	}
	triedURL, sentUser, sentPassword := false, false, false
	sentCode := 0
	ssoClicks := 0
	upgrades := 0
	for step := 0; step < loginSteps; step++ {
		// A step that ended on Chrome's error page for an http:// address:
		// that address on https://, as a person's Chrome does.
		if up, ok := p.failedHTTP(ctx); ok && upgrades < 3 {
			upgrades++
			if err := p.navigate(ctx, up); err != nil {
				return err
			}
			continue
		}
		st, err := p.state(ctx)
		if err != nil {
			return err
		}
		if need, _ := loginNeeded(site, asked, st); !need {
			return nil
		}
		if u, err := url.Parse(st.Href); err == nil && vendorHostRE.MatchString(u.Hostname()) && !site.Owns(u.Host) {
			return ErrLoginStuck{Where: "点进了 " + u.Host + "（登录服务商自己的网站，不是登录页），没有接着往下点"}
		}
		pr, err := p.probe(ctx, acct.Kind)
		if err != nil {
			return err
		}
		if pr, err = p.awaitField(ctx, acct.Kind, pr); err != nil {
			return err
		}
		where := pageWhere(pr)
		switch {
		case pr.Password:
			if sentPassword {
				msg := "提交密码以后又回到了要输入密码的页面（" + where + "）"
				if pr.Error != "" {
					msg += "，页面提示：" + oneLine(pr.Error)
				}
				return ErrLoginStuck{Where: msg + "。密码可能不对，没有再试，免得账号被锁；在控制台改好这个账号的密码后才会再自动登录", Password: true}
			}
			if pr.User && !strings.EqualFold(strings.TrimSpace(pr.UserValue), acct.Username) {
				if err := p.fill(ctx, "user", acct.Username); err != nil {
					return err
				}
			}
			if err := p.fill(ctx, "password", password); err != nil {
				return err
			}
			if pr.Remember {
				_ = p.click(ctx, "remember")
			}
			if err := p.submit(ctx, pr); err != nil {
				return err
			}
			sentPassword = true
		case pr.Code:
			if sentCode >= 2 {
				msg := "验证码提交了两次，还是回到要验证码的页面（" + where + "）"
				if pr.Error != "" {
					msg += "，页面提示：" + oneLine(pr.Error)
				}
				return ErrLoginStuck{Where: msg}
			}
			c := ""
			if code != nil {
				var err error
				if c, err = code(ctx, where); err != nil {
					return err
				}
			}
			if c == "" {
				return ErrLoginStuck{Where: "登录服务要填 OTP 验证码（停在了 " + where + "）。在控制台编辑这个站点的账号，「二次验证」选「用密钥自动算」或「每次问我要验证码」，就能自动登录"}
			}
			if err := p.fill(ctx, "code", c); err != nil {
				return err
			}
			if err := p.submit(ctx, pr); err != nil {
				return err
			}
			sentCode++
		case pr.User:
			if sentUser && strings.EqualFold(strings.TrimSpace(pr.UserValue), acct.Username) && pr.Error != "" {
				return ErrLoginStuck{Where: "填了账号以后页面提示：" + oneLine(pr.Error) + "（" + where + "）"}
			}
			if err := p.fill(ctx, "user", acct.Username); err != nil {
				return err
			}
			if pr.Remember {
				_ = p.click(ctx, "remember")
			}
			if err := p.submit(ctx, pr); err != nil {
				return err
			}
			sentUser = true
		case passkeyPage(pr):
			return ErrLoginStuck{Passkey: true, Where: "登录服务要用安全密钥或 Touch ID 验证（停在了 " + where + "）。" + PasskeyHelp}
		case pr.SSO != "" && ssoClicks < 3:
			if err := p.click(ctx, "sso"); err != nil {
				return err
			}
			ssoClicks++
		case acct.LoginURL != "" && !triedURL:
			triedURL = true
			if err := p.navigate(ctx, acct.LoginURL); err != nil {
				return err
			}
			continue
		case sentPassword:
			return ErrLoginStuck{Where: "提交密码以后" + secondStep(pr) + "（停在了 " + where + "），自动登录做不了这一步，要在电脑上自己验证一次"}
		default:
			return ErrLoginStuck{Where: "在 " + where + " 上找不到账号框、密码框或单点登录按钮"}
		}
		p.changed(ctx, pr, acct.Kind)
	}
	return ErrLoginStuck{Where: "走了 " + fmt.Sprint(loginSteps) + " 步还没回到站点"}
}

// submit sends the form: its button, else Enter in the field.
func (p *page) submit(ctx context.Context, pr loginProbe) error {
	if pr.Submit {
		return p.click(ctx, "submit")
	}
	return p.enter(ctx)
}

// secondSteps name what a page after the password asks for, by its
// words: the first that matches. A security key or a fingerprint (Okta's
// 「通过安全密钥或生物特征识别身份验证器进行验证」, WebAuthn) needs the
// owner's finger or key at the computer; a push needs the phone.
var secondSteps = []struct {
	re   *regexp.Regexp
	text string
}{
	{regexp.MustCompile(`(?i)安全密钥|生物特征|生物识别|通行密钥|security key|biometric|touch ?id|face ?id|windows hello|passkey|webauthn`),
		"，登录服务要用安全密钥或 Touch ID 验证"},
	{regexp.MustCompile(`(?i)okta verify|推送|push|在手机上确认|在手机上批准|approve`), "，登录服务要在手机上确认（例如 Okta Verify 推送）"},
	{regexp.MustCompile(`(?i)验证码|动态口令|一次性密码|verification code|one-time|enter (the )?code|authenticator app|google authenticator`),
		"，登录服务要填手机上的验证码"},
}

// PasskeyHelp is what to do when the login wants a passkey.
const PasskeyHelp = "专用 Chrome 用不了你平时 Chrome 里登记的 Touch ID，自动登录先不再试。在控制台「工作站点」这个站点上点「粘贴 curl 导入登录」，把平时 Chrome 里这个站点的一条请求（以 cURL 格式复制）粘贴进去"

// passkeyPage reports whether the page asks for a passkey (secondSteps'
// first).
func passkeyPage(pr loginProbe) bool {
	re := secondSteps[0].re
	return re.MatchString(pr.Text) || re.MatchString(pr.Title)
}

// secondStep says what the page after the password asks for.
func secondStep(pr loginProbe) string {
	for _, s := range secondSteps {
		if s.re.MatchString(pr.Text) || s.re.MatchString(pr.Title) {
			return s.text
		}
	}
	return "要二次验证（手机验证码、Okta Verify、Touch ID 之类）"
}

func pageWhere(pr loginProbe) string {
	host := pr.Href
	if u, err := url.Parse(pr.Href); err == nil && u.Host != "" {
		host = u.Host + u.Path
	}
	if t := strings.TrimSpace(pr.Title); t != "" {
		return "「" + oneLine(t) + "」" + host
	}
	return host
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120]) + "…"
	}
	return s
}

// autoAccount returns the site's account and its password when the
// login can be automatic: Okta, Google or a form, with both kept.
func (s *Service) autoAccount(c Config, site Site) (Account, string, bool) {
	a, ok := c.Account(site.Account)
	if !ok || s.cfg.Secrets == nil || a.Username == "" {
		return Account{}, "", false
	}
	switch a.Kind {
	case LoginOkta, LoginGoogle, LoginForm:
	default:
		return Account{}, "", false
	}
	pw, err := s.cfg.Secrets.Get(secretService, a.ID)
	if err != nil || pw == "" {
		return Account{}, "", false
	}
	return a, pw, true
}

// loginLock is the lock of one account's login.
func (s *Service) loginLock(id string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks == nil {
		s.locks = map[string]*sync.Mutex{}
	}
	m := s.locks[id]
	if m == nil {
		m = &sync.Mutex{}
		s.locks[id] = m
	}
	return m
}

// relogin logs in to site again by itself when its account allows it.
// ok is false when it cannot (no password kept, a manual login); err
// says why an attempt failed, with a screenshot of where it stopped.
func (s *Service) relogin(ctx context.Context, site Site) (tried bool, shot string, err error) {
	c := s.st.get()
	acct, pw, ok := s.autoAccount(c, site)
	if !ok {
		return false, "", nil
	}
	// The owner is logging in by hand in the login window: a login of the
	// same identity provider in a tab next to it would start another
	// sign-in under the owner's hands (and work there waits for it).
	if _, headed := s.br.Running(); headed {
		return true, "", ErrLoginStuck{Where: "电脑上的登录窗口开着，等你在里面登录好，这时不自动登录"}
	}
	lock := s.loginLock(acct.ID)
	lock.Lock()
	defer lock.Unlock()
	if f, ok := s.lastFail(acct.ID); ok {
		return true, "", f
	}
	start, rerr := site.Resolve(site.Check)
	if rerr != nil {
		return true, "", rerr
	}
	s.logf("wt: logging in to %s with account %s", site.ID, acct.ID)
	code := func(ctx context.Context, where string) (string, error) {
		switch acct.TwoFactor {
		case TwoFactorTOTP:
			return s.totpNow(ctx, acct.ID)
		case TwoFactorAsk:
			if !canAsk(ctx) {
				return "", ErrLoginStuck{Later: true, Where: "登录服务要 OTP 验证码（停在了 " + where + "）。后台检查时不问你要，等 AI 下次用到这个站点时再问"}
			}
			return s.askCode(ctx, site, where)
		}
		return "", nil
	}
	err = s.br.withPage(ctx, func(p *page, _ string) error {
		lerr := p.login(ctx, site, acct, pw, start.String(), code)
		if lerr == nil {
			return nil
		}
		if img, serr := p.screenshot(ctx, false); serr == nil {
			shot, _ = s.saveShot(site.ID+"-login", img)
		}
		return lerr
	})
	var stuck ErrLoginStuck
	if err != nil {
		s.logf("wt: login to %s: %v", site.ID, err)
		if !errors.As(err, &stuck) || !stuck.Later {
			s.failed(acct.ID, err)
		}
	}
	return true, shot, err
}

// retryAfter is how long after a failed automatic login an account is
// not logged in by itself again (a refused password: until the account
// is saved again), so a page that needs the owner is not tried on every
// command and a wrong password never locks the account.
const retryAfter = 10 * time.Minute

type loginFailure struct {
	at  time.Time
	err error
}

func (s *Service) failed(account string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fails == nil {
		s.fails = map[string]loginFailure{}
	}
	s.fails[account] = loginFailure{at: time.Now(), err: err}
}

// lastFail is the account's last failed login while it still holds the
// automatic login back.
func (s *Service) lastFail(account string) (error, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.fails[account]
	if !ok {
		return nil, false
	}
	var stuck ErrLoginStuck
	if errors.As(f.err, &stuck) && (stuck.Password || stuck.Passkey) {
		return f.err, true
	}
	if time.Since(f.at) < retryAfter {
		return ErrLoginStuck{Where: stuckText(f.err) + "（" + f.at.Format("15:04") + " 试过，10 分钟内不再自动登录）"}, true
	}
	delete(s.fails, account)
	return nil, false
}

// forgetFail lets the account log in by itself again (it was saved, or a
// site of it works).
func (s *Service) forgetFail(account string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.fails, account)
}

// reloginReply is the reply when the automatic login did not work.
func reloginReply(site Site, shot string, err error) Reply {
	var stuck ErrLoginStuck
	why := ""
	switch {
	case errors.As(err, &stuck):
		why = stuck.Where
	default:
		why = failure(err).Text
	}
	how := "。请用户在 AgentRelay 控制台「工作站点」里点这个站点的「在电脑上登录一次」。"
	if stuck.Passkey {
		how = "。请用户照这个做。"
	}
	r := Reply{Code: ExitLogin, File: shot, Text: "站点 " + site.ID + " 的登录失效了，自动重新登录没成功：" + why + how}
	if shot != "" {
		r.Text += "\n登录页的截图：" + shot
	}
	return r
}
