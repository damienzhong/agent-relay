package wt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ChromePaths are where Google Chrome is looked for.
func ChromePaths(home string) []string {
	const app = "Google Chrome.app/Contents/MacOS/Google Chrome"
	return []string{filepath.Join("/Applications", app), filepath.Join(home, "Applications", app)}
}

// FindChrome is the first Chrome of ChromePaths that exists, "" none.
func FindChrome(home string) string {
	for _, p := range ChromePaths(home) {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

// ErrNoChrome: Google Chrome is not installed.
var ErrNoChrome = errors.New("wt: Google Chrome is not installed")

// Browser is the dedicated Chrome: its own profile (Dir) holds the sites'
// logins. It starts headless when needed and stops after IdleAfter
// without use; for the owner's login once on the computer it starts with
// a window (headed) that closes by itself once the owner is logged in
// (OpenForLogin's done), at LoginDone, when the owner closes its tabs, or
// HeadedFor after it opened. The window is the owner's: work waits up to
// HeadedWait for it to close and only then runs in it, in a tab in the
// background, never brought to the front. DevTools goes over pipes only
// AgentRelay holds: no port another process could use.
type Browser struct {
	Bin       string
	Dir       string
	IdleAfter time.Duration
	HeadedFor time.Duration
	// HeadedWait is how long work waits for the owner's login window to
	// close; 0 does not wait.
	HeadedWait time.Duration
	Logf       func(format string, args ...any)

	mu        sync.Mutex
	cmd       *exec.Cmd
	conn      *cdp
	headed    bool
	headedEnd chan struct{} // closed when the window's Chrome stops
	headedAt  time.Time
	closeIdle bool // stop the window's Chrome once no work runs in it
	ua        string
	done      chan struct{} // closed when cmd exits
	last      time.Time
	timer     *time.Timer
	busy      int
	// savedSession is the session cookies sessionFile has (JSON).
	savedSession []byte
	// work are the tabs work opened (newPage), by target ID: in the
	// owner's login window they are not the owner's, so watch does not
	// take one on the site for the owner logged in.
	work map[string]bool
}

// watchEvery is how often the owner's login window is looked at.
var watchEvery = 2 * time.Second

func (b *Browser) logf(format string, args ...any) {
	if b.Logf != nil {
		b.Logf(format, args...)
	}
}

// args are Chrome's flags. The mock keychain keeps the profile's cookies
// readable in both modes without a keychain prompt; DevTools is on the
// pipes start gives Chrome, never on a port. Chrome left to itself wakes
// Google's updater about 20 seconds after it starts; started by
// AgentRelay, the updater counts as AgentRelay's, and macOS stops it
// changing Google Chrome.app with 「“AgentRelay” was prevented from
// modifying apps on your Mac」. The owner's own Chrome keeps updating.
func (b *Browser) args(headed bool) []string {
	a := []string{"--user-data-dir=" + b.Dir, "--remote-debugging-pipe",
		"--no-first-run", "--no-default-browser-check", "--use-mock-keychain", "--password-store=basic",
		"--disable-sync", "--disable-updater-scheduler", "--disable-features=Translate,MediaRouter", "--window-size=1440,900"}
	a = append(a, testFlags...)
	if !headed || testNoWindow {
		a = append(a, "--headless=new", "--hide-scrollbars", "--mute-audio")
	}
	return append(a, "about:blank")
}

// acquire returns the connection, starting Chrome headless when none
// runs; release must follow. While the owner's login window is open it
// waits for it to close (HeadedWait, and a minute before ctx ends at
// most); headed says the work runs in that window's Chrome after all.
func (b *Browser) acquire(ctx context.Context) (c *cdp, ua string, headed bool, err error) {
	wait := b.HeadedWait
	if d, ok := ctx.Deadline(); ok && time.Until(d)-time.Minute < wait {
		wait = time.Until(d) - time.Minute
	}
	until := time.Now().Add(wait)
	b.mu.Lock()
	for b.conn != nil && b.headed && time.Now().Before(until) {
		end := b.headedEnd
		b.mu.Unlock()
		select {
		case <-end:
		case <-time.After(time.Until(until)):
		case <-ctx.Done():
			return nil, "", false, ctx.Err()
		}
		b.mu.Lock()
	}
	defer b.mu.Unlock()
	if b.conn == nil {
		if err := b.start(ctx, false, ""); err != nil {
			return nil, "", false, err
		}
	}
	b.busy++
	if !b.headed {
		b.last = time.Now() // work keeps headless Chrome open, not the window
	}
	return b.conn, b.ua, b.headed, nil
}

func (b *Browser) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy--
	b.saveSession(b.conn)
	if b.headed && b.closeIdle && b.busy == 0 {
		b.stop()
		return
	}
	if !b.headed {
		b.last = time.Now()
	}
	b.arm()
}

// arm schedules the idle stop (mu held).
func (b *Browser) arm() {
	if b.timer != nil {
		b.timer.Stop()
	}
	if b.headed {
		// The window is open HeadedFor from when it opened, whatever runs.
		if b.HeadedFor <= 0 {
			return
		}
		b.timer = time.AfterFunc(time.Until(b.headedAt.Add(b.HeadedFor)), func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.conn != nil && b.headed {
				b.logf("wt: the login window was open for %s; closing it", b.HeadedFor)
				b.endWindow()
			}
		})
		return
	}
	wait := b.IdleAfter
	if wait <= 0 {
		return
	}
	b.timer = time.AfterFunc(wait, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.conn != nil && b.busy == 0 && time.Since(b.last) >= wait-time.Second {
			b.logf("wt: the dedicated Chrome was idle; stopping it")
			b.stop()
		}
	})
}

