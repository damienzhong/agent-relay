package lark

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

// Connection states (Status).
const (
	StateNone       = ""           // no connection for this app
	StateConnecting = "connecting" // connecting or reconnecting
	StateOnline     = "online"
	StateFailed     = "failed" // the last attempt failed; Code says why, a new one follows
)

// Codes of a failed connection (ConnStatus.Code).
const (
	ConnBadCredentials = "bad_credentials" // the platform refused the App ID and App Secret
	ConnRefused        = "refused"         // the platform refused the connection for another reason
	ConnServer         = "server_error"    // the platform's side failed
	ConnNetwork        = "network"         // no answer
	ConnNoSecret       = "no_secret"       // the app's secret is not in the keychain
	ConnSecretLocked   = "secret_locked"   // the keychain item belongs to another program (-25293)
)

// ConnStatus is the state of an app's long connection.
type ConnStatus struct {
	State string
	Code  string    // why the last attempt failed (StateFailed, or a reconnect's cause)
	Since time.Time // when State began
}

// Online reports whether the connection is up.
func (s ConnStatus) Online() bool { return s.State == StateOnline }

// Reconnect delays after the SDK gives up: the SDK reconnects by itself
// while it can; a run that ended (refused credentials, too many attempts)
// is started again after these.
const (
	retryFirst = 5 * time.Second
	retryMax   = 5 * time.Minute
)

// conn keeps one app's long connection up with the SDK's websocket client.
type conn struct {
	ch     *Channel
	app    string
	secret string
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	status ConnStatus
}

func (c *Channel) startConn(app, secret string) *conn {
	ctx, cancel := context.WithCancel(c.ctx)
	cn := &conn{ch: c, app: app, secret: secret, ctx: ctx, cancel: cancel, done: make(chan struct{}),
		status: ConnStatus{State: StateConnecting, Since: c.now()}}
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
		cn.ch.logf("lark: app %s connection %s %s", cn.app, state, code)
	}
}

func (cn *conn) get() ConnStatus {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	return cn.status
}

func (cn *conn) stop() {
	cn.cancel()
}

func (cn *conn) run() {
	defer close(cn.done)
	wait := retryFirst
	for {
		cli := larkws.NewClient(cn.app, cn.secret,
			larkws.WithDomain(cn.ch.base),
			larkws.WithHttpClient(cn.ch.hc),
			larkws.WithEventHandler(cn.ch.disp),
			larkws.WithLogger(sdkLogger{cn.ch}),
			larkws.WithLogLevel(larkcore.LogLevelError),
			larkws.WithSource("agentrelay"),
			larkws.WithOnReady(func() { cn.set(StateOnline, "") }),
			larkws.WithOnReconnecting(func() { cn.set(StateConnecting, "") }),
			larkws.WithOnReconnected(func() {
				cn.set(StateOnline, "")
				if cn.ch.cfg.Reconnected != nil {
					cn.ch.cfg.Reconnected()
				}
			}),
			larkws.WithOnDisconnected(func() { cn.set(StateConnecting, "") }),
			larkws.WithOnError(func(err error) { cn.set(cn.get().State, connCode(err)) }),
		)
		err := cli.Start(cn.ctx)
		if cn.ctx.Err() != nil {
			cn.set(StateNone, "")
			return
		}
		code := connCode(err)
		cn.set(StateFailed, code)
		if code == ConnBadCredentials {
			wait = retryMax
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
		if wait *= 2; wait > retryMax {
			wait = retryMax
		}
	}
}

// connCode names a connection error of the SDK.
func connCode(err error) string {
	var ce *larkws.ClientError
	var se *larkws.ServerError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &ce):
		// 403 Forbidden, 514 AuthFailed and the bootstrap's credential
		// codes; the SDK does not retry client errors.
		if ce.Code == larkws.Forbidden || ce.Code == larkws.AuthFailed || ce.Code == 10003 || ce.Code == 10014 ||
			strings.Contains(strings.ToLower(ce.Msg), "secret") {
			return ConnBadCredentials
		}
		return ConnRefused
	case errors.As(err, &se):
		return ConnServer
	}
	return ConnNetwork
}

// sdkLogger takes the SDK's logs. Debug and info lines can carry raw event
// payloads, so only warnings and errors are kept, as codes and short
// texts without payloads (the SDK writes those without bodies).
type sdkLogger struct{ ch *Channel }

func (sdkLogger) Debug(context.Context, ...interface{}) {}
func (sdkLogger) Info(context.Context, ...interface{})  {}
func (l sdkLogger) Warn(_ context.Context, args ...interface{}) {
	l.ch.logf("lark sdk warning: %s", short(fmt.Sprint(args...)))
}
func (l sdkLogger) Error(_ context.Context, args ...interface{}) {
	l.ch.logf("lark sdk error: %s", short(fmt.Sprint(args...)))
}

// short keeps the first 160 bytes of a log text.
func short(s string) string {
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}
