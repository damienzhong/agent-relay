package scheduler

import (
	"context"
	"sync"
	"testing"

	"agentrelay/internal/im"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/task"
)

// While the proxy is down and the owner picked a stand-in model, a Kiro
// run goes out without the proxy on that model, with no effort and no
// automatic choice; the card says why. With the proxy up, or no model
// picked, the run is as before.
func TestProxyFallbackRun(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	var mu sync.Mutex
	down, fb := true, ""
	f.s.cfg.Options = func() Options { mu.Lock(); defer mu.Unlock(); return Options{AutoModel: true, ProxyFallback: fb} }
	f.s.cfg.Proxy = func(context.Context) netproxy.Settings { return netproxy.Settings{HTTPS: "127.0.0.1:7890"} }
	f.s.cfg.ProxyState = func(context.Context) netproxy.State {
		mu.Lock()
		defer mu.Unlock()
		return netproxy.State{Via: "127.0.0.1:7890", Down: down}
	}
	var saved []string
	f.s.cfg.SetProxyFallback = func(_ context.Context, model string) error {
		mu.Lock()
		defer mu.Unlock()
		saved, fb = append(saved, model), model
		return nil
	}
	k := f.exec[task.Kiro]
	k.models = []string{"claude-haiku-5.5", "claude-sonnet-5.5", "claude-opus-5.5", "grok-4.7"}
	k.answers = []string{`{"tier":"sonnet","effort":"medium","reason":"改代码"}`}

	// Down, nothing picked: as before (the classifier runs).
	f.send(f.text(chatA, "改一下登录页"))
	l := f.started(task.Kiro)
	r1 := f.lastRound(chatA)
	f.waitRound(r1, task.RoundDone)
	checkf(t, l.req.Model == "claude-sonnet-5.5" && l.req.Env.Proxy.HTTPS == "127.0.0.1:7890" && len(k.asks) == 1, "nothing picked %+v", l.req)

	// The notice's button picks grok-4.7.
	f.send(f.button(chatA, im.Callback{Object: im.CallbackProxyModel, ID: "grok-4.7"}))
	checkf(t, f.lastReply().Kind == ReplyProxyModel && f.lastReply().Word == "grok-4.7", "button reply %+v", f.lastReply())
	asks := len(k.asks)
	r2 := f.followUp(f.taskOf(r1), "再加一个按钮", false)
	l2 := f.started(task.Kiro)
	f.waitRound(r2, task.RoundDone)
	checkf(t, l2.req.Model == "grok-4.7" && l2.req.Effort == "" && l2.req.Env.Proxy.Empty() && len(k.asks) == asks, "fallback %+v", l2.req)
	end := f.endCard(r2)
	checkf(t, end.Model == "grok-4.7" && end.Route == FallbackReason, "card %+v", end)

	// Up again: back to the proxy and the automatic choice.
	mu.Lock()
	down = false
	mu.Unlock()
	k.answers = []string{`{"tier":"sonnet","effort":"medium","reason":"改代码"}`}
	r3 := f.followUp(f.taskOf(r1), "再改一下", false)
	l3 := f.started(task.Kiro)
	f.waitRound(r3, task.RoundDone)
	checkf(t, l3.req.Model == "claude-sonnet-5.5" && !l3.req.Env.Proxy.Empty(), "proxy up %+v", l3.req)

	// 「临时用 claude-opus-5.5」 cannot stand in; 「不临时换」 clears it.
	f.send(f.text(chatA, "临时用 claude-opus-5.5"))
	checkf(t, f.lastReply().Kind == ReplyProxyModel && f.lastReply().Reason == "bad", "claude %+v", f.lastReply())
	f.send(f.text(chatA, "不临时换"))
	checkf(t, f.lastReply().Kind == ReplyProxyModel && f.lastReply().Word == "", "clear %+v", f.lastReply())
	mu.Lock()
	defer mu.Unlock()
	checkf(t, len(saved) == 2 && saved[0] == "grok-4.7" && saved[1] == "", "saved %q", saved)
}
