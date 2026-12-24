package wt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// 粘贴 curl（不开浏览器）: a site whose Browser is BrowserCurl is read with
// the request the owner pasted, over plain HTTP. Its cookies and headers
// (Authorization, the site's own ones such as baseSiteCode or a CSRF
// token) are kept in the secret file (curlService, by site ID) and sent
// with every request; the cookies the site sets come back into it, so a
// login that renews as it is used stays. No Chrome is started: no
// screenshot, no automatic login. When the site turns the request away
// (401, a login page) the owner pastes a fresh curl.

// curlService is the secret file's service of the sites' pasted requests.
const curlService = "agentrelay-wt-curl"

// curlProfile is what a 粘贴 curl（不开浏览器） site sends.
type curlProfile struct {
	// Headers are the site's pasted request's, but the ones curlDrop names.
	Headers [][2]string `json:"headers,omitempty"`
	// Cookies are by origin (scheme://host): the pasted requests' and what
	// the sites set since.
	Cookies map[string][][2]string `json:"cookies,omitempty"`
	// Origins are the pasted requests' origins that are not the site's
	// (its Okta): a redirect may pass through them (a silent sign-in).
	Origins []string `json:"origins,omitempty"`
}

// curlDrop are the headers not sent again: Cookie comes from the cookies;
// the body's own (wt sets Content-Type from the data); Accept-Encoding,
// whose answer Go only unpacks when it asked itself; the conditional ones,
// which would get a bare 304; and the connection's.
var curlDrop = map[string]bool{"cookie": true, "content-length": true, "content-type": true, "host": true,
	"accept-encoding": true, "connection": true, "keep-alive": true, "transfer-encoding": true, "te": true,
	"upgrade": true, "expect": true, "if-none-match": true, "if-modified-since": true, "if-match": true,
	"if-unmodified-since": true, "if-range": true, "range": true, "proxy-authorization": true, "proxy-connection": true}

func originOf(u *url.URL) string { return strings.ToLower(u.Scheme + "://" + u.Host) }

// passes reports whether a redirect may go through host: one of the
// pasted requests' other hosts.
func (p curlProfile) passes(host string) bool {
	for _, o := range p.Origins {
		if u, err := url.Parse(o); err == nil && strings.EqualFold(u.Host, host) {
			return true
		}
	}
	return false
}

func (p curlProfile) counts() (headers, cookies int) {
	for _, cs := range p.Cookies {
		cookies += len(cs)
	}
	return len(p.Headers), cookies
}

// curlProfileFrom is what pasted curls give a site: the headers of the
// first request to the site, the cookies of every request.
func curlProfileFrom(site Site, curls []Curl) (curlProfile, error) {
	p := curlProfile{Cookies: map[string][][2]string{}}
	var main *Curl
	for i := range curls {
		if site.Owns(strings.ToLower(curls[i].URL.Host)) {
			main = &curls[i]
			break
		}
	}
	if main == nil {
		return p, ErrInvalid{"粘贴的 curl 没有一条是这个站点（" + site.Host() + "）的请求：在平时的 Chrome 里打开这个站点，复制它自己的一条请求"}
	}
	for _, h := range main.Headers {
		if !curlDrop[strings.ToLower(h[0])] {
			p.Headers = append(p.Headers, h)
		}
	}
	for _, c := range curls {
		o := originOf(c.URL)
		for _, k := range c.Cookies {
			p.Cookies[o] = setPair(p.Cookies[o], k.Name, k.Value)
		}
		if !site.Owns(strings.ToLower(c.URL.Host)) && !contains(p.Origins, o) {
			p.Origins = append(p.Origins, o)
		}
	}
	if len(p.Cookies[originOf(main.URL)]) == 0 && main.Auth == "" {
		return p, ErrInvalid{"这条 curl 里既没有 cookie 也没有 Authorization 令牌：换一条这个站点自己调接口的请求再复制（开发者工具「网络」里选 Fetch/XHR 那类），不要选图片、字体这类请求"}
	}
	return p, nil
}

func setPair(list [][2]string, name, value string) [][2]string {
	for i := range list {
		if list[i][0] == name {
			list[i][1] = value
			return list
		}
	}
	return append(list, [2]string{name, value})
}

// curlProfileOf is the site's pasted request; false when none was pasted.
func (s *Service) curlProfileOf(id string) (curlProfile, bool) {
	if s.cfg.Secrets == nil {
		return curlProfile{}, false
	}
	raw, err := s.cfg.Secrets.Get(curlService, id)
	if err != nil || raw == "" {
		return curlProfile{}, false
	}
	var p curlProfile
	if json.Unmarshal([]byte(raw), &p) != nil {
		return curlProfile{}, false
	}
	return p, true
}