// endWindow stops the window's Chrome (mu held), once the work running in
// it is done.
func (b *Browser) endWindow() {
	if b.busy > 0 {
		b.closeIdle = true
		return
	}
	b.stop()
}

// start launches Chrome (mu held). DevTools goes over two pipes (Chrome's
// fd 3 and 4, --remote-debugging-pipe): nothing listens on a port. Chrome
// opens on about:blank and gets the session cookies sessionFile kept
// before it goes to open.
func (b *Browser) start(ctx context.Context, headed bool, open string) error {
	if b.Bin == "" {
		return ErrNoChrome
	}
	if err := os.MkdirAll(b.Dir, 0o700); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(b.Dir, "DevToolsActivePort")) // from versions with a port
	// Chrome reads commands from inR (its fd 3) and writes to outW (its fd 4).
	inR, inW, err := os.Pipe()
	if err != nil {
		return err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return err
	}
	cmd := exec.Command(b.Bin, b.args(headed)...)
	cmd.ExtraFiles = []*os.File{inR, outW}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	inR.Close()
	outW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		return fmt.Errorf("wt: start Chrome: %w", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
		b.mu.Lock()
		if b.cmd == cmd {
			if b.conn != nil {
				b.conn.close()
			}
			b.cmd, b.conn = nil, nil
			b.endHeaded()
		}
		b.mu.Unlock()
	}()
	conn := pipeCDP(inW, outR)
	var v struct {
		UserAgent string `json:"userAgent"`
	}
	vctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	err = conn.call(vctx, "", "Browser.getVersion", nil, &v)
	cancel()
	if err != nil {
		conn.close()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		select {
		case <-done:
			return errors.New("wt: Chrome quit at start (is the profile in use by another Chrome?)")
		case <-time.After(time.Second):
		}
		return fmt.Errorf("wt: Chrome did not answer on DevTools within 20 seconds: %w", err)
	}
	b.restoreSession(ctx, conn)
	if open != "" {
		conn.openFirst(ctx, open)
	}
	b.cmd, b.conn, b.headed, b.done = cmd, conn, headed, done
	if headed {
		b.headedEnd, b.headedAt, b.closeIdle = make(chan struct{}), time.Now(), false
	}
	b.ua = strings.Replace(v.UserAgent, "HeadlessChrome", "Chrome", 1)
	b.last = time.Now()
	b.arm()
	return nil
}

// stop ends Chrome (mu held): Browser.close, then a kill after 5 seconds.
func (b *Browser) stop() {
	if b.cmd == nil {
		return
	}
	cmd, conn, done := b.cmd, b.conn, b.done
	b.cmd, b.conn = nil, nil
	b.endHeaded()
	if b.timer != nil {
		b.timer.Stop()
	}
	if conn != nil {
		b.saveSession(conn)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = conn.call(ctx, "", "Browser.close", nil, nil)
		cancel()
		conn.close()
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
	}
}

