package ops

import (
	"context"
	"fmt"
	"strings"
	"time"

	"agentrelay/internal/scheduler"
)

// DefaultProxyAlertAfter is how long the proxy must be down before the
// owner hears of it (kiro-bridge: PROXY_ALERT_AFTER, 10 minutes).
const DefaultProxyAlertAfter = 10 * time.Minute

// proxyBeat follows the proxy every heartbeat (kiro-bridge's watcher):
// down for ProxyAlertAfter, the notification chat gets one 代理断了 with
// the stand-in models to pick; once it works again, one 代理恢复了.
func (o *Ops) proxyBeat(ctx context.Context, now time.Time) {
	if o.cfg.ProxyState == nil {
		return
	}
	st := o.cfg.ProxyState(ctx)
	o.mu.Lock()
	if !st.Down {
		alerted, since, via := o.proxyAlerted, o.proxyDownSince, o.proxyVia
		o.proxyAlerted, o.proxyDownSince = false, time.Time{}
		o.mu.Unlock()
		if alerted {
			o.send(ctx, scheduler.NoticeProxyBack, proxyBackText(via, now.Sub(since), o.fallback()))
		}
		return
	}
	if o.proxyDownSince.IsZero() {
		o.proxyDownSince = now
	}
	o.proxyVia = st.Via
	since, alerted := o.proxyDownSince, o.proxyAlerted
	due := !alerted && now.Sub(since) >= o.cfg.ProxyAlertAfter
	if due {
		o.proxyAlerted = true
	}
	o.mu.Unlock()
	if !due {
		return
	}
	var models []string
	if o.cfg.FallbackModels != nil {
		models = o.cfg.FallbackModels(ctx)
	}
	fb := o.fallback()
	chat, ok, err := o.chat(ctx)
	if err != nil || !ok {
		o.logErr("proxy notice", err)
		o.mu.Lock()
		o.proxyAlerted = false // no chat yet: the next heartbeat tries again
		o.mu.Unlock()
		return
	}
	o.cfg.Notifier.Notify(ctx, scheduler.Reply{Chat: chat, Kind: scheduler.ReplyNotice, Word: scheduler.NoticeProxyDown,
		Text: proxyDownText(st.Via, st.Off, now.Sub(since), fb, models), Choices: models, Reason: fb})
}

func (o *Ops) fallback() string {
	if o.cfg.ProxyFallback == nil {
		return ""
	}
	return o.cfg.ProxyFallback()
}

func proxyDownText(via string, off bool, d time.Duration, fb string, models []string) string {
	var b strings.Builder
	if off {
		fmt.Fprintf(&b, "系统设置里的代理被关掉了（之前用的是 **%s**），已经 **%s**。\n", via, Duration(d))
	} else {
		fmt.Fprintf(&b, "本机代理 **%s** 已经连不上 **%s** 了。\n", via, Duration(d))
	}
	b.WriteString("不走代理时 Kiro 用不了 Claude 模型，手机上的 Kiro 任务会连不上。\n")
	if fb != "" {
		fmt.Fprintf(&b, "代理恢复之前，Kiro 任务临时用 **%s**（不走代理，不带思考深度）。想换就选下面别的模型，选「不换」就照常等代理。\n", fb)
	} else {
		b.WriteString("可以先临时换一个不走代理也能用的模型；不选的话，任务照常等代理恢复。\n")
	}
	if len(models) > 0 {
		fmt.Fprintf(&b, "不走代理能用：%s。\n", strings.Join(models, "、"))
		fmt.Fprintf(&b, "也可以回复「临时用 %s」或「不临时换」，或者在电脑上的控制台「连接」里选。", models[0])
	} else {
		b.WriteString("回复「临时用 grok-4.7」这样的模型名，或者在电脑上的控制台「连接」里选。")
	}
	return b.String()
}

func proxyBackText(via string, d time.Duration, fb string) string {
	s := fmt.Sprintf("本机代理 **%s** 又连得上了（断了约 **%s**）。Kiro 任务重新走代理，用回原来的模型。", via, Duration(d))
	if fb != "" {
		s += "\n下次代理断了，还会临时用 " + fb + "。"
	}
	return s
}
