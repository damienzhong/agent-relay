package netproxy

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The proxy is down when it takes no connections, or when the system
// proxy that was set is gone; a Mac that never had one is never down.
func TestWatch(t *testing.T) {
	cur := Settings{}
	up := true
	now := time.Unix(1000, 0)
	w := &Watch{Host: "runtime.us-east-1.kiro.dev", Settings: func(context.Context) Settings { return cur },
		Dial: func(context.Context, string) error {
			if up {
				return nil
			}
			return errors.New("refused")
		}, CacheFor: 10 * time.Second, Now: func() time.Time { return now }}
	step := func() State { now = now.Add(time.Minute); return w.State(context.Background()) }
	if s := step(); s != (State{}) {
		t.Fatalf("no proxy ever: %+v", s)
	}
	cur = Settings{HTTPS: "127.0.0.1:7890"}
	if s := step(); s != (State{Via: "127.0.0.1:7890"}) {
		t.Fatalf("up: %+v", s)
	}
	up = false
	if s := w.State(context.Background()); s.Down {
		t.Fatalf("cached for CacheFor: %+v", s)
	}
	if s := step(); s != (State{Via: "127.0.0.1:7890", Down: true}) {
		t.Fatalf("down: %+v", s)
	}
	cur = Settings{}
	if s := step(); s != (State{Via: "127.0.0.1:7890", Down: true, Off: true}) {
		t.Fatalf("system proxy turned off: %+v", s)
	}
	cur, up = Settings{HTTPS: "127.0.0.1:7890"}, true
	if s := step(); s.Down {
		t.Fatalf("back: %+v", s)
	}
}
