package wt

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 粘贴 curl 导入登录: for a site the dedicated Chrome cannot log in to by
// itself (the owner's only second step is a Touch ID passkey kept in their
// everyday Chrome's profile), the owner copies a request of it from their
// everyday Chrome (开发者工具 → 网络 → 复制 → 以 cURL 格式复制) and pastes
// it in the console. The cookies it carries go into the dedicated Chrome
// for the request's host, as session cookies (sessionFile keeps them
// across restarts); the site's own Set-Cookie replaces them as it renews
// the login, which the keep-alive visits (KeepEvery) make it do. A paste
// may hold several curls (the site's and its Okta's). The pasted text is
// never logged or kept.

// Curl is what one pasted curl carries.
type Curl struct {
	URL     *url.URL
	Cookies []CurlCookie
	// UserAgent is the request's User-Agent, "" none.
	UserAgent string
	// Auth is the request's Authorization header, "" none (a login kept as
	// a token, which cookies alone do not bring over).
	Auth string
}

// CurlCookie is one cookie of a curl's Cookie header.
type CurlCookie struct{ Name, Value string }

// ParseCurls reads every curl command in text (Chrome's 以 cURL 格式复制,
// bash quoting: '…', "…", $'…', \ line continuations), in order.
func ParseCurls(text string) ([]Curl, error) {
	words, err := shellWords(text)
	if err != nil {
		return nil, err
	}
	var out []Curl
	var cmd [][2]string // [flag, value] pairs and bare words of one curl
	var bare []string
	flush := func() error {
		if cmd == nil && bare == nil {
			return nil
		}
		c, err := curlOf(cmd, bare)
		cmd, bare = nil, nil
		if err != nil {
			return err
		}
		out = append(out, c)
		return nil
	}
	started := false
	for i := 0; i < len(words); i++ {
		w := words[i]
		if w == "curl" {
			if started {
				if err := flush(); err != nil {
					return nil, err
				}
			}
			started, cmd, bare = true, [][2]string{}, []string{}
			continue
		}
		if !started {
			continue // a prompt or anything before the first curl
		}
		if !strings.HasPrefix(w, "-") || w == "-" {
			bare = append(bare, w)
			continue
		}
		name, val, inline := strings.Cut(w, "=")
		if !strings.HasPrefix(name, "--") {
			name, val, inline = w, "", false
			if len(w) > 2 { // -H'x: y' written together
				name, val, inline = w[:2], w[2:], true
			}
		}
		if curlValued[name] && !inline {
			if i+1 >= len(words) {
				return nil, ErrInvalid{"curl 的 " + name + " 后面少了内容，复制得不完整"}
			}
			i++
			val = words[i]
		}
		cmd = append(cmd, [2]string{name, val})
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrInvalid{"没认出 curl 命令：在平时的 Chrome 里按 F12 打开开发者工具，在「网络」里右键一个请求，选「复制 → 以 cURL 格式复制」，再粘贴到这里"}
	}
	return out, nil
}

// curlValued are the curl options that take a value (the ones Chrome
// writes, and the usual others).
var curlValued = map[string]bool{
	"-H": true, "--header": true, "-b": true, "--cookie": true, "-A": true, "--user-agent": true,
	"-X": true, "--request": true, "-d": true, "--data": true, "--data-raw": true, "--data-binary": true,
	"--data-urlencode": true, "-e": true, "--referer": true, "-u": true, "--user": true, "--url": true,
	"-o": true, "--output": true, "-x": true, "--proxy": true, "-F": true, "--form": true, "-m": true,
	"--max-time": true, "--connect-timeout": true, "-w": true, "--write-out": true, "-T": true,
	"--upload-file": true, "--cacert": true, "--cert": true, "--key": true, "-c": true, "--cookie-jar": true,
}

