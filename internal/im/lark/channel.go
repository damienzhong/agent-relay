// Package lark is the Lark (international) channel (task 17, design「平台
// 接入与验通」Lark 国际版): it receives the bound owner's private-chat
// events over the official SDK's long connection (im.message.receive_v1,
// card.action.trigger and application.bot.menu_v6), checks them with
// im.Gate and hands them on as im.Events, answers a button callback with
// the card as it is after the click, and sends, updates and replies with
// cards (card JSON 2.0 from internal/card/lark), texts, images and files
// through the open platform API.
//
// The domain is the SDK's Lark international endpoint (open.larksuite.com)
// and can be injected (tests use httptest). Platform limits are kept here
// too, as a last line behind internal/card: 5 updates a second per
// message, updates within 14 days of sending, 30 KB card bodies (150 KB
// for text), 5 sends a second per chat.
//
// The setup page's provider (larksetup) shares the Channel: one long
// connection per app, because the platform hands an event to one of an
// app's connections at random.
package lark

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"time"

	larksdk "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"agentrelay/internal/im"
)

// BaseURL is the Lark international open platform domain (the SDK's
// LarkBaseUrl): the API and the long connection's endpoint.
var BaseURL = larksdk.LarkBaseUrl

// Config wires a Channel.
type Config struct {
	// DB is AgentRelay's database: the bound owners (binding rows with an
	// effective setup_profile), the chats of bindings and the platform IDs
	// of cards are read from it. Required.
	DB *sql.DB
	// Secrets reads the apps' secrets (internal/secret.File) at the
	// binding's keychain_ref (SecretRef).
	Secrets SecretReader
	// BaseURL is the open platform domain; empty is BaseURL.
	BaseURL string
	// HTTPClient sends the API requests and the long connection's endpoint
	// request; nil is a client with a 30-second timeout.
	HTTPClient *http.Client
	// Latest returns what the card with this platform message shows now
	// (card.Notifier.Latest). A button callback is answered with it; nil
	// answers without a card (the card is updated by the next PATCH).
	Latest func(ctx context.Context, platformID string) (im.Card, error)
	// Reconnected is called when a long connection is back after a drop
	// (card.Notifier.Retry, R7.4). May be nil.
	Reconnected func()
	// Now is the clock of the rate limits and the 14 days; nil is
	// time.Now.
	Now func() time.Time
	// Logf gets diagnostics: app IDs, states and codes, never content.
	Logf func(format string, args ...any)
}

// Hook sees every parsed event before the gate (the setup provider: the
// one-time code, the verification message and button). It returns true
// when it took the event, which then does not reach the scheduler; a
// taken button callback is answered with the card as Latest has it. Hooks
// run on the SDK's goroutine and must return quickly (within 2 seconds
// for a callback).
type Hook func(ctx context.Context, in Inbound) bool

// callbackWait is how long a button callback waits for the scheduler to
// take the click before it is answered (the platform wants an answer
// within 3 seconds); latestWait bounds the Latest that follows.
var (
	callbackWait = 2 * time.Second
	latestWait   = 600 * time.Millisecond
)

// reconcileEvery is how often Receive checks which apps to keep connected.
const reconcileEvery = 30 * time.Second

// Channel is the Lark adapter: im.Adapter and im.Files. Safe for
// concurrent use.
type Channel struct {
	cfg  Config
	base string
	hc   *http.Client
	now  func() time.Time
	gate im.Gate
	disp *dispatcher.EventDispatcher

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	handle  func(im.Event)
	hooks   map[int]Hook
	hookSeq int
	conns   map[string]*conn
	held    map[string]string // app ID → secret: apps the setup page keeps connected
	secrets map[string]string // app ID → secret: every app this channel knows
	// missing are the effective lines' apps whose secret could not be
	// read at the last reconcile, with the reason (ConnNoSecret).
	missing map[string]string
	clients map[string]*client
	sent    map[string]sentMsg // message ID → app and when this channel created it
	updates map[string]*window // message ID → recent updates
	chats   map[string]*window // chat ID → recent sends
	// pending are private chats whose app is known before any binding
	// has them (the setup page's first message): chat ID → app ID.
	pending map[string]string
	kick    chan struct{}
}

