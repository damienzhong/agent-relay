package wt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// 用平时的 Chrome: a site whose Browser is BrowserEveryday is read in the
// owner's everyday Google Chrome, where they are logged in already (its
// Touch ID passkeys work there), through AppleScript: a tab opened at the
// end of a window of the profile that has the site open (else the front
// window), the owner's active tab given back at once, the page read with
// 「执行 JavaScript」, the tab closed. The owner turns on Chrome's 显示 →
// 开发者 → 允许 Apple 事件中的 JavaScript once, and macOS asks once whether
// AgentRelay may control Google Chrome. There is no automatic login and
// no screenshot there: the owner logs in in their Chrome as usual.

// Browsers of a site.
const (
	BrowserDedicated = ""         // AgentRelay's own Chrome (default)
	BrowserEveryday  = "everyday" // the owner's everyday Chrome
	BrowserCurl      = "curl"     // 粘贴 curl（不开浏览器）: the pasted request over HTTP (curlsite.go)
)

// tabRef is a tab of the everyday Chrome.
type tabRef struct{ window, tab int64 }

// chromeTabs drives the everyday Chrome (appleChrome; tests fake it).
type chromeTabs interface {
	// Open adds a tab on url to a window whose tabs show host (else the
	// front one; a new window when Chrome has none) without taking the
	// owner's active tab.
	Open(ctx context.Context, url, host string) (tabRef, error)
	// Loading reports whether the tab is still loading.
	Loading(ctx context.Context, t tabRef) (bool, error)
	// Eval runs js in the tab and returns its value as text.
	Eval(ctx context.Context, t tabRef, js string) (string, error)
	Close(t tabRef)
	// Show opens url in a new tab of the everyday Chrome and brings it to
	// the front, for the owner.
	Show(ctx context.Context, url string) error
}

// ErrEveryday is a failure of the everyday Chrome, for the owner.
type ErrEveryday struct{ Text string }

func (e ErrEveryday) Error() string { return e.Text }

// appleChrome is chromeTabs through /usr/bin/osascript; values go in as
// arguments, never into the script's text.
type appleChrome struct{}

const openScript = `on run argv
	set u to item 1 of argv
	set h to item 2 of argv
	tell application "Google Chrome"
		if (count of windows) = 0 then
			set w to make new window
			set t to active tab of w
			set URL of t to u
			return (id of w as text) & " " & (id of t as text)
		end if
		set w to missing value
		if h is not "" then
			repeat with x in windows
				repeat with y in tabs of x
					if (URL of y) contains h then
						set w to x
						exit repeat
					end if
				end repeat
				if w is not missing value then exit repeat
			end repeat
		end if
		if w is missing value then set w to front window
		set keep to active tab index of w
		set t to make new tab at end of tabs of w with properties {URL:u}
		set active tab index of w to keep
		return (id of w as text) & " " & (id of t as text)
	end tell
end run`

const tabScript = `on run argv
	set wid to (item 1 of argv) as integer
	set tid to (item 2 of argv) as integer
	set what to item 3 of argv
	tell application "Google Chrome"
		set t to tab id tid of window id wid
		if what is "loading" then return loading of t
		if what is "url" then return URL of t
		if what is "close" then
			close t
			return ""
		end if
		return execute t javascript (item 4 of argv)
	end tell
end run`

const showScript = `on run argv
	tell application "Google Chrome"
		if (count of windows) = 0 then
			make new window
			set URL of active tab of front window to item 1 of argv
		else
			make new tab at end of tabs of front window with properties {URL:item 1 of argv}
		end if
		activate
	end tell
end run`