func curlOf(flags [][2]string, bare []string) (Curl, error) {
	var c Curl
	raw := ""
	cookies := []string{}
	for _, f := range flags {
		switch f[0] {
		case "--url":
			raw = f[1]
		case "-b", "--cookie":
			if !strings.Contains(f[1], "=") {
				return c, ErrInvalid{"curl 里的 -b 是一个文件名（" + f[1] + "），要的是网页里复制出来、直接带着 cookie 的那种"}
			}
			cookies = append(cookies, f[1])
		case "-A", "--user-agent":
			c.UserAgent = f[1]
		case "-H", "--header":
			k, v, ok := strings.Cut(f[1], ":")
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "cookie":
				cookies = append(cookies, strings.TrimSpace(v))
			case "user-agent":
				c.UserAgent = strings.TrimSpace(v)
			case "authorization":
				c.Auth = strings.TrimSpace(v)
			}
		}
	}
	if raw == "" && len(bare) > 0 {
		raw = bare[0]
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return c, ErrInvalid{"curl 里没有网址（以 https:// 开头的那一段），复制得不完整"}
	}
	c.URL = u
	seen := map[string]int{}
	for _, line := range cookies {
		for _, part := range strings.Split(line, ";") {
			name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
			name = strings.TrimSpace(name)
			if !ok || name == "" || !validCookieName(name) {
				continue
			}
			if i, dup := seen[name]; dup {
				c.Cookies[i].Value = value // the last one wins, as a server reads it
				continue
			}
			seen[name] = len(c.Cookies)
			c.Cookies = append(c.Cookies, CurlCookie{Name: name, Value: value})
		}
	}
	return c, nil
}

func validCookieName(n string) bool {
	for _, r := range n {
		if r <= ' ' || r >= 0x7f || strings.ContainsRune("()<>@,;:\\\"/[]?={}", r) {
			return false
		}
	}
	return true
}

// shellWords splits text the way bash would for a pasted command: blanks
// separate words; '…' is literal; "…" keeps \" \\ \$ \` and a line
// continuation; $'…' takes C escapes; \ outside quotes escapes the next
// character and \ at a line end joins the lines. Windows' ^ continuations
// (Chrome's 以 cURL(cmd) 格式复制) are taken too.
func shellWords(s string) ([]string, error) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if strings.Contains(s, "^\"") { // cmd: ^ takes the next character as it is
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			if s[i] == '^' && i+1 < len(s) {
				i++
				if s[i] == '\n' {
					continue
				}
			}
			b.WriteByte(s[i])
		}
		s = b.String()
	}
	var out []string
	var w strings.Builder
	in := false // a word is being built (an empty '' counts)
	end := func() {
		if in {
			out = append(out, w.String())
		}
		w.Reset()
		in = false
	}
	for i := 0; i < len(s); {
		ch := s[i]
		switch {
		case ch == ' ' || ch == '\t' || ch == '\n':
			end()
			i++
		case ch == '\\':
			if i+1 < len(s) && s[i+1] == '\n' {
				i += 2
				continue
			}
			if i+1 < len(s) {
				w.WriteByte(s[i+1])
				in = true
				i += 2
				continue
			}
			i++
		case ch == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, ErrInvalid{"curl 里有一个单引号没有配对，复制得不完整"}
			}
			w.WriteString(s[i+1 : i+1+j])
			in = true
			i += j + 2
		case ch == '$' && i+1 < len(s) && s[i+1] == '\'':
			n, val, err := ansiC(s[i+2:])
			if err != nil {
				return nil, err
			}
			w.WriteString(val)
			in = true
			i += 2 + n
		case ch == '"':
			i++
			closed := false
			for i < len(s) {
				c := s[i]
				if c == '"' {
					closed = true
					i++
					break
				}
				if c == '\\' && i+1 < len(s) {
					switch s[i+1] {
					case '"', '\\', '$', '`':
						w.WriteByte(s[i+1])
						i += 2
						continue
					case '\n':
						i += 2
						continue
					}
				}
				w.WriteByte(c)
				i++
			}
			if !closed {
				return nil, ErrInvalid{"curl 里有一个双引号没有配对，复制得不完整"}
			}
			in = true
		default:
			w.WriteByte(ch)
			in = true
			i++
		}
	}
	end()
	return out, nil
}

// ansiC reads a $'…' body from s (after the opening quote) and returns
// how many bytes it took with the closing quote.
func ansiC(s string) (int, string, error) {
	var b strings.Builder
	for i := 0; i < len(s); {
		ch := s[i]
		if ch == '\'' {
			return i + 1, b.String(), nil
		}
		if ch != '\\' || i+1 >= len(s) {
			b.WriteByte(ch)
			i++
			continue
		}
		e := s[i+1]
		i += 2
		switch e {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '\\', '\'', '"', '?':
			b.WriteByte(e)
		case 'x', 'u', 'U':
			n := map[byte]int{'x': 2, 'u': 4, 'U': 8}[e]
			j := i
			for j < len(s) && j-i < n && strings.IndexByte("0123456789abcdefABCDEF", s[j]) >= 0 {
				j++
			}
			if j == i {
				b.WriteByte('\\')
				b.WriteByte(e)
				continue
			}
			v, _ := strconv.ParseUint(s[i:j], 16, 32)
			if e == 'x' {
				b.WriteByte(byte(v))
			} else if utf8.ValidRune(rune(v)) {
				b.WriteRune(rune(v))
			}
			i = j
		default:
			b.WriteByte('\\')
			b.WriteByte(e)
		}
	}
	return 0, "", ErrInvalid{"curl 里有一个 $'…' 没有配对，复制得不完整"}
}

