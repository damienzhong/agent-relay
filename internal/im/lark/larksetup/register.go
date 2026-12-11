package larksetup

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/scene/registration"
	"github.com/skip2/go-qrcode"

	"agentrelay/internal/im/lark"
)

// The device registration (verification/probes.md P44). Lark's own
// confirmation page /page/launcher does not open on Lark international (the
// phone says 「链接已经失效」), and the Feishu page refuses Lark accounts. Like
// the official lark-cli (internal/auth/app_registration.go), the
// registration begins on the Feishu accounts domain (only a one-time device
// code is exchanged there), the QR code is Lark's /page/cli page, and the
// polling moves to the Lark accounts domain as soon as the scanner turns
// out to be on Lark: the app's secret comes from the Lark domain only.
const (
	// AccountsURL is the Lark international accounts domain.
	AccountsURL = "https://accounts.larksuite.com"
	// BootstrapURL is where the registration begins.
	BootstrapURL = "https://accounts.feishu.cn"
	// ConfirmPage is the confirmation page the QR code opens.
	ConfirmPage = "https://open.larksuite.com/page/cli"
)

// confirmURL moves the SDK's authorization URL onto the confirmation page,
// keeping its query (user_code and the SDK's parameters; the page ignores
// the name and the description).
func confirmURL(raw, page string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	pg, err := url.Parse(page)
	if err != nil {
		return raw
	}
	pg.RawQuery = u.RawQuery
	return pg.String()
}

// The minimal template (design「扫码新建」): the private chat's messages,
// sending and updating as the bot, the message resources, the message
// event and the card callback; the bot menu event when the menu is on.
var (
	scopes    = []string{"im:message.p2p_msg:readonly", "im:message:send_as_bot", "im:resource"}
	events    = []string{"im.message.receive_v1"}
	menuEvent = "application.bot.menu_v6"
	callbacks = []string{"card.action.trigger"}
)

// Scan failure codes (Item.Code of 机器人已创建 or 是 Lark 国际版).
const (
	CodeQRExpired      = "qr_expired"      // nobody confirmed within the link's life
	CodeScanDenied     = "scan_denied"     // the owner (or the tenant) refused on the phone
	CodeWrongBrand     = "wrong_brand"     // a Feishu account scanned
	CodeRegisterFailed = "register_failed" // the registration answered another error
	CodeNetwork        = "network"         // the accounts domain did not answer
	CodeKeychain       = "keychain_failed" // the secret could not be stored in the secret file
	CodeCredentials    = "bad_credentials" // the platform refuses the App ID and App Secret
	CodeSecretMissing  = "secret_missing"  // the secret is not in the secret file
	CodeNoApp          = "no_app"          // no app yet: an earlier step first
	CodeNotOnline      = "not_online"      // the long connection is down
	CodeConnRefused    = "connection_refused"
)

// qrWait bounds how long Check waits for the QR code after starting the
// registration.
var qrWait = 10 * time.Second

// scan is one device registration (registration.RegisterApp) in progress
// or ended.
type scan struct {
	cancel  context.CancelFunc
	started time.Time
	url     string
	image   string // data URL of the QR code
	expires time.Time
	ready   chan struct{} // closed when the QR code is known or the run ended
	once    sync.Once

	done     bool
	code     string // failure code; "" after a success
	detail   string
	reported bool // a failure was shown once; the next Check starts anew
}

func (s *scan) signal() { s.once.Do(func() { close(s.ready) }) }