// endHeaded marks the window gone (mu held).
func (b *Browser) endHeaded() {
	if b.headedEnd != nil {
		close(b.headedEnd)
		b.headedEnd = nil
	}
	b.headed, b.closeIdle = false, false
}

// Close stops Chrome.
func (b *Browser) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stop()
}

// Running reports whether Chrome runs, and with a window.
func (b *Browser) Running() (running, headed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conn != nil, b.headed
}

// OpenForLogin restarts Chrome with a window on url for the owner to log
// in by hand; the profile keeps what they do. The window closes by itself
// once one of its tabs is at an address done accepts without a password
// box (the owner is logged in; loggedIn is called then), or the owner
// closed its tabs.
func (b *Browser) OpenForLogin(ctx context.Context, url string, done func(href string) bool, loggedIn func()) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil && b.headed {
		var t struct {
			TargetID string `json:"targetId"`
		}
		return b.conn.call(ctx, "", "Target.createTarget", map[string]any{"url": url}, &t)
	}
	if b.busy > 0 {
		return ErrBusy
	}
	b.stop()
	if err := b.start(ctx, true, url); err != nil {
		return err
	}
	go b.watch(b.conn, b.headedEnd, done, loggedIn)
	return nil
}

// ErrBusy: the dedicated Chrome is reading a site for the AI right now.
var ErrBusy = errors.New("wt: the dedicated Chrome is in use")

// watch looks at the owner's login window every watchEvery until it is
// gone: the owner logged in (one of the owner's tabs at an address done
// accepts, without a password box, at two looks in a row: a site's page
// that goes on to its login page with script, or a sign-in callback on
// the way back, is there only a moment) or closed its tabs ends it. The
// tabs work opened in this Chrome are not the owner's.
func (b *Browser) watch(c *cdp, end chan struct{}, done func(href string) bool, loggedIn func()) {
	streak := map[string]int{}
	for {
		select {
		case <-end:
			return
		case <-time.After(watchEvery):
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var r struct {
			TargetInfos []struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				URL      string `json:"url"`
			} `json:"targetInfos"`
		}
		err := c.call(ctx, "", "Target.getTargets", nil, &r)
		ok, pages := false, 0
		seen := map[string]int{}
		b.mu.Lock()
		work := make(map[string]bool, len(b.work))
		for id := range b.work {
			work[id] = true
		}
		b.mu.Unlock()
		for _, t := range r.TargetInfos {
			if t.Type != "page" || work[t.TargetID] {
				continue
			}
			pages++
			if done != nil && done(t.URL) && !c.password(ctx, t.TargetID) {
				seen[t.TargetID] = streak[t.TargetID] + 1
				ok = ok || seen[t.TargetID] >= 2
			}
		}
		cancel()
		if err != nil {
			continue
		}
		streak = seen
		b.mu.Lock()
		if b.headedEnd == end {
			b.saveSession(c) // the owner may quit Chrome by itself
		}
		b.mu.Unlock()
		if ok || pages == 0 {
			if ok {
				b.logf("wt: the owner is logged in; closing the login window")
			} else {
				b.logf("wt: the owner closed the login window")
			}
			b.mu.Lock()
			if b.headedEnd == end {
				b.endWindow()
			}
			b.mu.Unlock()
			if ok && loggedIn != nil {
				loggedIn()
			}
			return
		}
	}
}

// openFirst loads url in Chrome's first tab (about:blank at start), or a
// new one.
func (c *cdp) openFirst(ctx context.Context, url string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var r struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
		} `json:"targetInfos"`
	}
	if err := c.call(ctx, "", "Target.getTargets", nil, &r); err == nil {
		for _, t := range r.TargetInfos {
			if t.Type != "page" {
				continue
			}
			var a struct {
				SessionID string `json:"sessionId"`
			}
			if c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": t.TargetID, "flatten": true}, &a) != nil {
				break
			}
			err := c.call(ctx, a.SessionID, "Page.navigate", map[string]any{"url": url}, nil)
			_ = c.call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": a.SessionID}, nil)
			if err == nil {
				return
			}
			break
		}
	}
	_ = c.call(ctx, "", "Target.createTarget", map[string]any{"url": url}, nil)
}

