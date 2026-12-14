package scheduler

import (
	"context"
	"regexp"
	"strings"

	"agentrelay/internal/executor"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/task"
)

// FallbackReason is the card's words for a run on the owner's stand-in
// model while the proxy is down (kiro-bridge: 代理没开，临时用这个模型).
const FallbackReason = "代理断了，临时用这个模型"

// fallback puts a Kiro run on the owner's stand-in model, without the
// proxy, when one is chosen (Options.ProxyFallback) and the proxy is down
// right now (Config.ProxyState): kiro-cli then goes out directly, where the
// account has no Claude models. No effort is given (kiro-bridge), and no
// automatic choice is made: its classifier needs the proxy too. false
// leaves the run as it was.
func (s *Scheduler) fallback(ctx context.Context, rs *runState, req *executor.Request) bool {
	model := s.options().ProxyFallback
	if rs.info.Task.Executor != task.Kiro || model == "" || s.cfg.ProxyState == nil {
		return false
	}
	if !s.cfg.ProxyState(ctx).Down {
		return false
	}
	req.Env.Proxy = netproxy.Settings{}
	req.Model, req.Effort = model, ""
	rs.model, rs.effort, rs.routeReason, rs.routeTier = model, "", FallbackReason, ""
	return true
}

var fallbackModelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// FallbackModelOK reports whether model can stand in while the proxy is
// down: a model ID, not Claude (Kiro gives Claude only through the proxy
// here) and not auto.
func FallbackModelOK(model string) bool {
	m := strings.ToLower(model)
	return fallbackModelRE.MatchString(model) && m != "auto" && !strings.HasPrefix(m, "claude")
}

// setFallback is a button on the 代理断了 notice or 「临时用 <模型>」:
// the owner's stand-in model, "" for 不换.
func (h handler) setFallback(ctx context.Context, model string) error {
	if ok, err := h.once(ctx); !ok {
		return err
	}
	if model != "" && !FallbackModelOK(model) {
		return h.reply(ctx, Reply{Kind: ReplyProxyModel, Word: model, Reason: "bad"})
	}
	if h.s.cfg.SetProxyFallback == nil {
		return h.reply(ctx, Reply{Kind: ReplyUnavailable})
	}
	if err := h.s.cfg.SetProxyFallback(ctx, model); err != nil {
		return err
	}
	return h.reply(ctx, Reply{Kind: ReplyProxyModel, Word: model})
}
