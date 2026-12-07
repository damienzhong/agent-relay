package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/client"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/utils"
)

// Connection states (Status).
const (
	StateNone       = ""           // no connection for this app
	StateConnecting = "connecting" // connecting or reconnecting
	StateOnline     = "online"
	StateFailed     = "failed" // the last attempt failed; Code says why, a new one follows
)

// Codes of a failed or dropped connection (ConnStatus.Code).
const (
	ConnBadCredentials = "bad_credentials" // the gateway answered authFailed (鉴权失败)
	ConnRefused        = "refused"         // the gateway refused the connection for another reason
	ConnServer         = "server_error"    // the gateway's answer was not usable
	ConnNetwork        = "network"         // no answer
	ConnNoSecret       = "no_secret"       // the app's secret is not in the keychain
	ConnSecretLocked   = "secret_locked"   // the keychain item belongs to another program (-25293)
	ConnDisconnect     = "disconnect"      // reconnecting: the platform asked to (SYSTEM disconnect)
	ConnIdle           = "idle"            // reconnecting: nothing came for too long
)

// ConnStatus is the state of an app's Stream connection.
type ConnStatus struct {
	State string
	Code  string    // why the last attempt failed (StateFailed), or why it reconnects
	Since time.Time // when State began
}

// Online reports whether the connection is up.
func (s ConnStatus) Online() bool { return s.State == StateOnline }

// Reconnection timing. The SDK client is made with automatic reconnection
// off and its own pings off (sdkKeepAlive): this package reconnects, with
// these delays after a failed attempt, and watches the connection itself.
var (
	retryFirst   = 5 * time.Second
	retryMax     = 5 * time.Minute
	startTimeout = 20 * time.Second
	// idleCheck is how often a connection's silence is looked at.
	idleCheck = 5 * time.Second
	// idleNoPing is the silence after which a connection that has not seen
	// two of the platform's pings yet is made anew; once pings come, the
	// limit is three times the longest gap between them, at least idleMin.
	idleNoPing = 10 * time.Minute
	idleMin    = 45 * time.Second
	// closeGrace is how long a replaced connection stays open, so the
	// frames it is still handling get their acknowledgements.
	closeGrace = 3 * time.Second
)

// sdkKeepAlive turns the SDK's websocket pings off. In v0.9.1 a ping that
// gets no pong within 5 seconds ends processLoop and closes its channels
// while its reader goroutine still runs; that goroutine's next frame, pong
// or read error then sends on a closed channel, and the panic ends the
// process (reproduced; verification/task-16-v4.md). Without them the
// connection relies on the platform's pings (SYSTEM ping, answered here),
// TCP keepalive and the silence watch below.
const sdkKeepAlive = 10 * 365 * 24 * time.Hour

// conn keeps one app's Stream connection up with the official SDK's
// StreamClient: a new client for every attempt, the next one started
// before the previous one is closed.
type conn struct {
	ch     *Channel
	app    string // Client ID
	secret string
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	kick   chan struct{} // the platform asked to reconnect
	turn   chan struct{} // one frame at a time until its acknowledgement is written (sdklog.go)
	tm     timing

	mu      sync.Mutex
	status  ConnStatus
	last    time.Time     // the latest frame
	lastPng time.Time     // the latest SYSTEM ping
	pings   int           // pings since the connection came up
	gap     time.Duration // the longest gap between two pings
}

// timing is a connection's copy of the timing variables, taken when it
// starts (tests change the variables).
type timing struct {
	retryFirst, retryMax, start, check, noPing, min, grace time.Duration
}

func (c *Channel) startConn(app, secret string) *conn {
	ctx, cancel := context.WithCancel(c.ctx)
	cn := &conn{ch: c, app: app, secret: secret, ctx: ctx, cancel: cancel, done: make(chan struct{}), kick: make(chan struct{}, 1),
		turn: make(chan struct{}, 1), status: ConnStatus{State: StateConnecting, Since: c.now()},
		tm: timing{retryFirst, retryMax, startTimeout, idleCheck, idleNoPing, idleMin, closeGrace}}
	go cn.run()
	return cn
}

func (cn *conn) set(state, code string) {
	cn.mu.Lock()
	changed := cn.status.State != state
	if changed {
		cn.status.State, cn.status.Since = state, cn.ch.now()
	}
	if code != "" || state == StateOnline {
		cn.status.Code = code
	}
	cn.mu.Unlock()
	if changed {
		cn.ch.logf("dingtalk: app %s connection %s %s", cn.app, state, code)
	}
}

func (cn *conn) get() ConnStatus {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	return cn.status
}

func (cn *conn) stop() { cn.cancel() }

// newClient makes the SDK client of one attempt: the app's credentials, the
// injectable gateway host, no automatic reconnection, no SDK pings, and
// this connection's handlers for the bot messages and the platform's ping
// and disconnect.
func (cn *conn) newClient() *client.StreamClient {
	cli := client.NewStreamClient(
		client.WithAppCredential(client.NewAppCredentialConfig(cn.app, cn.secret)),
		client.WithOpenApiHost(cn.ch.base),
		client.WithAutoReconnect(false),
		client.WithKeepAlive(sdkKeepAlive),
		client.WithSubscription(utils.SubscriptionTypeKSystem, "ping", cn.onPing),
		client.WithSubscription(utils.SubscriptionTypeKSystem, "disconnect", cn.onDisconnect),
	)
	cli.RegisterCallbackRouter(payload.BotMessageCallbackTopic, cn.onMessage)
	cli.RegisterCallbackRouter(payload.CardInstanceCallbackTopic, cn.onCard)
	return cli
}