func (s *Service) saveCurlProfile(id string, p curlProfile) error {
	if s.cfg.Secrets == nil {
		return errors.New("没有密钥存储")
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	s.curlMu.Lock()
	defer s.curlMu.Unlock()
	return s.cfg.Secrets.Set(curlService, id, string(b))
}

func (s *Service) deleteCurlProfile(id string) {
	if s.cfg.Secrets != nil {
		_ = s.cfg.Secrets.Delete(curlService, id)
	}
}

// curlResult is a site's answer to a request sent with its pasted curl.
type curlResult struct {
	Status int
	Type   string
	URL    *url.URL
	Body   []byte
	More   bool // the body was longer than maxBody
}

// curlSend sends a request with the site's pasted curl: its headers, then
// extra (the AI's, which win), and the cookies; redirects stay on the site
// and the hosts the paste brought. why is set when the login does not
// hold; err when the site was not reached. The cookies the answer set are
// kept.
func (s *Service) curlSend(ctx context.Context, site Site, p curlProfile, method string, u *url.URL, body string, extra [][2]string) (curlResult, string, error) {
	jar, _ := cookiejar.New(nil)
	origins := []string{originOf(u)}
	for o, cs := range p.Cookies {
		ou, err := url.Parse(o + "/")
		if err != nil {
			continue
		}
		var hc []*http.Cookie
		for _, c := range cs {
			hc = append(hc, &http.Cookie{Name: c[0], Value: c[1], Path: "/"})
		}
		jar.SetCookies(ou, hc)
		if !contains(origins, o) {
			origins = append(origins, o)
		}
	}
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	hr, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return curlResult{}, "", err
	}
	for _, h := range p.Headers {
		hr.Header.Add(h[0], h[1])
	}
	for _, h := range extra {
		hr.Header.Del(h[0])
	}
	for _, h := range extra {
		hr.Header.Add(h[0], h[1])
	}
	// A Django site's CSRF header comes from the cookie as it is now, over
	// a stale one in the paste; the AI's own header wins.
	own := false
	for _, h := range extra {
		own = own || strings.EqualFold(h[0], csrfHeader)
	}
	if !own {
		if ck := jar.Cookies(u); len(ck) > 0 {
			hr.Header.Del(csrfHeader)
			addCSRF(hr.Header, method, u, ck)
		}
	}
	if body != "" && hr.Header.Get("Content-Type") == "" {
		ct := "application/x-www-form-urlencoded"
		if t := strings.TrimSpace(body); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			ct = "application/json"
		}
		hr.Header.Set("Content-Type", ct)
	}
	var left string
	client := &http.Client{Timeout: 60 * time.Second, Transport: s.transport(ctx), Jar: jar,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if !site.Owns(r.URL.Host) && !p.passes(r.URL.Host) {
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
		return curlResult{}, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	s.keepCookies(site.ID, jar, origins)
	r := curlResult{Status: resp.StatusCode, Type: resp.Header.Get("Content-Type"), URL: resp.Request.URL, Body: b}
	if len(b) > maxBody {
		r.Body, r.More = b[:maxBody], true
	}
	switch {
	case left != "":
		return r, "跳到了 " + left, nil
	case resp.StatusCode == http.StatusUnauthorized:
		return r, "接口回了 401", nil
	case !site.Owns(r.URL.Host):
		return r, "跳到了 " + r.URL.Host, nil
	case loginPage(r.URL, u):
		return r, "跳到了登录页 " + r.URL.Path, nil
	case !loginPage(u, nil) && passwordForm(r.Type, b):
		return r, "回来的是要输入密码的页面", nil
	}
	return r, "", nil
}

// keepCookies puts the cookies the jar holds now back into the site's
// pasted curl, when they changed.
func (s *Service) keepCookies(id string, jar http.CookieJar, origins []string) {
	s.curlMu.Lock()
	defer s.curlMu.Unlock()
	raw, err := s.cfg.Secrets.Get(curlService, id)
	if err != nil || raw == "" {
		return
	}
	var p curlProfile
	if json.Unmarshal([]byte(raw), &p) != nil {
		return
	}
	if p.Cookies == nil {
		p.Cookies = map[string][][2]string{}
	}
	changed := false
	for _, o := range origins {
		ou, err := url.Parse(o + "/")
		if err != nil {
			continue
		}
		var now [][2]string
		for _, c := range jar.Cookies(ou) {
			now = append(now, [2]string{c.Name, c.Value})
		}
		if fmt.Sprint(now) != fmt.Sprint(p.Cookies[o]) {
			if len(now) == 0 {
				delete(p.Cookies, o)
			} else {
				p.Cookies[o] = now
			}
			changed = true
		}
	}
	if !changed {
		return
	}
	if b, err := json.Marshal(p); err == nil {
		_ = s.cfg.Secrets.Set(curlService, id, string(b))
	}
}

// Words of a 粘贴 curl（不开浏览器） site's login, recorded as its check.
const (
	curlNone = "还没粘贴 curl：在控制台「工作站点」里给这个站点粘贴一条 curl"
	curlGone = "保存的 curl 失效了"
	curlOK   = "已登录（保存的 curl）"
)

func curlLoginReply(site Site, why string) Reply {
	return Reply{Code: ExitLogin, Text: "站点 " + site.ID + " 需要登录（" + why + "）。这个站点用用户粘贴的 curl 访问：请用户在 AgentRelay 控制台「工作站点」里给它重新粘贴一条 curl（在平时的 Chrome 里打开它，复制一条它的请求的 cURL）。"}
}

// curlVisit sends a request with the site's pasted curl and records
// whether the login holds; ok is false with the reply when it does not.
func (s *Service) curlVisit(ctx context.Context, site Site, method string, u *url.URL, body string, extra [][2]string) (curlResult, Reply, bool) {
	p, ok := s.curlProfileOf(site.ID)
	if !ok {
		// Not pasted yet: the console says so; no "login lost" notice.
		s.mu.Lock()
		s.alerted[site.ID] = true
		s.mu.Unlock()
		s.record(site, "login", curlNone)
		return curlResult{}, Reply{Code: ExitLogin, Text: "站点 " + site.ID + " 还没有粘贴 curl：请用户在 AgentRelay 控制台「工作站点」里给它粘贴一条 curl。"}, false
	}
	r, why, err := s.curlSend(ctx, site, p, method, u, body, extra)
	if err != nil {
		return r, Reply{Code: ExitUnreachable, Text: "访问不到：" + shortErr(err) + "（多半是没连 VPN 或内网 DNS）"}, false
	}
	if why != "" {
		s.record(site, "login", curlGone+"（"+why+"），要重新粘贴 curl")
		return r, curlLoginReply(site, why), false
	}
	s.record(site, "ok", curlOK)
	return r, Reply{}, true
}

// curlFetch is fetch on a 粘贴 curl（不开浏览器） site.
func (s *Service) curlFetch(ctx context.Context, site Site, u *url.URL, method string, req Request) Reply {
	var extra [][2]string
	for _, h := range req.Headers {
		k, v, ok := strings.Cut(h, ":")
		if !ok || strings.TrimSpace(k) == "" {
			return Reply{Code: ExitUsage, Text: "请求头要写成「名字: 值」：" + h}
		}
		if strings.EqualFold(strings.TrimSpace(k), "Cookie") {
			return Reply{Code: ExitRefused, Text: "不能自己带 Cookie，登录态由 wt 提供"}
		}
		extra = append(extra, [2]string{strings.TrimSpace(k), strings.TrimSpace(v)})
	}
	r, out, ok := s.curlVisit(ctx, site, method, u, req.Data, extra)
	if !ok {
		return out
	}
	head := fmt.Sprintf("HTTP %d %s\n", r.Status, r.Type)
	if !utf8Text(r.Body) {
		return Reply{Text: head + fmt.Sprintf("（不是文本，%d 字节，没有显示）", len(r.Body))}
	}
	more := ""
	if r.More {
		more = "\n…（内容太长，后面没有取）"
	}
	return Reply{Text: head + "\n" + string(r.Body) + more}
}

// curlText is text on a 粘贴 curl（不开浏览器） site: the page as the
// server sends it, its HTML made text. A page drawn by its own script has
// nothing to read there; the reply says to call its API.
func (s *Service) curlText(ctx context.Context, site Site, u *url.URL) Reply {
	r, out, ok := s.curlVisit(ctx, site, "GET", u, "", nil)
	if !ok {
		return out
	}
	if !strings.Contains(strings.ToLower(r.Type), "html") {
		if !utf8Text(r.Body) {
			return Reply{Text: fmt.Sprintf("%s\n\n（不是文本，%d 字节，没有显示）", r.URL, len(r.Body))}
		}
		return Reply{Text: r.URL.String() + "\n\n" + string(r.Body)}
	}
	title, text := htmlText(r.Body)
	if r := []rune(text); len(r) >= maxText {
		text = string(r[:maxText]) + "\n…（页面太长，后面没有取）"
	}
	if len([]rune(strings.TrimSpace(text))) < 16 {
		text += "\n\n（页面几乎没有文字：这个站点的页面多半是前端脚本画出来的，不开浏览器读不到。用 fetch 调它的接口拿数据。）"
	}
	return Reply{Text: "# " + title + "\n" + r.URL.String() + "\n\n" + text}
}

// curlCheck is the login check of a 粘贴 curl（不开浏览器） site.
func (s *Service) curlCheck(ctx context.Context, site Site, u *url.URL) Reply {
	_, out, ok := s.curlVisit(ctx, site, "GET", u, "", nil)
	if ok {
		return Reply{}
	}
	return out
}

var (
	htmlDrop  = regexp.MustCompile(`(?is)<(script|style|noscript|template|svg)\b.*?</(script|style|noscript|template|svg)\s*>|<!--.*?-->`)
	htmlBreak = regexp.MustCompile(`(?i)<(br|p|/p|div|/div|li|/li|tr|/tr|h[1-6]|/h[1-6]|table|/table|section|/section|pre|/pre|hr)\b[^>]*>`)
	htmlCell  = regexp.MustCompile(`(?i)</t[dh]\s*>`)
	htmlTag   = regexp.MustCompile(`(?s)<[^>]*>`)
	htmlTitle = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title\s*>`)
	htmlSpace = regexp.MustCompile(`[ \r\f\v\x{a0}]+`)
)

// htmlText is an HTML page's title and its text, a line per block.
func htmlText(b []byte) (title, text string) {
	s := string(b)
	if m := htmlTitle.FindStringSubmatch(s); m != nil {
		title = strings.TrimSpace(html.UnescapeString(htmlTag.ReplaceAllString(m[1], "")))
	}
	s = htmlTitle.ReplaceAllString(s, "")
	s = htmlDrop.ReplaceAllString(s, "")
	s = htmlBreak.ReplaceAllString(s, "\n")
	s = htmlCell.ReplaceAllString(s, "\t")
	s = html.UnescapeString(htmlTag.ReplaceAllString(s, ""))
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.Trim(htmlSpace.ReplaceAllString(l, " "), " \t"); l != "" {
			lines = append(lines, l)
		}
	}
	return title, strings.Join(lines, "\n")
}

// importCurlSite keeps the pasted curls of a 粘贴 curl（不开浏览器） site
// (the whole request: headers and cookies, replacing what was kept) and
// checks the site with them at once.
func (s *Service) importCurlSite(ctx context.Context, site Site, curls []Curl) (string, error) {
	p, err := curlProfileFrom(site, curls)
	if err != nil {
		return "", err
	}
	if err := s.saveCurlProfile(site.ID, p); err != nil {
		return "", ErrInvalid{"curl 没能存下来：" + err.Error()}
	}
	now := time.Now().UnixMilli()
	if err := s.st.update(func(c *Config) error {
		for i := range c.Sites {
			if c.Sites[i].ID == site.ID {
				c.Sites[i].Imported, c.Sites[i].Keep = now, true
			}
		}
		return nil
	}); err != nil {
		return "", err
	}
	s.mu.Lock()
	delete(s.alerted, site.ID)
	s.mu.Unlock()
	nh, nc := p.counts()
	s.logf("wt: kept a pasted curl for %s (%d headers, %d cookies)", site.ID, nh, nc)
	site, _ = s.st.get().Site(site.ID)
	ch := s.check(ctx, site)
	msg := fmt.Sprintf("已保存这条 curl（%d 个请求头、%d 个 cookie）。", nh, nc)
	if ch.State == "ok" {
		return msg + "检查了一下：能用。之后 AI 访问这个站点都用它发请求，不开浏览器；每 20 分钟用它请求一次，让登录一直有效。失效了会提醒你重新粘贴。", nil
	}
	return msg + "检查了一下还不行：" + ch.Text + "。换一条这个站点自己调接口的请求再复制试试。", nil
}

// migrateTokenSites moves the sites whose 粘贴 curl 导入登录 kept an
// Authorization token for the dedicated Chrome (token_imported, before
// 粘贴 curl（不开浏览器）) to the new kind: the token is their pasted
// request's Authorization header. Their cookies stayed in the dedicated
// Chrome; a fresh paste brings them.
func (s *Service) migrateTokenSites() {
	var ids []string
	for _, st := range s.st.get().Sites {
		if st.TokenImported {
			ids = append(ids, st.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	for _, id := range ids {
		if tok := s.siteToken(id); tok != "" {
			if err := s.saveCurlProfile(id, curlProfile{Headers: [][2]string{{"Authorization", tok}}}); err != nil {
				s.logf("wt: moving %s to a pasted curl: %v", id, err)
				continue
			}
		}
		s.deleteSiteToken(id)
	}
	if err := s.st.update(func(c *Config) error {
		for i := range c.Sites {
			if c.Sites[i].TokenImported {
				c.Sites[i].Browser, c.Sites[i].TokenImported, c.Sites[i].Account, c.Sites[i].Keep = BrowserCurl, false, "", true
			}
		}
		return nil
	}); err != nil {
		s.logf("wt: moving sites to a pasted curl: %v", err)
		return
	}
	s.logf("wt: moved %s to 粘贴 curl（不开浏览器）", strings.Join(ids, ", "))
}
