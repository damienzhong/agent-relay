// Package larksetup is the Lark channel's part of the setup page (task 17,
// the setup.ChannelProvider of task 15; design「Lark 国际版」and「验通」):
// the scan path (the SDK's device registration with the minimal
// template, a QR code made here, the brand check), the existing-app path
// (create and grant, paste the credentials, the long connection online
// before the event subscription is saved, publish to oneself), the
// one-time code binding with the scan's open_id check, the welcome text,
// the verification (message, card sent, card updated, button) and the
// optional bot menu. Items the platform cannot be asked about are only
// recorded (P25, P26).
package larksetup

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/im/lark"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/setup"
)

// SecretStore is the secret file (internal/secret): the scan's secret is
// written, a pasted one moved to the app's account and read back.
type SecretStore interface {
	Get(service, account string) (string, error)
	Set(service, account, value string) error
	Delete(service, account string) error
}

// Cards is the card renderer (*card.Notifier): the verification card and
// the welcome text.
type Cards interface {
	Verify(ctx context.Context, v card.VerifyCard) (card.Delivery, error)
	Text(chat scheduler.Chat, replyTo, text string)
}

// Config wires a Provider.
type Config struct {
	Channel *lark.Channel // the channel whose long connections are shared
	DB      *sql.DB       // AgentRelay's database: bindings and workspaces
	Secrets SecretStore
	Cards   Cards
	// StateFile keeps the provider's progress (no secrets), for example
	// <app data>/lark-setup.json.
	StateFile string
	// AccountsURL, BootstrapURL and ConfirmPage are the device
	// registration's Lark accounts domain, the domain it begins on and the
	// page the QR code opens; empty are the constants of the same names
	// (tests use httptest).
	AccountsURL  string
	BootstrapURL string
	ConfirmPage  string
	// DefaultMode is the mode before the owner chose one: ModeScan (the
	// setup page's default), ModeOwn when the earlier bridge's App ID was
	// found; empty is ModeExisting (创建或选择应用).
	DefaultMode string
	// OldBridgeApp is the earlier Lark bridge's App ID (setup.OldBridgeApp),
	// or "": 「用已有的应用」 fills it in and warns that the two would share
	// the app's messages.
	OldBridgeApp string
	// OldBridgeRunning reports whether the earlier bridge runs now and how
	// to stop it (setup.OldBridgeRunning); nil is never. While it runs,
	// 「用已有的应用」 with its App ID does not connect: the two would share
	// the app's messages (P48).
	OldBridgeRunning func(context.Context) (setup.OldBridgeProc, error)
	// StopOldBridge stops it for 「帮我停掉旧桥接」 (setup.StopOldBridge);
	// nil offers only the command.
	StopOldBridge func(context.Context) error
	// MenuEnabled reports the setup page's 「Lark 机器人菜单」 option
	// (setup.Settings.LarkMenu); nil is off.
	MenuEnabled func() bool
	// Location of the times shown; nil is time.Local.
	Location *time.Location
	Now      func() time.Time
	Logf     func(format string, args ...any)
}

// Provider implements setup.ChannelProvider for Lark. Safe for concurrent
// use.
type Provider struct {
	cfg       Config
	ch        *lark.Channel
	secrets   SecretStore
	cards     Cards
	accounts  string
	bootstrap string
	page      string
	loc       *time.Location
	now       func() time.Time
	ctx       context.Context
	cancel    context.CancelFunc
	unhook    []func()

	mu       sync.Mutex
	st       state
	scan     *scan
	code     *challenge
	prevCode *challenge
	voided   bool
	cand     *candidate
	tried    *attempt
	trials   map[int64]*trial
	menuSeen time.Time
	// The first message (firstcontact.go).
	armedAt   time.Time
	botNames  map[string]string
	contacts  []*contact
	refused   map[string]bool
	recontact map[int64]im.Binding // drafts whose first message was lost
}

var _ setup.ChannelProvider = (*Provider)(nil)

