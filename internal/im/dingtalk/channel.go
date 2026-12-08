package dingtalk

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/utils"

	"agentrelay/internal/im"
)

// This file and the ones next to it are the new path's DingTalk channel
// (task 16, design「钉钉企业应用机器人」): the bound owner's private robot
// messages come over the official Go Stream SDK's outbound connection,
// pass im.Gate and go on as im.Events; cards (StandardCard with the
// cardBizId the card renderer chose), texts, images and files go out
// through the open platform API with an access token per app. owner.go and
// stream.go are the old path's and stay as they are until it is removed.

// Default domains: the new API, which is also the Stream gateway
// (utils.DefaultOpenApiHost), and the old API of the media upload.
var (
	BaseURL = utils.DefaultOpenApiHost
	OAPIURL = "https://oapi.dingtalk.com"
)

// Config wires a Channel.
type Config struct {
	// DB is AgentRelay's database: the bound owners (binding rows with an
	// effective setup_profile), the chats of bindings and the cardBizIds of
	// cards are read from it. Required.
	DB *sql.DB
	// Secrets reads the apps' secrets (internal/secret.File) at the
	// binding's keychain_ref (SecretRef).
	Secrets SecretReader
	// BaseURL is the new API's domain and the Stream gateway's host; empty
	// is BaseURL.
	BaseURL string
	// OAPIURL is the old API's domain (media upload); empty is OAPIURL.
	OAPIURL string
	// HTTPClient sends the API requests; nil is a client with a 30-second
	// timeout. Downloads and uploads use a copy without the overall
	// timeout: their context bounds them.
	HTTPClient *http.Client
	// Latest returns what the card with this cardBizId shows now
	// (card.Notifier.Latest): a button callback finds the tapped button in
	// it and is answered with it. Nil leaves the buttons without effect.
	Latest func(ctx context.Context, platformID string) (im.Card, error)
	// Reconnected is called when a Stream connection is back after a drop
	// (card.Notifier.Retry, R7.4). May be nil.
	Reconnected func()
	// Now is the clock of the access tokens; nil is time.Now.
	Now func() time.Time
	// Logf gets diagnostics: app IDs, states and codes, never content,
	// tokens, URLs or sessionWebhook.
	Logf func(format string, args ...any)
}

// Hook sees every parsed message before the gate (the setup provider: the
// one-time code and the verification message). It returns true when it
// took the message, which then does not reach the scheduler. Hooks run on
// the SDK's goroutine and must return quickly.
type Hook func(ctx context.Context, in Inbound) bool

// reconcileEvery is how often Receive checks which apps to keep connected.
const reconcileEvery = 30 * time.Second

// Channel is the DingTalk adapter: im.Adapter and im.Files. Safe for
// concurrent use.
type Channel struct {
	cfg  Config
	base string
	oapi string
	hc   *http.Client
	bulk *http.Client
	now  func() time.Time
	gate im.Gate

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	handle  func(im.Event)
	hooks   map[int]Hook
	hookSeq int
	conns   map[string]*conn
	held    map[string]string // Client ID → secret: apps the setup page keeps connected
	secrets map[string]string // Client ID → secret: every app this channel knows
	// missing are the effective lines' apps whose secret could not be
	// read at the last reconcile, with the reason (ConnNoSecret).
	missing map[string]string
	clients map[string]*apiClient
	sent    map[string]sentCard // cardBizId → app and when this channel sent it
	plain   map[string]string   // Client ID → the code that made its button cards fail: StandardCards until restart
	kick    chan struct{}
}

type sentCard struct {
	app string
	at  time.Time
}

// New returns a Channel. The SDK's process-wide logger is replaced, once,
// by one that drops every line (sdklog.go).
func New(cfg Config) (*Channel, error) {
	if cfg.DB == nil {
		return nil, errors.New("dingtalk: DB is required")
	}
	quietSDK()
	c := &Channel{cfg: cfg, base: cfg.BaseURL, oapi: cfg.OAPIURL, hc: cfg.HTTPClient, now: cfg.Now,
		hooks: map[int]Hook{}, conns: map[string]*conn{}, held: map[string]string{}, secrets: map[string]string{}, missing: map[string]string{},
		clients: map[string]*apiClient{}, sent: map[string]sentCard{}, plain: map[string]string{}, kick: make(chan struct{}, 1)}
	if c.base == "" {
		c.base = BaseURL
	}
	if c.oapi == "" {
		c.oapi = OAPIURL
	}
	if c.hc == nil {
		c.hc = &http.Client{Timeout: 30 * time.Second}
	}
	bulk := *c.hc
	bulk.Timeout = 0
	c.bulk = &bulk
	if c.now == nil {
		c.now = time.Now
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	return c, nil
}

// ID is "dingtalk".
func (c *Channel) ID() im.ID { return ID }

// Receive delivers the messages the gate admits (with BindingID set) to
// handle until ctx is done, and keeps the Stream connections of the
// effective lines' apps up meanwhile (checked every 30 seconds). Every
// message gets its own goroutine, so handle may block.
func (c *Channel) Receive(ctx context.Context, handle func(im.Event)) error {
	c.mu.Lock()
	if c.handle != nil {
		c.mu.Unlock()
		return errors.New("dingtalk: Receive is already running")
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
			return errors.New("dingtalk: channel closed")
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
		c.logf("dingtalk: reading the lines: %v", err)
		return
	}
	want, missing := map[string]string{}, map[string]string{}
	for _, l := range ls {
		app := ClientOf(l.binding.AppID)
		if _, ok := want[app]; ok {
			continue
		}
		sec, err := c.secretOf(app, l.ref)
		if err != nil {
			c.logf("dingtalk: app %s: %s", app, secretCode(err))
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

// Hold keeps app's Stream connection up with secret, also without an
// effective line (the setup page's app: the connection check right after
// the credentials, the one-time code, the verification). A new secret
// replaces the connection and the access token.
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

// Status is app's Stream connection state.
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

// Dropped returns the messages the gate dropped, by reason, for doctor.
func (c *Channel) Dropped() map[string]int { return c.gate.Dropped() }

// CheckCredentials asks the platform for an access token with clientID and
// secret: ErrBadCredentials when it refuses them.
func (c *Channel) CheckCredentials(ctx context.Context, clientID, secret string) error {
	cl := c.newClient(clientID, secret)
	_, err := cl.accessToken(ctx)
	var de *Error
	if errors.As(err, &de) && de.Err == nil && de.Status >= 400 && de.Status < 500 {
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