// cookieParams are c's cookies as Storage.setCookies takes them: session
// cookies of the request's host, sent wherever the browser sent them
// (SameSite=None on https), readable by the page's script.
func (c Curl) cookieParams() []map[string]any {
	https := c.URL.Scheme == "https"
	base := c.URL.Scheme + "://" + c.URL.Host + "/"
	out := make([]map[string]any, 0, len(c.Cookies))
	for _, k := range c.Cookies {
		p := map[string]any{"name": k.Name, "value": k.Value, "url": base, "path": "/", "secure": https}
		if strings.HasPrefix(k.Name, "__Host-") {
			p["secure"] = true
		}
		if https {
			p["sameSite"] = "None"
		}
		out = append(out, p)
	}
	return out
}

// SetCookies gives the dedicated Chrome cookies (starting it headless if
// it does not run) and keeps the session ones in sessionFile at once.
func (b *Browser) SetCookies(ctx context.Context, cookies []map[string]any) (int, error) {
	c, _, _, err := b.acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer b.release()
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := c.call(cctx, "", "Storage.setCookies", map[string]any{"cookies": cookies}, nil); err == nil {
		return len(cookies), nil
	}
	n := 0
	var last error
	for _, p := range cookies {
		if err := c.call(cctx, "", "Storage.setCookies", map[string]any{"cookies": []map[string]any{p}}, nil); err != nil {
			last = err
			continue
		}
		n++
	}
	if n == 0 && last != nil {
		return 0, last
	}
	return n, nil
}

// importCurl takes the owner's pasted curls for site: their cookies go
// into the dedicated Chrome, the hosts that are not the site's are kept
// alive with it, and the site is checked at once.
func (s *Service) importCurl(ctx context.Context, id, text string) (string, error) {
	site, ok := s.st.get().Site(id)
	if !ok {
		return "", ErrInvalid{"没有这个站点"}
	}
	if site.Browser == BrowserEveryday {
		return "", ErrInvalid{"站点「" + site.Name + "」用的是「平时的 Chrome」。粘贴 curl 导入登录只给「专用 Chrome」用——导入的 cookie 放进专用 Chrome，平时的 Chrome 用不到它。请先编辑这个站点，把「用哪个 Chrome 访问」改成「专用 Chrome」再导入。"}
	}
	curls, err := ParseCurls(text)
	if err != nil {
		return "", err
	}
	var params []map[string]any
	var hosts, others []string
	var token, anyToken string
	for _, c := range curls {
		if c.Auth != "" {
			if anyToken == "" {
				anyToken = c.Auth
			}
			if token == "" && site.Owns(strings.ToLower(c.URL.Host)) {
				token = c.Auth // prefer the site's own request's token
			}
		}
		if len(c.Cookies) == 0 {
			continue
		}
		params = append(params, c.cookieParams()...)
		h := strings.ToLower(c.URL.Host)
		if !contains(hosts, h) {
			hosts = append(hosts, h)
		}
		if !site.Owns(h) && !contains(others, c.URL.Scheme+"://"+h) {
			others = append(others, c.URL.Scheme+"://"+h)
		}
	}
	if token == "" {
		token = anyToken
	}
	if len(params) == 0 && token == "" {
		return "", ErrInvalid{"这条 curl 里既没有 cookie 也没有 Authorization 令牌：换一个站点自己的请求再复制（例如打开页面时的第一个请求），不要选图片、字体这类别的网站的请求"}
	}
	n := 0
	if len(params) > 0 {
		var err error
		if n, err = s.br.SetCookies(ctx, params); err != nil {
			return "", ErrInvalid{failure(err).Text}
		}
	}
	if token != "" {
		if err := s.setSiteToken(site.ID, token); err != nil {
			return "", ErrInvalid{"令牌没能存下来：" + err.Error()}
		}
	}
	now := time.Now().UnixMilli()
	if err := s.st.update(func(c *Config) error {
		for i := range c.Sites {
			if c.Sites[i].ID != site.ID {
				continue
			}
			c.Sites[i].Imported = now
			if token != "" {
				// A bearer token can't be kept alive by visiting (only a
				// fresh Okta login mints a new one), so no keep-alive; the
				// token is replayed on each request over HTTP.
				c.Sites[i].TokenImported = true
				c.Sites[i].Keep = false
			} else {
				c.Sites[i].Keep = true
				for _, o := range others {
					if !contains(c.Sites[i].KeepURLs, o) {
						c.Sites[i].KeepURLs = append(c.Sites[i].KeepURLs, o)
					}
				}
			}
		}
		return nil
	}); err != nil {
		return "", err
	}
	s.forgetFail(site.Account)
	s.mu.Lock()
	delete(s.alerted, site.ID)
	s.mu.Unlock()
	s.logf("wt: imported %d cookies (token=%v) for %s (%s)", n, token != "", site.ID, strings.Join(hosts, ", "))
	site, _ = s.st.get().Site(site.ID)
	ch := s.check(ctx, site)
	if token != "" {
		var b strings.Builder
		b.WriteString("已导入登录令牌")
		if n > 0 {
			fmt.Fprintf(&b, "和 %d 个 cookie", n)
		}
		b.WriteString("。")
		if ch.State == "ok" {
			b.WriteString("检查了一下：能用。之后 AI 调这个站点的接口会带上这个令牌（纯 HTTP 请求，不开浏览器）。")
		} else {
			b.WriteString("检查了一下还不行：" + ch.Text + "。换一条这个站点自己的接口请求再复制试试。")
		}
		b.WriteString("令牌会过期，过期后回到这里重新粘贴一次 curl 导入就行。")
		return b.String(), nil
	}
	msg := fmt.Sprintf("已导入 %d 个 cookie（%s）。", n, strings.Join(hosts, "、"))
	if ch.State == "ok" {
		msg += "检查了一下：已登录。之后每 " + strconv.Itoa(int(KeepEvery.Minutes())) + " 分钟在后台访问一次，让登录一直有效"
	} else {
		msg += "检查了一下，还是没登录上：" + ch.Text + "。换一条这个站点自己的请求再复制试试；它跳到 Okta 登录时，把 Okta 页面的请求也复制一条一起粘贴"
	}
	return msg, nil
}

