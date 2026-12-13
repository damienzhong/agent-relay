package doctor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"agentrelay/internal/control"
	"agentrelay/internal/netproxy"
)

// pmset -g batt on a laptop on power, on its battery, and on a desktop.
func TestPower(t *testing.T) {
	for _, c := range []struct {
		out, level, text string
		hint             bool
	}{
		{"Now drawing from 'AC Power'\n -InternalBattery-0 (id=22151267)\t100%; charged; 0:00 remaining present: true\n", OK, "接着电源，电量 100%", false},
		{"Now drawing from 'Battery Power'\n -InternalBattery-0 (id=22151267)\t76%; discharging; 4:12 remaining present: true\n", Warn, "在用电池，电量 76%", true},
		{"Now drawing from 'AC Power'\n", OK, "接着电源", false},
		{"", Warn, "读不到电源信息", false},
	} {
		f := PowerFinding(ParsePower(c.out))
		if f.Level != c.level || f.Text != c.text || (f.Hint != "") != c.hint {
			t.Errorf("%q: %+v", c.out, f)
		}
		if c.hint && !strings.Contains(f.Hint, "合盖或没电时任务会中断") {
			t.Errorf("battery hint %q", f.Hint)
		}
	}
	f := checkPower(context.Background(), Config{Power: func(context.Context) (string, error) { return "", errors.New("exit status 1") }})
	if f.Level != Warn || !strings.Contains(f.Text, "读不到电源信息") {
		t.Errorf("pmset failed: %+v", f)
	}
}

// The model service: Kiro's host once however many lines use Kiro, Codex
// not checked; a failed connection names the host and what to check.
func TestModels(t *testing.T) {
	retryPause = 0
	var dialed []string
	fail := false
	dial := func(_ context.Context, _ netproxy.Settings, host string) error {
		dialed = append(dialed, host)
		if fail {
			return errors.New("dial tcp: lookup runtime.us-east-1.kiro.dev: no such host")
		}
		return nil
	}
	fs := Models(context.Background(), dial, netproxy.Settings{}, []string{"kiro", "codex", "kiro"})
	if len(fs) != 1 || fs[0].Level != OK || len(dialed) != 1 || dialed[0] != ModelHosts["kiro"].Host ||
		fs[0].Text != "连得上 "+ModelHosts["kiro"].Host {
		t.Fatalf("findings %+v dialed %v", fs, dialed)
	}
	fail, dialed = true, nil
	fs = Models(context.Background(), dial, netproxy.Settings{}, []string{"kiro"})
	if fs[0].Level != Fail || !strings.Contains(fs[0].Text, "no such host") || !strings.Contains(fs[0].Hint, "检查网络或代理") || len(dialed) != 2 {
		t.Fatalf("failed %+v dialed %v", fs, dialed)
	}
	// One failure followed by a connection is a moment's stall, not 「连不上」.
	n := 0
	once := func(context.Context, netproxy.Settings, string) error {
		if n++; n == 1 {
			return errors.New("i/o timeout")
		}
		return nil
	}
	if fs := Models(context.Background(), once, netproxy.Settings{}, []string{"kiro"}); fs[0].Level != OK || n != 2 {
		t.Fatalf("after one stall %+v (%d dials)", fs, n)
	}
	if fs := Models(context.Background(), dial, netproxy.Settings{}, []string{"codex"}); len(fs) != 0 {
		t.Fatalf("codex %+v", fs)
	}
}

// With a system proxy the check goes through it, as the executors do, and
// says so; a proxy that cannot be reached is told apart from a model
// service the proxy cannot reach.
func TestModelsThroughProxy(t *testing.T) {
	retryPause = 0
	p := netproxy.Settings{HTTPS: "127.0.0.1:7890", HTTP: "127.0.0.1:7890"}
	var err error
	var got netproxy.Settings
	dial := func(_ context.Context, s netproxy.Settings, _ string) error { got = s; return err }
	fs := Models(context.Background(), dial, p, []string{"kiro"})
	if fs[0].Level != OK || fs[0].Text != "经代理 127.0.0.1:7890 连得上 "+ModelHosts["kiro"].Host || got.HTTPS != p.HTTPS {
		t.Fatalf("ok %+v (dialed with %+v)", fs, got)
	}
	err = fmt.Errorf("%w 127.0.0.1:7890: dial tcp 127.0.0.1:7890: connect: connection refused", netproxy.ErrProxy)
	fs = Models(context.Background(), dial, p, []string{"kiro"})
	if fs[0].Level != Fail || !strings.HasPrefix(fs[0].Text, "连不上代理 127.0.0.1:7890") || !strings.Contains(fs[0].Fix, "打开代理软件") {
		t.Fatalf("proxy down %+v", fs)
	}
	err = errors.New("remote error: tls: handshake failure")
	fs = Models(context.Background(), dial, p, []string{"kiro"})
	if fs[0].Level != Fail || !strings.HasPrefix(fs[0].Text, "经代理 127.0.0.1:7890 连不上 ") || !strings.Contains(fs[0].Fix, "线路") {
		t.Fatalf("through proxy %+v", fs)
	}
	// The host listed as an exception goes direct.
	p.NoProxy = []string{".kiro.dev"}
	err = nil
	if fs = Models(context.Background(), dial, p, []string{"kiro"}); fs[0].Text != "连得上 "+ModelHosts["kiro"].Host {
		t.Fatalf("exception %+v", fs)
	}
}

// A line's connection and login read as words.
func TestLineWords(t *testing.T) {
	fs := CheckLines(context.Background(), nil, &control.Status{Intake: "open", Lines: []control.Line{
		{Channel: "lark", Executor: "kiro", State: "active", Connection: "online", Login: "ok"}}})
	if len(fs) != 1 || fs[0].Level != OK || fs[0].Text != "可以接单，连接在线，已登录" {
		t.Fatalf("findings %+v", fs)
	}
}