type sentMsg struct {
	app string
	at  time.Time
}

// New returns a Channel. It quiets the SDK's standard output lines
// (QuietStdout) before it makes the SDK's event dispatcher.
func New(cfg Config) (*Channel, error) {
	if cfg.DB == nil {
		return nil, errors.New("lark: DB is required")
	}
	QuietStdout()
	c := &Channel{cfg: cfg, base: cfg.BaseURL, hc: cfg.HTTPClient, now: cfg.Now,
		hooks: map[int]Hook{}, conns: map[string]*conn{}, held: map[string]string{}, secrets: map[string]string{}, missing: map[string]string{},
		clients: map[string]*client{}, sent: map[string]sentMsg{}, updates: map[string]*window{}, chats: map[string]*window{},
		pending: map[string]string{}, kick: make(chan struct{}, 1)}
	if c.base == "" {
		c.base = BaseURL
	}
	if c.hc == nil {
		c.hc = &http.Client{Timeout: 30 * time.Second}
	}
	if c.now == nil {
		c.now = time.Now
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	d := dispatcher.NewEventDispatcher("", "")
	d.InitConfig(larkevent.WithLogger(sdkLogger{c}), larkevent.WithLogLevel(larkcore.LogLevelError))
	d.OnP2MessageReceiveV1(c.onMessage).OnP2CardActionTrigger(c.onCallback).OnP2BotMenuV6(c.onMenu)
	// Events an app may be subscribed to (the old bridge's app is) that
	// AgentRelay has no use for: taken and dropped. Without a handler the
	// SDK answers with an error and Lark delivers them again and again.
	d.OnP2MessageReadV1(ignore[*larkim.P2MessageReadV1]).OnP2MessageRecalledV1(ignore[*larkim.P2MessageRecalledV1]).
		OnP2MessageReactionCreatedV1(ignore[*larkim.P2MessageReactionCreatedV1]).
		OnP2MessageReactionDeletedV1(ignore[*larkim.P2MessageReactionDeletedV1])
	c.disp = d
	return c, nil
}

// ignore is the handler of an event AgentRelay does not use.
func ignore[E any](context.Context, E) error { return nil }

// ID is "lark".
func (c *Channel) ID() im.ID { return ID }

// Receive delivers the events the gate admits (with BindingID set) to
// handle until ctx is done, and keeps the long connections of the
// effective lines' apps up meanwhile (checked every 30 seconds). handle may
// block: every event gets its own goroutine; a button callback waits up to
// 2 seconds for handle to return, so the answer shows the click's result
// (pass the scheduler's Handle itself, not a goroutine around it).
func (c *Channel) Receive(ctx context.Context, handle func(im.Event)) error {
	c.mu.Lock()
	if c.handle != nil {
		c.mu.Unlock()
		return errors.New("lark: Receive is already running")
	}
	c.handle = handle
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.handle = nil
		c.mu.Unlock()
	}()
	t := time.NewTicker(reconcileEvery)
	defer t.Stop()
	for {
		c.reconcile(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.ctx.Done():
			return errors.New("lark: channel closed")
		case <-t.C:
		case <-c.kick:
		}
	}
}

