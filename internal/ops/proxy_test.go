package ops

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/netproxy"
	"agentrelay/internal/scheduler"
)

// kiro-bridge's proxy watcher: down for 10 minutes, the notification chat
// gets one 代理断了 with the stand-in models as choices; back, one 代理恢复了.
// A short drop says nothing.
func TestProxyNotices(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	state := netproxy.State{Via: "127.0.0.1:7890"}
	set := func(s netproxy.State) { mu.Lock(); state = s; mu.Unlock() }
	fb := ""
	o, err := New(Config{DB: f.db, Store: f.store, Lines: f.lines, Notifier: f.rec, Probe: f.probe,
		Settings: func() Settings { return f.settings }, Now: f.clock.Now, Location: time.UTC,
		ProxyState:     func(context.Context) netproxy.State { mu.Lock(); defer mu.Unlock(); return state },
		ProxyFallback:  func() string { return fb },
		FallbackModels: func(context.Context) []string { return []string{"grok-4.7", "kimi-k3"} }})
	if err != nil {
		t.Fatal(err)
	}
	proxyNotices := func() []scheduler.Reply {
		f.rec.mu.Lock()
		defer f.rec.mu.Unlock()
		var out []scheduler.Reply
		for _, r := range f.rec.all {
			if r.Word == scheduler.NoticeProxyDown || r.Word == scheduler.NoticeProxyBack {
				out = append(out, r)
			}
		}
		return out
	}
	minutes := func(n int) {
		for i := 0; i < n; i++ {
			f.clock.Advance(time.Minute)
			f.beat(o)
		}
	}
	f.beat(o)
	// A short drop: nothing.
	set(netproxy.State{Via: "127.0.0.1:7890", Down: true})
	minutes(5)
	set(netproxy.State{Via: "127.0.0.1:7890"})
	minutes(1)
	if n := proxyNotices(); len(n) != 0 {
		t.Fatalf("short drop: %+v", n)
	}
	// Down for 10 minutes: one notice, with the choices.
	set(netproxy.State{Via: "127.0.0.1:7890", Down: true})
	minutes(12)
	n := proxyNotices()
	if len(n) != 1 || n[0].Word != scheduler.NoticeProxyDown || len(n[0].Choices) != 2 || n[0].Chat.ChatID != "chat-a" ||
		!strings.Contains(n[0].Text, "本机代理 **127.0.0.1:7890** 已经连不上 **10 分钟** 了") ||
		!strings.Contains(n[0].Text, "回复「临时用 grok-4.7」或「不临时换」") {
		t.Fatalf("down notice %+v", n)
	}
	// Back: one notice.
	fb = "grok-4.7"
	set(netproxy.State{Via: "127.0.0.1:7890"})
	minutes(2)
	n = proxyNotices()
	if len(n) != 2 || n[1].Word != scheduler.NoticeProxyBack || !strings.Contains(n[1].Text, "又连得上了（断了约 **12 分钟**）") ||
		!strings.Contains(n[1].Text, "下次代理断了，还会临时用 grok-4.7") {
		t.Fatalf("back notice %+v", n)
	}
	// The system proxy turned off: down too, said so; the chosen model is named.
	set(netproxy.State{Via: "127.0.0.1:7890", Down: true, Off: true})
	minutes(11)
	n = proxyNotices()
	if len(n) != 3 || n[2].Reason != "grok-4.7" || !strings.Contains(n[2].Text, "系统设置里的代理被关掉了（之前用的是 **127.0.0.1:7890**）") ||
		!strings.Contains(n[2].Text, "临时用 **grok-4.7**") {
		t.Fatalf("off notice %+v", n)
	}
}

// /status's facts: the daily status's lines and the dependencies the last
// check found, without sending anything.
func TestStatusLines(t *testing.T) {
	f := newFixture(t)
	o := f.ops(0)
	got := o.StatusLines(f.ctx)
	if !strings.Contains(got, "**过去 24 小时**：派活 0 次，做完 0 次") || !strings.HasSuffix(got, "**依赖**：都在") {
		t.Fatalf("lines:\n%s", got)
	}
	f.sql(`UPDATE ops_state SET missing_key='git,kiro' WHERE id=1`)
	if got := o.StatusLines(f.ctx); !strings.HasSuffix(got, "**依赖**：缺 git、kiro-cli") {
		t.Fatalf("missing:\n%s", got)
	}
	if n := len(f.rec.texts()); n != 0 {
		t.Fatalf("%d notices sent", n)
	}
}