func (cn *conn) run() {
	defer close(cn.done)
	var cur *client.StreamClient
	defer func() {
		if cur != nil {
			cn.closeClient(cur)
		}
	}()
	wait := cn.tm.retryFirst
	connected := false
	for {
		next := cn.newClient()
		sctx, cancel := context.WithTimeout(cn.ctx, cn.tm.start)
		err := next.Start(sctx)
		cancel()
		if cn.ctx.Err() != nil {
			if err == nil {
				cn.closeClient(next)
			}
			cn.set(StateNone, "")
			return
		}
		if err != nil {
			if old := cur; old != nil {
				time.AfterFunc(cn.tm.grace, func() { cn.closeClient(old) }) // the previous connection is gone or going
				cur = nil
			}
			code := startCode(err)
			cn.set(StateFailed, code)
			if code == ConnBadCredentials {
				wait = cn.tm.retryMax
			}
			t := time.NewTimer(wait)
			select {
			case <-cn.ctx.Done():
				t.Stop()
				cn.set(StateNone, "")
				return
			case <-t.C:
			}
			cn.set(StateConnecting, "")
			if wait *= 2; wait > cn.tm.retryMax {
				wait = cn.tm.retryMax
			}
			continue
		}
		if old := cur; old != nil {
			time.AfterFunc(cn.tm.grace, func() { cn.closeClient(old) })
		}
		cur, wait = next, cn.tm.retryFirst
		cn.fresh()
		cn.set(StateOnline, "")
		if connected && cn.ch.cfg.Reconnected != nil {
			cn.ch.cfg.Reconnected()
		}
		connected = true
		why := cn.watch()
		if why == "" {
			cn.set(StateNone, "")
			return
		}
		cn.set(StateConnecting, why)
	}
}

// watch waits for a reason to make the connection anew: the platform's
// disconnect, or silence past the limit. "" when the connection stops.
func (cn *conn) watch() string {
	t := time.NewTicker(cn.tm.check)
	defer t.Stop()
	for {
		select {
		case <-cn.ctx.Done():
			return ""
		case <-cn.kick:
			return ConnDisconnect
		case <-t.C:
			if cn.silent() {
				return ConnIdle
			}
		}
	}
}

// fresh starts the silence watch of a new connection. The watch uses the
// wall clock, not Config.Now.
func (cn *conn) fresh() {
	now := time.Now()
	cn.mu.Lock()
	cn.last, cn.lastPng, cn.pings, cn.gap = now, time.Time{}, 0, 0
	cn.mu.Unlock()
}

// frame notes that a frame came.
func (cn *conn) frame(ping bool) {
	now := time.Now()
	cn.mu.Lock()
	defer cn.mu.Unlock()
	cn.last = now
	if !ping {
		return
	}
	if !cn.lastPng.IsZero() {
		if g := now.Sub(cn.lastPng); g > cn.gap {
			cn.gap = g
		}
	}
	cn.lastPng = now
	cn.pings++
}

// silent reports whether nothing came for longer than the limit.
func (cn *conn) silent() bool {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	limit := cn.tm.noPing
	if cn.pings >= 2 {
		if limit = 3 * cn.gap; limit < cn.tm.min {
			limit = cn.tm.min
		}
		if limit > cn.tm.noPing {
			limit = cn.tm.noPing
		}
	}
	return time.Since(cn.last) > limit
}

// onPing answers the platform's health check with its opaque data.
func (cn *conn) onPing(_ context.Context, df *payload.DataFrame) (*payload.DataFrameResponse, error) {
	cn.take(df.GetMessageId())
	cn.frame(true)
	pong := payload.NewDataFrameAckPong(df.GetMessageId())
	pong.Data = df.Data
	return pong, nil
}

// onDisconnect: the platform rebalances and closes this connection about
// 10 seconds later; the next one is made now, before this one is closed.
func (cn *conn) onDisconnect(_ context.Context, df *payload.DataFrame) (*payload.DataFrameResponse, error) {
	cn.take(df.GetMessageId())
	cn.frame(false)
	select {
	case cn.kick <- struct{}{}:
	default:
	}
	return nil, nil
}

// botAck is the data of a bot message's acknowledgement (the platform
// does not use it).
const botAck = `{"response":null}`

// onMessage takes a bot message (topic /v1.0/im/bot/messages/get).
func (cn *conn) onMessage(ctx context.Context, df *payload.DataFrame) (*payload.DataFrameResponse, error) {
	cn.take(df.GetMessageId())
	cn.frame(false)
	if err := cn.ch.deliver(ctx, ParseMessage(cn.app, []byte(df.Data))); err != nil {
		return nil, err
	}
	resp := payload.NewSuccessDataFrameResponse()
	resp.SetData(botAck)
	return resp, nil
}

// startCode names an error of StreamClient.Start. The gateway's refusal
// comes back as its body: {"code":"authFailed","message":"鉴权失败"} for
// wrong credentials (verification/probe-dingtalk-codex.md).
func startCode(err error) string {
	var ne net.Error
	var ue *url.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &ue), errors.As(err, &ne), errors.Is(err, context.DeadlineExceeded):
		return ConnNetwork
	case errors.Is(err, websocket.ErrBadHandshake):
		return ConnRefused
	}
	var body struct {
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(err.Error()), &body) == nil && body.Code != "" {
		if strings.EqualFold(body.Code, "authFailed") {
			return ConnBadCredentials
		}
		return ConnRefused
	}
	if strings.HasPrefix(err.Error(), "AppCredentialConfig") {
		return ConnNoSecret
	}
	return ConnServer
}