// password reports whether tab target shows a password box (or cannot be
// looked at).
func (c *cdp) password(ctx context.Context, target string) bool {
	var a struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, &a); err != nil {
		return true
	}
	defer c.call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": a.SessionID}, nil)
	var r struct {
		Result struct {
			Value pageState `json:"value"`
		} `json:"result"`
	}
	if err := c.call(ctx, a.SessionID, "Runtime.evaluate", map[string]any{"expression": stateJS, "returnByValue": true}, &r); err != nil {
		return true
	}
	return r.Result.Value.Password
}

// LoginDone closes the window's Chrome; the next use starts it headless.
func (b *Browser) LoginDone() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.headed {
		b.endWindow()
	}
}

// page is one tab, attached with its own session.
type page struct {
	c       *cdp
	target  string
	session string
	headed  bool // in the owner's login window's Chrome: never brought to the front
}

func (b *Browser) newPage(ctx context.Context, c *cdp, ua string) (*page, error) {
	var t struct {
		TargetID string `json:"targetId"`
	}
	if err := c.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank", "background": true}, &t); err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.work == nil {
		b.work = map[string]bool{}
	}
	b.work[t.TargetID] = true
	b.mu.Unlock()
	var s struct {
		SessionID string `json:"sessionId"`
	}
	p := &page{c: c, target: t.TargetID}
	fail := func(err error) (*page, error) {
		p.close()
		b.mu.Lock()
		delete(b.work, t.TargetID)
		b.mu.Unlock()
		return nil, err
	}
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": t.TargetID, "flatten": true}, &s); err != nil {
		return fail(err)
	}
	p.session = s.SessionID
	for _, m := range []string{"Page.enable", "Network.enable"} {
		if err := p.call(ctx, m, nil, nil); err != nil {
			return fail(err)
		}
	}
	if ua != "" {
		_ = p.call(ctx, "Emulation.setUserAgentOverride", map[string]any{"userAgent": ua}, nil)
	}
	return p, nil
}

func (p *page) call(ctx context.Context, method string, params, out any) error {
	return p.c.call(ctx, p.session, method, params, out)
}

func (p *page) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = p.c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": p.target}, nil)
}

// ErrUnreachable: the page could not be loaded (DNS, VPN, refused).
type ErrUnreachable struct{ Text string }

func (e ErrUnreachable) Error() string { return "wt: unreachable: " + e.Text }

// testFlags are more Chrome flags, for tests (a test site's own TLS
// certificate); testNoWindow keeps the login window's Chrome headless, so
// tests of it open no window on the screen.
var (
	testFlags    []string
	testNoWindow bool
)

// settle is how long a page gets after its load event to render.
var settle = 1500 * time.Millisecond

// navigate loads url and waits for the load event (30 seconds at most),
// then settle. A load that ends on Chrome's error page for an http://
// address it was sent to (a redirect to http:// a server answers only on
// https://, as zadig's to …/dex/auth) is tried again on https://, as a
// person's Chrome does by itself.
func (p *page) navigate(ctx context.Context, url string) error {
	err := p.navigateOnce(ctx, url)
	var down ErrUnreachable
	if err != nil && !errors.As(err, &down) {
		return err
	}
	if up, ok := p.failedHTTP(ctx); ok {
		if uerr := p.navigateOnce(ctx, up); uerr == nil {
			return nil
		}
	}
	return err
}

// failedHTTP is the https:// address of the http:// one the page failed
// to load (Chrome's error page), if that is where it is.
func (p *page) failedHTTP(ctx context.Context) (string, bool) {
	var href string
	if err := p.eval(ctx, `location.href`, &href); err != nil || !strings.HasPrefix(href, "chrome-error:") {
		return "", false
	}
	var h struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			URL string `json:"url"`
		} `json:"entries"`
	}
	if err := p.call(ctx, "Page.getNavigationHistory", nil, &h); err != nil || h.CurrentIndex < 0 || h.CurrentIndex >= len(h.Entries) {
		return "", false
	}
	u, err := neturl.Parse(h.Entries[h.CurrentIndex].URL)
	if err != nil || u.Scheme != "http" || u.Host == "" {
		return "", false
	}
	u.Scheme = "https"
	return u.String(), true
}