// startScan begins a registration and waits until its QR code is known or
// it failed. The caller holds no lock.
func (p *Provider) startScan(ctx context.Context) {
	rctx, cancel := context.WithCancel(p.ctx)
	sc := &scan{cancel: cancel, started: time.Now(), ready: make(chan struct{})}
	p.mu.Lock()
	if old := p.scan; old != nil && old.cancel != nil {
		old.cancel()
	}
	p.scan = sc
	menu := p.menuOn()
	p.mu.Unlock()
	preset := false
	addons := &registration.AppAddons{Preset: &preset,
		Scopes:    registration.AppAddonsScopes{Tenant: scopes},
		Events:    registration.AppAddonsEvents{Items: registration.AppAddonsEventItems{Tenant: append([]string(nil), events...)}},
		Callbacks: registration.AppAddonsCallbacks{Items: callbacks}}
	if menu {
		addons.Events.Items.Tenant = append(addons.Events.Items.Tenant, menuEvent)
	}
	opts := &registration.Options{
		Source:     "agentrelay",
		Domain:     p.bootstrap,
		LarkDomain: p.accounts,
		AppPreset:  &registration.AppPreset{Name: "AgentRelay · {user}", Desc: "在手机上给自己 Mac 上的 AI 助手派任务"},
		Addons:     addons,
		CreateOnly: true,
		OnQRCode: func(info *registration.QRCodeInfo) {
			img, link := "", confirmURL(info.URL, p.page)
			if png, err := qrcode.Encode(link, qrcode.Medium, 320); err == nil {
				img = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
			}
			p.mu.Lock()
			sc.url, sc.image = link, img
			sc.expires = p.now().Add(time.Duration(info.ExpireIn) * time.Second)
			p.mu.Unlock()
			sc.signal()
		},
	}
	lark.QuietStdout() // RegisterApp prints "tenant brand: …"
	go func() {
		res, err := registration.RegisterApp(rctx, opts)
		p.finishScan(sc, res, err)
		sc.signal()
	}()
	t := time.NewTimer(qrWait)
	defer t.Stop()
	select {
	case <-sc.ready:
	case <-t.C:
	case <-ctx.Done():
	}
}

// finishScan takes the registration's outcome: on success the brand is
// checked (tenant_brand must be lark when given; the credentials must work
// on open.larksuite.com either way), the secret goes to the secret file, the
// app becomes the one being configured and its long connection starts.
func (p *Provider) finishScan(sc *scan, res *registration.RegisterAppResult, err error) {
	code, detail := "", ""
	var expired *registration.ExpiredError
	var denied *registration.AccessDeniedError
	var regErr *registration.RegisterAppError
	switch {
	case err == nil && (res == nil || res.ClientID == "" || res.ClientSecret == ""):
		code, detail = CodeRegisterFailed, "no credentials in the answer"
	case err == nil:
		code, detail = p.adopt(res)
	case errors.Is(err, context.Canceled):
		return // regenerated, switched to an existing app, or closing
	case errors.As(err, &expired), errors.Is(err, context.DeadlineExceeded):
		// The SDK's poll context ends with the link's life: during the
		// wait it says ExpiredError, during a poll request the request's
		// deadline error.
		code = CodeQRExpired
	case errors.As(err, &denied):
		code = CodeScanDenied
	case errors.As(err, &regErr):
		code, detail = CodeRegisterFailed, regErr.Code
	default:
		code = CodeNetwork
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.scan != sc {
		return
	}
	sc.done, sc.code, sc.detail = true, code, detail
}

// adopt makes a registered app the one being configured.
func (p *Provider) adopt(res *registration.RegisterAppResult) (code, detail string) {
	brand, openID := "", ""
	if res.UserInfo != nil {
		brand, openID = res.UserInfo.TenantBrand, res.UserInfo.OpenID
	}
	if brand != "" && brand != "lark" {
		return CodeWrongBrand, brand
	}
	ctx, cancel := context.WithTimeout(p.ctx, 20*time.Second)
	defer cancel()
	switch err := p.ch.CheckCredentials(ctx, res.ClientID, res.ClientSecret); {
	case errors.Is(err, lark.ErrBadCredentials):
		// Not accepted on the Lark international domain: a Feishu app.
		return CodeWrongBrand, "credentials refused by open.larksuite.com"
	case err != nil:
		detail = "credentials not checked yet: network"
	}
	if err := p.secrets.Set(lark.KeychainService, res.ClientID, res.ClientSecret); err != nil {
		return CodeKeychain, ""
	}
	p.mu.Lock()
	p.setApp(ModeScan, res.ClientID, openID, brand)
	p.mu.Unlock()
	p.ch.Hold(res.ClientID, res.ClientSecret)
	return "", detail
}
