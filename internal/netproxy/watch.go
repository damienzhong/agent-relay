package netproxy

import (
	"context"
	"net"
	"sync"
	"time"
)

// State is whether the proxy the executors reach a host through works.
type State struct {
	// Via is the proxy (host:port): the system proxy for the host, or,
	// when the system proxy was turned off, the one seen before.
	Via string
	// Down: Via does not take connections, or the system proxy that was
	// set is gone (Off). With neither a proxy now nor one seen before
	// nothing is down: the Mac goes out directly.
	Down bool
	Off  bool
}

// Watch tells the state of the proxy for Host (kiro-bridge's proxy_up:
// a TCP connection to the proxy). It remembers the last proxy it saw, so
// a proxy app that clears the system setting when it quits still counts
// as down. Results are reused for CacheFor.
type Watch struct {
	Host     string
	Settings func(ctx context.Context) Settings // nil: System
	// Dial connects to the proxy; nil is a TCP connection within 2
	// seconds.
	Dial     func(ctx context.Context, addr string) error
	CacheFor time.Duration
	Now      func() time.Time

	mu    sync.Mutex
	last  string
	at    time.Time
	state State
}

// State returns the proxy's state, checked at most every CacheFor.
func (w *Watch) State(ctx context.Context) State {
	now := time.Now
	if w.Now != nil {
		now = w.Now
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.at.IsZero() && now().Sub(w.at) < w.CacheFor {
		return w.state
	}
	get := w.Settings
	if get == nil {
		get = System
	}
	dial := w.Dial
	if dial == nil {
		dial = tcpDial
	}
	via := get(ctx).For(w.Host)
	var st State
	switch {
	case via != "":
		w.last = via
		st = State{Via: via, Down: dial(ctx, via) != nil}
	case w.last != "":
		st = State{Via: w.last, Down: true, Off: true}
	}
	w.state, w.at = st, now()
	return st
}

func tcpDial(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", addr)
	if err == nil {
		c.Close()
	}
	return err
}
