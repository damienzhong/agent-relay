// Package dingtalksetup is the DingTalk channel's part of the setup page
// (task 16, the setup.ChannelProvider of task 15; design「钉钉企业应用机器人」
// and「验通」): the developer permission first (with a note for the
// administrator, the progress kept), then the developer console's pages in
// order with a check each: create the internal app, paste the Client ID and
// Client Secret once (keychain; the Stream connection right away, the
// credentials and the connection reported apart), add the robot with
// Stream mode (the icon and preview image come with the package), grant
// the send permission, publish to oneself; then the one-time code binding
// (owner.go's rules: 10 minutes, once, for the app being configured, the
// corp, the staffId and a private chat), the welcome text, and the
// verification (message, card sent, card updated; DingTalk has no button).
// What the app's credentials cannot ask about is only recorded (P29).
package dingtalksetup

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"agentrelay/internal/card"
	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/setup"
)

// SecretStore is the secret file (internal/secret): a pasted secret is read
// from the pending account, moved to the app's account and read back.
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

// Assets are the robot's icon (240×240) and its message preview image,
// relative to the app's resources: the packaging task puts them there.
var Assets = []string{"assets/agentrelay-240.png", "assets/agentrelay-preview.png"}

// TemplateFile is the import notes of the AgentRelay card template for
// the DingTalk card platform, in the app's resources; the template
// (agentrelay-card.json) is next to it.
const TemplateFile = "assets/dingtalk/agentrelay-card.md"

// TemplateJSON is the template itself, which the owner imports.
const TemplateJSON = "assets/dingtalk/agentrelay-card.json"

// Config wires a Provider.
type Config struct {
	Channel *dingtalk.Channel // the channel whose Stream connections are shared
	DB      *sql.DB           // AgentRelay's database: bindings and workspaces
	Secrets SecretStore
	Cards   Cards
	// StateFile keeps the provider's progress (no secrets), for example
	// <app data>/dingtalk-setup.json.
	StateFile string
	// RevealAssets puts the files (paths relative to the app's resources) where
	// the owner can pick them and shows them in Finder, for 「下载图标和预览图」
	// and 「显示卡片模板」. nil: the page says they are in the app's resources.
	RevealAssets func(ctx context.Context, paths []string) error
	// Location of the times shown; nil is time.Local.
	Location *time.Location
	Now      func() time.Time
	Logf     func(format string, args ...any)
}

// Provider implements setup.ChannelProvider for DingTalk. Safe for
// concurrent use.
type Provider struct {
	cfg     Config
	ch      *dingtalk.Channel
	secrets SecretStore
	cards   Cards
	loc     *time.Location
	now     func() time.Time
	ctx     context.Context
	cancel  context.CancelFunc
	unhook  []func()

	mu       sync.Mutex
	st       state
	code     *challenge
	prevCode *challenge
	voided   bool // the previous code was voided (「不是我」) or used
	unseen   bool // the previous code expired with no message at all
	cand     *candidate
	tried    *attempt
	trials   map[int64]*trial
}

var _ setup.ChannelProvider = (*Provider)(nil)

// New loads the provider's state and, when an app's credentials were
// accepted, reads its secret and keeps its Stream connection up
// (Channel.Hold).
func New(cfg Config) (*Provider, error) {
	if cfg.Channel == nil || cfg.DB == nil || cfg.Secrets == nil || cfg.Cards == nil || cfg.StateFile == "" {
		return nil, errors.New("dingtalksetup: Channel, DB, Secrets, Cards and StateFile are required")
	}
	st, err := loadState(cfg.StateFile)
	if err != nil {
		return nil, err
	}
	p := &Provider{cfg: cfg, ch: cfg.Channel, secrets: cfg.Secrets, cards: cfg.Cards, loc: cfg.Location, now: cfg.Now, st: st,
		trials: map[int64]*trial{}}
	if p.loc == nil {
		p.loc = time.Local
	}
	if p.now == nil {
		p.now = time.Now
	}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	if st.AppID != "" {
		if sec, err := p.secrets.Get(dingtalk.KeychainService, st.AppID); err == nil && sec != "" {
			p.ch.Hold(st.AppID, sec)
		}
	}
	p.unhook = []func(){p.ch.AddHook(p.onCode), p.ch.AddHook(p.onVerify)}
	return p, nil
}

// Close ends the verifications in progress and removes the hooks.
func (p *Provider) Close() {
	p.cancel()
	for _, f := range p.unhook {
		f()
	}
}

// ID is "dingtalk".
func (p *Provider) ID() string { return string(dingtalk.ID) }

// Choice is DingTalk on 「选聊天工具」.
func (p *Provider) Choice() setup.Choice {
	return setup.Choice{Title: "钉钉", Desc: "在钉钉开发者后台建一个只有你能看到的机器人。一般要请公司的钉钉管理员帮忙。", Icon: "钉",
		Color: "dingtalk", Tags: []string{"约 15 分钟", "需要开发者权限", "可能要等管理员"}}
}

// setApp makes app the one being configured: the confirmations after the
// credentials, the code and the candidate start over. The caller holds
// p.mu.
func (p *Provider) setApp(app string) {
	keep := map[string]int64{}
	if t := p.st.Done[doneApp]; t != 0 {
		keep[doneApp] = t
	}
	p.st = state{V: 1, Perm: p.st.Perm, AppID: app, Done: keep}
	p.code, p.prevCode, p.cand, p.tried, p.voided, p.unseen = nil, nil, nil, nil, false, false
	p.save()
}

// confirm records the owner's confirmation of a step. The caller holds
// p.mu.
func (p *Provider) confirm(done string) {
	if p.st.Done == nil {
		p.st.Done = map[string]int64{}
	}
	if p.st.Done[done] == 0 {
		p.st.Done[done] = p.now().UnixMilli()
	}
	delete(p.st.Review, done)
	p.save()
}

// review records that a step waits for an administrator. The caller holds
// p.mu.
func (p *Provider) review(done string) {
	if p.st.Review == nil {
		p.st.Review = map[string]int64{}
	}
	p.st.Review[done] = p.now().UnixMilli()
	p.save()
}

// save writes the state; the caller holds p.mu.
func (p *Provider) save() {
	if err := saveState(p.cfg.StateFile, p.st); err != nil {
		p.logf("dingtalk setup: saving the state: %v", err)
	}
}

func (p *Provider) logf(format string, args ...any) {
	if p.cfg.Logf != nil {
		p.cfg.Logf(format, args...)
	}
}

var _ setup.Reconfigurable = (*Provider)(nil)

// Reconfigure is 「重新配置应用」: no app is being configured, so 「贴凭据」
// takes the line's app (a new Client Secret) or another app. The line
// keeps its connection (an effective line's app is connected without
// Hold).
func (p *Provider) Reconfigure(context.Context) error {
	p.mu.Lock()
	old := p.st.AppID
	p.setApp("")
	p.mu.Unlock()
	if old != "" {
		p.ch.Release(old)
	}
	return nil
}

// Entered reports whether credentials were accepted since Reconfigure,
// and whether they are those of bindingApp (a binding's app_id, the
// Client ID and the robot's chatbotUserId).
func (p *Provider) Entered(bindingApp string) (entered, same bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.st.AppID != "", p.st.AppID != "" && p.st.AppID == dingtalk.ClientOf(bindingApp)
}

// Connection is the app's Stream connection: online, or the reason it is
// not (dingtalk.ConnNoSecret and the other connection codes).
func (p *Provider) Connection(app string) (bool, string) {
	st := p.ch.Status(dingtalk.ClientOf(app))
	return st.Online(), st.Code
}