// New loads the provider's state and, when an app is being configured,
// reads its secret and keeps its long connection up (Channel.Hold).
func New(cfg Config) (*Provider, error) {
	if cfg.Channel == nil || cfg.DB == nil || cfg.Secrets == nil || cfg.Cards == nil || cfg.StateFile == "" {
		return nil, errors.New("larksetup: Channel, DB, Secrets, Cards and StateFile are required")
	}
	st, err := loadState(cfg.StateFile)
	if err != nil {
		return nil, err
	}
	if st.Mode == "" && st.AppID == "" && cfg.DefaultMode != "" {
		st.Mode = cfg.DefaultMode
	}
	p := &Provider{cfg: cfg, ch: cfg.Channel, secrets: cfg.Secrets, cards: cfg.Cards, accounts: cfg.AccountsURL,
		loc: cfg.Location, now: cfg.Now, st: st, trials: map[int64]*trial{}}
	p.bootstrap, p.page = cfg.BootstrapURL, cfg.ConfirmPage
	if p.accounts == "" {
		p.accounts = AccountsURL
	}
	if p.bootstrap == "" {
		p.bootstrap = BootstrapURL
	}
	if p.page == "" {
		p.page = ConfirmPage
	}
	if p.loc == nil {
		p.loc = time.Local
	}
	if p.now == nil {
		p.now = time.Now
	}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	if st.AppID != "" {
		if sec, err := p.secrets.Get(lark.KeychainService, st.AppID); err == nil && sec != "" {
			p.ch.Hold(st.AppID, sec)
		}
	}
	p.unhook = []func(){p.ch.AddHook(p.onFirst), p.ch.AddHook(p.onCode), p.ch.AddHook(p.onVerify), p.ch.AddHook(p.onMenu)}
	return p, nil
}

// Close stops a registration in progress and removes the hooks.
func (p *Provider) Close() {
	p.cancel()
	for _, f := range p.unhook {
		f()
	}
}

// ID is "lark".
func (p *Provider) ID() string { return string(lark.ID) }

// Choice is Lark on 「选聊天工具」.
func (p *Provider) Choice() setup.Choice {
	return setup.Choice{Title: "Lark 国际版", Desc: "手机扫码，自动建好机器人，不用复制密钥。已经有自己的应用也可以用。", Icon: "L",
		Color: "lark", Tags: []string{"约 2 分钟", "只支持 Lark 国际版"}, Recommended: "推荐"}
}

// setApp makes app the one being configured: the confirmations, the code
// and the candidate start over. The caller holds p.mu.
func (p *Provider) setApp(mode, app, scanner, brand string) {
	p.st = state{V: 1, Mode: mode, AppID: app, Scanner: scanner, Brand: brand}
	p.code, p.prevCode, p.cand, p.tried, p.voided = nil, nil, nil, nil, false
	p.save()
}

// confirm records the owner's confirmation of step. The caller holds p.mu.
func (p *Provider) confirm(done string) {
	if p.st.Done == nil {
		p.st.Done = map[string]int64{}
	}
	if p.st.Done[done] == 0 {
		p.st.Done[done] = p.now().UnixMilli()
	}
	if done == donePublish {
		p.st.Review = 0
	}
	p.save()
}

// save writes the state; the caller holds p.mu.
func (p *Provider) save() {
	if err := saveState(p.cfg.StateFile, p.st); err != nil {
		p.logf("lark setup: saving the state: %v", err)
	}
}

func (p *Provider) menuOn() bool {
	return p.cfg.MenuEnabled != nil && p.cfg.MenuEnabled()
}

// firstStepKey is the first step of the current mode.
func (p *Provider) firstStepKey() string {
	switch p.st.mode() {
	case ModeExisting:
		return key(stepCred)
	case ModeOwn:
		return key(stepOwn)
	}
	return key(stepScan)
}

func (p *Provider) logf(format string, args ...any) {
	if p.cfg.Logf != nil {
		p.cfg.Logf(format, args...)
	}
}