// Sync makes Receive check the apps to keep connected now (after a line
// was activated or removed).
func (c *Channel) Sync() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// reconcile connects the apps of the effective lines and of Hold, and
// closes the others.
func (c *Channel) reconcile(ctx context.Context) {
	ls, err := lines(ctx, c.cfg.DB, "")
	if err != nil {
		c.logf("lark: reading the lines: %v", err)
		return
	}
	want, missing := map[string]string{}, map[string]string{}
	for _, l := range ls {
		app := l.binding.AppID
		if _, ok := want[app]; ok {
			continue
		}
		sec, err := c.secretOf(app, l.ref)
		if err != nil {
			c.logf("lark: app %s: %s", app, secretCode(err))
			missing[app] = secretCode(err)
			continue
		}
		want[app] = sec
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for app := range c.held {
		delete(missing, app)
	}
	c.missing = missing
	for app, sec := range c.held {
		want[app] = sec
	}
	for app, sec := range want {
		c.ensureLocked(app, sec)
	}
	for app, cn := range c.conns {
		if _, ok := want[app]; !ok {
			cn.stop()
			delete(c.conns, app)
		}
	}
}

// ensureLocked starts app's connection, or a new one when the secret
// changed.
func (c *Channel) ensureLocked(app, secret string) {
	if cn := c.conns[app]; cn != nil {
		if cn.secret == secret {
			return
		}
		cn.stop()
	}
	if c.ctx.Err() != nil {
		return
	}
	c.conns[app] = c.startConn(app, secret)
}

// Hold keeps app's long connection up with secret, also without an
// effective line (the setup page's app: 「连接在线」 before the event
// subscription is saved, the one-time code, the verification). A new
// secret replaces the connection and the API token.
func (c *Channel) Hold(app, secret string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held[app] = secret
	delete(c.missing, app)
	if c.secrets[app] != secret {
		delete(c.clients, app)
	}
	c.secrets[app] = secret
	c.ensureLocked(app, secret)
}

// Release ends Hold; an effective line of the app keeps its connection.
func (c *Channel) Release(app string) {
	c.mu.Lock()
	delete(c.held, app)
	c.mu.Unlock()
	c.Sync()
}

// Status is app's long connection state.
func (c *Channel) Status(app string) ConnStatus {
	c.mu.Lock()
	cn, missing := c.conns[app], c.missing[app]
	c.mu.Unlock()
	if cn == nil {
		if missing != "" {
			// An effective line's app whose secret is not in the secret
			// file: no connection until the owner enters it again.
			return ConnStatus{State: StateFailed, Code: missing}
		}
		return ConnStatus{}
	}
	return cn.get()
}

// Secrets returns the app secrets this channel has read, for the card
// renderer's screening (card.Config.Secrets).
func (c *Channel) Secrets() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.secrets))
	for _, s := range c.secrets {
		out = append(out, s)
	}
	return out
}

// Dropped returns the events the gate dropped, by reason, for doctor.
func (c *Channel) Dropped() map[string]int { return c.gate.Dropped() }

// CheckCredentials asks the platform for a tenant access token with appID
// and secret on the Lark international domain: ErrBadCredentials when it
// refuses them (a Feishu app is refused there too).
func (c *Channel) CheckCredentials(ctx context.Context, appID, secret string) error {
	cl := &client{base: c.base, appID: appID, secret: secret, hc: c.hc, now: c.now}
	_, err := cl.tenantToken(ctx)
	var le *Error
	if errors.As(err, &le) && le.Err == nil && le.Code != 0 {
		return ErrBadCredentials
	}
	return err
}

// AddHook adds a hook; the returned function removes it.
func (c *Channel) AddHook(h Hook) (remove func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hookSeq++
	id := c.hookSeq
	c.hooks[id] = h
	return func() {
		c.mu.Lock()
		delete(c.hooks, id)
		c.mu.Unlock()
	}
}

// Close ends every connection and waits a little for them.
func (c *Channel) Close() {
	c.cancel()
	c.mu.Lock()
	conns := make([]*conn, 0, len(c.conns))
	for _, cn := range c.conns {
		cn.stop()
		conns = append(conns, cn)
	}
	c.conns = map[string]*conn{}
	c.mu.Unlock()
	deadline := time.After(5 * time.Second)
	for _, cn := range conns {
		select {
		case <-cn.done:
		case <-deadline:
			return
		}
	}
}

func (c *Channel) logf(format string, args ...any) {
	if c.cfg.Logf != nil {
		c.cfg.Logf(format, args...)
	}
}
