package doctor

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/netproxy"
)

// ModelHosts are the model services the executors talk to, checked with a
// TCP connection and a TLS handshake only: no HTTP request, no credential
// (onboarding-console R13.2). Kiro's is the endpoint kiro-cli 3.10 logged
// for its requests (q.create_response.request, region us-east-1, P55).
// Codex's has not been seen on this Mac yet, so it is not checked.
var ModelHosts = map[string]struct{ Host, Name string }{
	"kiro": {"runtime.us-east-1.kiro.dev", "Kiro 的模型服务"},
}

// dialTimeout bounds one model service check.
const dialTimeout = 8 * time.Second

// retryPause is the wait before the one retry of a failed check: a proxy
// line that stalls for a moment made the overview say 「连不上」 for a
// minute while tasks ran fine.
var retryPause = time.Second

// dial is the real check: TCP to host:443, through the proxy the executors
// get when one is set (netproxy.Settings.For), then a TLS handshake.
func dial(ctx context.Context, p netproxy.Settings, host string) error {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	raw, err := netproxy.Dial(ctx, p, net.JoinHostPort(host, "443"))
	if err != nil {
		return err
	}
	c := tls.Client(raw, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	err = c.HandshakeContext(ctx)
	c.Close()
	return err
}

// checkModels checks the model service of each executor a line uses.
func checkModels(ctx context.Context, cfg Config, execs []string) []Finding {
	return Models(ctx, cfg.Dial, cfg.proxy(ctx), execs)
}

// proxy is the proxy the executors get now (none without Config.Proxy).
func (cfg Config) proxy(ctx context.Context) netproxy.Settings {
	if cfg.Proxy == nil {
		return netproxy.Settings{}
	}
	return cfg.Proxy(ctx)
}

// Models checks the model services of execs (each once) along the route
// the executors take: through p when it applies to the host. dialFn nil
// is the real TCP and TLS check.
func Models(ctx context.Context, dialFn func(context.Context, netproxy.Settings, string) error, p netproxy.Settings, execs []string) []Finding {
	if dialFn == nil {
		dialFn = dial
	}
	var fs []Finding
	seen := map[string]bool{}
	for _, e := range execs {
		m, ok := ModelHosts[e]
		if !ok || seen[e] {
			continue
		}
		seen[e] = true
		via := p.For(m.Host)
		f := Finding{Level: OK, Name: "模型服务 " + Name(ExecutorNames, e), Text: "连得上 " + m.Host}
		if via != "" {
			f.Text = "经代理 " + via + " 连得上 " + m.Host
		}
		err := dialFn(ctx, p, m.Host)
		if err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(retryPause):
				err = dialFn(ctx, p, m.Host)
			}
		}
		switch {
		case err == nil:
		case via != "" && errors.Is(err, netproxy.ErrProxy):
			f.Level, f.Text = Fail, "连不上代理 "+via+"（"+shortErr(err)+"）"
			f.Fix = "系统设置里开着代理 " + via + "，但连不上它：打开代理软件，或在系统设置里关掉代理"
		case via != "":
			f.Level, f.Text = Fail, "经代理 "+via+" 连不上 "+m.Host+"（"+shortErr(err)+"）"
			f.Fix = "代理连得上，但经它连不上" + m.Name + "，检查代理软件的线路"
		default:
			f.Level, f.Text = Fail, "连不上 "+m.Host+"（"+shortErr(err)+"）"
			f.Fix = "这台 Mac 连不上" + m.Name + "，检查网络或代理"
		}
		f.Hint = f.Fix
		fs = append(fs, f)
	}
	return fs
}

func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 && i+2 < len(s) {
		s = s[i+2:]
	}
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

func pmset(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/pmset", "-g", "batt").Output()
	return string(out), err
}

// Power is the power source as `pmset -g batt` reports it (read only).
type Power struct {
	Known   bool
	Battery bool // drawing from the battery
	HasBatt bool // the Mac has a battery
	Percent int
}

var battLine = regexp.MustCompile(`(\d{1,3})%;`)

// ParsePower reads `pmset -g batt`.
func ParsePower(out string) Power {
	var p Power
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.Contains(l, "Now drawing from"):
			p.Known = true
			p.Battery = strings.Contains(l, "'Battery Power'")
		case strings.Contains(l, "InternalBattery"):
			if m := battLine.FindStringSubmatch(l); m != nil {
				p.HasBatt = true
				p.Percent, _ = strconv.Atoi(m[1])
			}
		}
	}
	return p
}

// PowerFinding is the power source: on the battery a warning that closing
// the lid or an empty battery stops the tasks (R13.3).
func PowerFinding(p Power) Finding {
	f := Finding{Level: OK, Name: "电源"}
	switch {
	case !p.Known:
		f.Level, f.Text = Warn, "读不到电源信息"
	case p.Battery:
		f.Level, f.Text = Warn, "在用电池，电量 "+strconv.Itoa(p.Percent)+"%"
		f.Fix = "合盖或没电时任务会中断，长时间的任务请接上电源"
		f.Hint = f.Fix
	case p.HasBatt:
		f.Text = "接着电源，电量 " + strconv.Itoa(p.Percent) + "%"
	default:
		f.Text = "接着电源"
	}
	return f
}

func checkPower(ctx context.Context, cfg Config) Finding {
	run := cfg.Power
	if run == nil {
		run = pmset
	}
	out, err := run(ctx)
	if err != nil {
		return Finding{Level: Warn, Name: "电源", Text: "读不到电源信息（" + shortErr(err) + "）"}
	}
	return PowerFinding(ParsePower(out))
}

// PowerNow is the power source right now (pmset -g batt), as the status
// messages say it; Text is "" when it cannot be read.
func PowerNow(ctx context.Context) Finding {
	f := checkPower(ctx, Config{})
	if f.Level == Warn && f.Fix == "" {
		f.Text = ""
	}
	return f
}

// Health is the overview's quick part: the model services of execs and
// the power source.
func Health(ctx context.Context, cfg Config, execs []string) []Finding {
	return Screen(append(checkModels(ctx, cfg, execs), checkPower(ctx, cfg)))
}