func osascript(ctx context.Context, script string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", append([]string{"-e", script}, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", everydayErr(stderr.String(), err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

// rawHint appends Chrome's own words to a message, for diagnosis when the
// friendly guidance does not resolve it; "" when there is nothing to add.
func rawHint(stderr string) string {
	s := oneLine(strings.TrimSpace(stderr))
	if s == "" {
		return ""
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return "（Chrome 原话：" + s + "）"
}

// everydayErr says what went wrong in words.
func everydayErr(stderr string, err error) error {
	l := strings.ToLower(stderr)
	switch {
	case strings.Contains(l, "javascript") && (strings.Contains(l, "apple event") || strings.Contains(l, "apple 事件") || strings.Contains(l, "applescript")):
		return ErrEveryday{"平时的 Chrome 没打开「允许 Apple 事件中的 JavaScript」。这个开关每个 Chrome 个人资料各自独立；AgentRelay 会优先用已经打开这个站点的那个窗口，没有就用最前面的窗口。如果你用了多个个人资料，往往是它落在了没登录、也没勾这个开关的那个个人资料上：请在登录这个站点的那个个人资料里保持它开着一个标签页，并在该窗口菜单「显示 → 开发者」里勾上「允许 Apple 事件中的 JavaScript」，再回来点「检查」。" + rawHint(stderr)}
	case strings.Contains(l, "-1743") || strings.Contains(l, "not authorized") || strings.Contains(l, "不允许") || strings.Contains(l, "未获得授权"):
		return ErrEveryday{"macOS 没允许 AgentRelay 控制 Google Chrome：打开「系统设置 → 隐私与安全性 → 自动化」，在 AgentRelay 下面勾上 Google Chrome"}
	case strings.Contains(l, "-600") || strings.Contains(l, "isn’t running") || strings.Contains(l, "is not running"):
		return ErrEveryday{"平时的 Chrome 没在运行，打开它再试"}
	case strings.Contains(l, "-1728") || strings.Contains(l, "can’t get") || strings.Contains(l, "can't get"):
		return ErrEveryday{"AgentRelay 打开的标签页被关掉了"}
	case strings.Contains(l, "-10814") || strings.Contains(l, "can’t find application") || strings.Contains(l, "can't find application"):
		return ErrNoChrome
	}
	if s := strings.TrimSpace(stderr); s != "" {
		return ErrEveryday{"平时的 Chrome 出错了：" + oneLine(s)}
	}
	return ErrEveryday{"平时的 Chrome 出错了：" + err.Error()}
}

func (appleChrome) Open(ctx context.Context, u, host string) (tabRef, error) {
	out, err := osascript(ctx, openScript, u, host)
	if err != nil {
		return tabRef{}, err
	}
	f := strings.Fields(out)
	if len(f) != 2 {
		return tabRef{}, ErrEveryday{"平时的 Chrome 没告诉 AgentRelay 新标签页是哪个（" + out + "）"}
	}
	w, err1 := strconv.ParseInt(f[0], 10, 64)
	t, err2 := strconv.ParseInt(f[1], 10, 64)
	if err1 != nil || err2 != nil {
		return tabRef{}, ErrEveryday{"平时的 Chrome 没告诉 AgentRelay 新标签页是哪个（" + out + "）"}
	}
	return tabRef{w, t}, nil
}

func (appleChrome) Loading(ctx context.Context, t tabRef) (bool, error) {
	out, err := osascript(ctx, tabScript, strconv.FormatInt(t.window, 10), strconv.FormatInt(t.tab, 10), "loading")
	return out == "true", err
}

func (appleChrome) Eval(ctx context.Context, t tabRef, js string) (string, error) {
	out, err := osascript(ctx, tabScript, strconv.FormatInt(t.window, 10), strconv.FormatInt(t.tab, 10), "eval", js)
	if err != nil {
		// The "JavaScript from Apple Events is off" error reads the same
		// whether the profile has the switch off or the tab sits on a page
		// that refuses scripts (a chrome:// or error page): add the tab's
		// own address (a native read, no switch needed) so the two can be
		// told apart.
		var e ErrEveryday
		if errors.As(err, &e) && strings.Contains(e.Text, "允许 Apple 事件中的 JavaScript") {
			if u, uerr := osascript(ctx, tabScript, strconv.FormatInt(t.window, 10), strconv.FormatInt(t.tab, 10), "url"); uerr == nil {
				if u = strings.TrimSpace(u); u != "" {
					return "", ErrEveryday{e.Text + "（这个标签页现在停在 " + u + "）"}
				}
			}
		}
		return "", err
	}
	return out, nil
}

func (appleChrome) Close(t tabRef) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = osascript(ctx, tabScript, strconv.FormatInt(t.window, 10), strconv.FormatInt(t.tab, 10), "close")
}

func (appleChrome) Show(ctx context.Context, u string) error {
	_, err := osascript(ctx, showScript, u)
	return err
}

// everydayPage is a tab the everyday Chrome opened for one command.
type everydayPage struct {
	c     chromeTabs
	t     tabRef
	token string // the SPA's bearer token (TokenAuth sites), "" none
}

// openEveryday opens u in the everyday Chrome and waits for it to load
// (30 seconds at most), then settle.
func (s *Service) openEveryday(ctx context.Context, site Site, u *url.URL) (*everydayPage, error) {
	host := site.Host()
	if h, _, err := splitHostPort(host); err == nil {
		host = h
	}
	t, err := s.tabs.Open(ctx, u.String(), host)
	if err != nil {
		return nil, err
	}
	p := &everydayPage{c: s.tabs, t: t}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			p.close()
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
		loading, err := s.tabs.Loading(ctx, t)
		if err != nil {
			p.close()
			return nil, err
		}
		if !loading {
			break
		}
	}
	select {
	case <-time.After(settle):
	case <-ctx.Done():
		p.close()
		return nil, ctx.Err()
	}
	return p, nil
}

func (p *everydayPage) close() { p.c.Close(p.t) }

// tokenJS reads the SPA's bearer token from localStorage or sessionStorage
// as JSON text (""): the value at a given key, or a JWT found by itself,
// preferring keys that say access / token / auth. It looks at top-level
// string values and one level into JSON objects (oidc stores keep the
// token in an object).
const tokenJS = `(() => { const key = %q;
  const stores = []; try { stores.push(localStorage); } catch(e){} try { stores.push(sessionStorage); } catch(e){}
  const isJwt = v => typeof v === 'string' && /^eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*$/.test(v);
  if (key) { for (const s of stores) { const v = s.getItem(key); if (!v) continue;
    if (v[0] === '{') { try { const o = JSON.parse(v); for (const k in o) if (isJwt(o[k])) return o[k]; } catch(e){} }
    return v; } return ''; }
  const rank = k => /access/i.test(k) ? 0 : /(^|[_.-])(id)_?token/i.test(k) ? 2 : /token|auth|jwt|bearer/i.test(k) ? 1 : 3;
  let best = '', bestRank = 9;
  const take = (name, val) => { if (isJwt(val)) { const r = rank(name); if (r < bestRank) { bestRank = r; best = val; } } };
  for (const s of stores) { for (let i = 0; i < s.length; i++) { const k = s.key(i), v = s.getItem(k); take(k, v);
    if (v && v[0] === '{') { try { const o = JSON.parse(v); for (const ik in o) take(ik, o[ik]); } catch(e){} } } }
  return best; })()`

// readToken reads the site's bearer token from the page (TokenAuth sites).
func (p *everydayPage) readToken(ctx context.Context, key string) string {
	var tok string
	if err := p.evalJSON(ctx, fmt.Sprintf(tokenJS, key), &tok); err != nil {
		return ""
	}
	return strings.TrimSpace(tok)
}

// evalJSON runs js (which returns JSON text) and decodes it into out.
func (p *everydayPage) evalJSON(ctx context.Context, js string, out any) error {
	raw, err := p.c.Eval(ctx, p.t, js)
	if err != nil {
		return err
	}
	if raw == "" || raw == "missing value" {
		return ErrEveryday{"平时的 Chrome 里的页面没有回结果（可能还在加载，或者页面不让运行脚本）"}
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		return ErrEveryday{"平时的 Chrome 回的结果读不懂：" + oneLine(raw)}
	}
	return nil
}

// everydayStateJS is stateJS with the page's text, as JSON text.
const everydayStateJS = `JSON.stringify({href: location.href, title: document.title, password: !!Array.from(document.querySelectorAll('input[type=password]')).find(e => e.offsetParent !== null), text: document.body ? document.body.innerText.slice(0, ` + "200000" + `) : ''})`

type everydayState struct {
	pageState
	Text string `json:"text"`
}

// everydayLogin is the reply when the site wants a login in the owner's
// Chrome.
func everydayLogin(site Site, why string) Reply {
	return Reply{Code: ExitLogin, Text: "站点 " + site.ID + " 需要登录（" + why + "）。这个站点用的是用户平时的 Chrome：请用户在平时的 Chrome 里打开 " + site.URL + " 登录一下。如果你用了多个 Chrome 个人资料，请在登录这个站点的那个个人资料里保持它开着一个标签页——AgentRelay 会优先用已经打开这个站点的窗口，这样才拿得到你那个个人资料里的登录。"}
}

// everydayRetry is how long everydayVisit waits between re-reads while a
// fresh tab is still mid silent single-sign-on; a var for tests.
var everydayRetry = time.Second

// offSite reports whether the page is on a host the site does not own
// (where a silent single-sign-on bounce would be, e.g. the Okta host).
func offSite(site Site, st pageState) bool {
	u, err := url.Parse(st.Href)
	if err != nil {
		return false
	}
	return !site.Owns(u.Host)
}

// everydayVisit opens u in the everyday Chrome and runs fn on it when the
// login holds; the site's state is recorded either way.
func (s *Service) everydayVisit(ctx context.Context, site Site, u *url.URL, fn func(p *everydayPage, st everydayState) (Reply, error)) Reply {
	p, err := s.openEveryday(ctx, site, u)
	if err != nil {
		return everydayFailure(err)
	}
	defer p.close()
	var st everydayState
	if err := p.evalJSON(ctx, everydayStateJS, &st); err != nil {
		return everydayFailure(err)
	}
	if site.TokenAuth {
		// A single-page app: use its token when it is there (then API calls
		// carry it and the check is exact). A fresh tab may still be doing
		// its silent sign-in, so wait a little; when there is no token to be
		// found, fall back to the page content, so reading still works for a
		// SPA that keeps the token in memory.
		p.token = p.readToken(ctx, site.TokenKey)
		for i := 0; p.token == "" && i < 5; i++ {
			if need, _ := loginNeeded(site, u, st.pageState); !need {
				break
			}
			select {
			case <-ctx.Done():
				return everydayFailure(ctx.Err())
			case <-time.After(everydayRetry):
			}
			p.token = p.readToken(ctx, site.TokenKey)
			_ = p.evalJSON(ctx, everydayStateJS, &st)
		}
		if p.token == "" {
			if need, why := loginNeeded(site, u, st.pageState); need {
				s.record(site, "login", "要在平时的 Chrome 里登录（"+why+"）")
				return everydayLogin(site, why)
			}
		}
	} else {
		// A fresh tab may still be in a silent single-sign-on redirect
		// (bounced to the Okta host and back) while the owner is in fact
		// logged in. While the page is still off the site, re-read it a few
		// times before concluding a login is wanted; a login page or a
		// password form on the site itself is reported at once (no bounce
		// to wait for).
		need, why := loginNeeded(site, u, st.pageState)
		for i := 0; need && offSite(site, st.pageState) && i < 5; i++ {
			select {
			case <-ctx.Done():
				return everydayFailure(ctx.Err())
			case <-time.After(everydayRetry):
			}
			_ = p.evalJSON(ctx, everydayStateJS, &st)
			need, why = loginNeeded(site, u, st.pageState)
		}
		if need {
			s.record(site, "login", "要在平时的 Chrome 里登录（"+why+"）")
			return everydayLogin(site, why)
		}
	}
	r, err := fn(p, st)
	var gone needLogin
	if errors.As(err, &gone) {
		s.record(site, "login", "要在平时的 Chrome 里登录（"+gone.why+"）")
		return everydayLogin(site, gone.why)
	}
	if err != nil {
		return everydayFailure(err)
	}
	if r.Code == ExitOK {
		s.record(site, "ok", "已登录（平时的 Chrome）")
	}
	return r
}

// needLogin: what the page fetched says the login does not hold.
type needLogin struct{ why string }

func (e needLogin) Error() string { return "wt: login needed: " + e.why }

func everydayFailure(err error) Reply {
	var e ErrEveryday
	if errors.As(err, &e) {
		return Reply{Code: ExitBrowser, Text: e.Text}
	}
	return failure(err)
}

func (s *Service) everydayText(ctx context.Context, site Site, u *url.URL) Reply {
	return s.everydayVisit(ctx, site, u, func(_ *everydayPage, st everydayState) (Reply, error) {
		text := st.Text
		if r := []rune(text); len(r) >= maxText {
			text = string(r[:maxText]) + "\n…（页面太长，后面没有取）"
		}
		return Reply{Text: "# " + st.Title + "\n" + st.Href + "\n\n" + text}, nil
	})
}

// fetchJS starts a fetch in the page (with the page's cookies) and keeps
// its result in window.__agentrelay[id]; resultJS reads it.
const fetchJS = `(() => { const a = %s; window.__agentrelay = window.__agentrelay || {}; window.__agentrelay[a.id] = null;
  if (!/^(GET|HEAD|OPTIONS|TRACE)$/i.test(a.method) && !Object.keys(a.headers).some(k => k.toLowerCase() === 'x-csrftoken')) {
    const m = document.cookie.match(/(?:^|;\s*)csrftoken=([^;]+)/); if (m) a.headers['X-CSRFToken'] = decodeURIComponent(m[1]); }
  const o = {method: a.method, headers: a.headers, credentials: 'include', redirect: 'follow'}; if (a.body !== '') o.body = a.body;
  fetch(a.url, o).then(async r => { const t = await r.text(); window.__agentrelay[a.id] = {status: r.status, type: r.headers.get('content-type') || '',
    url: r.url, body: t.slice(0, a.max + 1)}; }).catch(e => { window.__agentrelay[a.id] = {error: String(e)}; });
  return 'started'; })()`

const resultJS = `JSON.stringify((window.__agentrelay || {})[%q] || null)`

type everydayFetched struct {
	Status int    `json:"status"`
	Type   string `json:"type"`
	URL    string `json:"url"`
	Body   string `json:"body"`
	Error  string `json:"error"`
}

// everydayFetch sends the request from a tab of the everyday Chrome on
// the site (its cookies, its origin): the site's own page first, then
// fetch() in it.
func (s *Service) everydayFetch(ctx context.Context, site Site, u *url.URL, method string, req Request) Reply {
	headers := map[string]string{}
	for _, h := range req.Headers {
		k, v, ok := strings.Cut(h, ":")
		if !ok || strings.TrimSpace(k) == "" {
			return Reply{Code: ExitUsage, Text: "请求头要写成「名字: 值」：" + h}
		}
		if strings.EqualFold(strings.TrimSpace(k), "Cookie") {
			return Reply{Code: ExitRefused, Text: "不能自己带 Cookie，登录态由 wt 提供"}
		}
		headers[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if req.Data != "" {
		if _, ok := headerKey(headers, "Content-Type"); !ok {
			ct := "application/x-www-form-urlencoded"
			if t := strings.TrimSpace(req.Data); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
				ct = "application/json"
			}
			headers["Content-Type"] = ct
		}
	}
	start, err := site.Resolve(site.Check)
	if err != nil || start.Host != u.Host {
		start = &url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/"}
	}
	return s.everydayVisit(ctx, site, start, func(p *everydayPage, _ everydayState) (Reply, error) {
		if site.TokenAuth && p.token != "" {
			if _, ok := headerKey(headers, "Authorization"); !ok {
				headers["Authorization"] = "Bearer " + p.token
			}
		}
		id := strconv.FormatInt(time.Now().UnixNano(), 36)
		args, _ := json.Marshal(map[string]any{"id": id, "url": u.String(), "method": method, "headers": headers, "body": req.Data, "max": maxBody})
		if _, err := p.c.Eval(ctx, p.t, fmt.Sprintf(fetchJS, args)); err != nil {
			return Reply{}, err
		}
		deadline := time.Now().Add(60 * time.Second)
		var f everydayFetched
		for {
			select {
			case <-ctx.Done():
				return Reply{}, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			raw, err := p.c.Eval(ctx, p.t, fmt.Sprintf(resultJS, id))
			if err != nil {
				return Reply{}, err
			}
			if raw != "" && raw != "null" && raw != "missing value" {
				if err := json.Unmarshal([]byte(raw), &f); err != nil {
					return Reply{}, ErrEveryday{"平时的 Chrome 回的结果读不懂：" + oneLine(raw)}
				}
				break
			}
			if time.Now().After(deadline) {
				return Reply{Code: ExitUnreachable, Text: "请求 60 秒没有回来（多半是没连 VPN 或内网 DNS）"}, nil
			}
		}
		if f.Error != "" {
			return Reply{Code: ExitUnreachable, Text: "请求没发出去：" + oneLine(f.Error) + "（站点的接口在别的域名上时，浏览器可能不让跨域；或者没连 VPN）"}, nil
		}
		ru, _ := url.Parse(f.URL)
		why := ""
		switch {
		case ru != nil && ru.Host != "" && !site.Owns(ru.Host):
			why = "跳到了 " + ru.Host
		case f.Status == 401:
			why = "接口回了 401"
		case ru != nil && loginPage(ru, u):
			why = "跳到了登录页 " + ru.Path
		case !loginPage(u, nil) && passwordForm(f.Type, []byte(f.Body)):
			why = "回来的是要输入密码的页面"
		}
		if why != "" {
			return Reply{}, needLogin{why}
		}
		body, more := f.Body, ""
		if len(body) > maxBody {
			body, more = body[:maxBody], "\n…（内容太长，后面没有取）"
		}
		return Reply{Text: fmt.Sprintf("HTTP %d %s\n", f.Status, f.Type) + "\n" + body + more}, nil
	})
}

func headerKey(h map[string]string, name string) (string, bool) {
	for k := range h {
		if strings.EqualFold(k, name) {
			return k, true
		}
	}
	return "", false
}

func splitHostPort(hostport string) (string, string, error) {
	u := url.URL{Host: hostport}
	if u.Port() == "" {
		return hostport, "", errors.New("no port")
	}
	return u.Hostname(), u.Port(), nil
}