// tokenService is the secret file's service of sites' imported bearer
// tokens (TokenImported), keyed by the site ID.
const tokenService = "agentrelay-wt-token"

// setSiteToken keeps the site's imported Authorization header value.
func (s *Service) setSiteToken(id, value string) error {
	if s.cfg.Secrets == nil {
		return errors.New("没有密钥存储")
	}
	return s.cfg.Secrets.Set(tokenService, id, value)
}

// siteToken is the site's imported Authorization header value ("" none).
func (s *Service) siteToken(id string) string {
	if s.cfg.Secrets == nil {
		return ""
	}
	v, err := s.cfg.Secrets.Get(tokenService, id)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

// deleteSiteToken forgets the site's imported token.
func (s *Service) deleteSiteToken(id string) {
	if s.cfg.Secrets != nil {
		_ = s.cfg.Secrets.Delete(tokenService, id)
	}
}

// KeepEvery is how often a site whose login was imported is visited in
// the background, so the login does not run out for being idle.
var KeepEvery = 20 * time.Minute

// keepAlive visits every kept site every KeepEvery (its Okta or other
// hosts first, then its check page), until ctx ends; a kept site whose
// login ran out tells the owner once, like any check. A site read in the
// owner's everyday Chrome is left out: its login lives in that Chrome and
// is kept alive by the owner's own use, not by the dedicated Chrome.
func (s *Service) keepAlive(ctx context.Context) {
	t := time.NewTicker(KeepEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c := s.st.get()
		if !c.Enabled {
			continue
		}
		for _, site := range c.Sites {
			if !site.Keep || site.Browser == BrowserEveryday || site.TokenImported {
				continue
			}
			for _, u := range site.KeepURLs {
				vctx, cancel := context.WithTimeout(ctx, ReadWait)
				err := s.br.withPage(vctx, func(p *page, _ string) error { return p.navigate(vctx, u+"/") })
				cancel()
				if err != nil && !errors.Is(err, context.Canceled) {
					s.logf("wt: keep-alive of %s for %s: %v", u, site.ID, err)
				}
			}
			cctx, cancel := context.WithTimeout(ctx, ReadWait)
			s.check(cctx, site)
			cancel()
			if ctx.Err() != nil {
				return
			}
		}
	}
}