func (p *page) navigateOnce(ctx context.Context, url string) error {
	loaded, stop := p.c.listen(p.session, "Page.loadEventFired")
	defer stop()
	var r struct {
		ErrorText string `json:"errorText"`
	}
	if err := p.call(ctx, "Page.navigate", map[string]any{"url": url}, &r); err != nil {
		return err
	}
	if r.ErrorText != "" {
		return ErrUnreachable{r.ErrorText}
	}
	select {
	case <-loaded:
	case <-time.After(30 * time.Second):
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-time.After(settle):
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// eval runs expr in the page and decodes its value into out.
func (p *page) eval(ctx context.Context, expr string, out any) error {
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := p.call(ctx, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true, "awaitPromise": true}, &r); err != nil {
		return err
	}
	if r.Exception != nil {
		return errors.New("wt: page script: " + r.Exception.Text)
	}
	return json.Unmarshal(r.Result.Value, out)
}

// pageState is where the page ended and whether it asks for a password.
type pageState struct {
	Href     string `json:"href"`
	Title    string `json:"title"`
	Password bool   `json:"password"`
}

const stateJS = `({href: location.href, title: document.title, password: !!Array.from(document.querySelectorAll('input[type=password]')).find(e => e.offsetParent !== null)})`

func (p *page) state(ctx context.Context) (pageState, error) {
	var st pageState
	return st, p.eval(ctx, stateJS, &st)
}

// maxText bounds a page's text.
const maxText = 200_000

func (p *page) text(ctx context.Context) (string, error) {
	var s string
	err := p.eval(ctx, `document.body ? document.body.innerText : ""`, &s)
	if r := []rune(s); len(r) > maxText {
		s = string(r[:maxText]) + "\n…（页面太长，后面没有取）"
	}
	return s, err
}

// maxShotHeight bounds a full-page screenshot.
const maxShotHeight = 12000

func (p *page) screenshot(ctx context.Context, full bool) ([]byte, error) {
	params := map[string]any{"format": "jpeg", "quality": 80}
	if full {
		var m struct {
			CSSContentSize struct {
				Width  float64 `json:"width"`
				Height float64 `json:"height"`
			} `json:"cssContentSize"`
		}
		if err := p.call(ctx, "Page.getLayoutMetrics", nil, &m); err == nil && m.CSSContentSize.Height > 0 {
			h := min(m.CSSContentSize.Height, maxShotHeight)
			params["captureBeyondViewport"] = true
			params["clip"] = map[string]any{"x": 0, "y": 0, "width": max(m.CSSContentSize.Width, 1), "height": h, "scale": 1}
		}
	}
	var r struct {
		Data string `json:"data"`
	}
	if err := p.call(ctx, "Page.captureScreenshot", params, &r); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(r.Data)
}

// cookies are the browser's cookies for url, as an http client sends them.
func (p *page) cookies(ctx context.Context, url string) ([]*http.Cookie, error) {
	var r struct {
		Cookies []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"cookies"`
	}
	if err := p.call(ctx, "Network.getCookies", map[string]any{"urls": []string{url}}, &r); err != nil {
		return nil, err
	}
	out := make([]*http.Cookie, 0, len(r.Cookies))
	for _, c := range r.Cookies {
		out = append(out, &http.Cookie{Name: c.Name, Value: c.Value})
	}
	return out, nil
}

// withPage runs fn on a new tab of the running (or started) Chrome.
func (b *Browser) withPage(ctx context.Context, fn func(p *page, ua string) error) error {
	c, ua, headed, err := b.acquire(ctx)
	if err != nil {
		return err
	}
	defer b.release()
	p, err := b.newPage(ctx, c, ua)
	if err != nil {
		return err
	}
	p.headed = headed
	defer func() {
		p.close()
		b.mu.Lock()
		delete(b.work, p.target)
		b.mu.Unlock()
	}()
	return fn(p, ua)
}
