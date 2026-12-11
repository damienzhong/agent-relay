package doctor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"agentrelay/internal/control"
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
	var dialed []string
	fail := false
	dial := func(_ context.Context, host string) error {
		dialed = append(dialed, host)
		if fail {
			return errors.New("dial tcp: lookup runtime.us-east-1.kiro.dev: no such host")
		}
		return nil
	}
	fs := Models(context.Background(), dial, []string{"kiro", "codex", "kiro"})
	if len(fs) != 1 || fs[0].Level != OK || len(dialed) != 1 || dialed[0] != ModelHosts["kiro"].Host {
		t.Fatalf("findings %+v dialed %v", fs, dialed)
	}
	fail = true
	fs = Models(context.Background(), dial, []string{"kiro"})
	if fs[0].Level != Fail || !strings.Contains(fs[0].Text, "no such host") || !strings.Contains(fs[0].Hint, "检查网络或代理") {
		t.Fatalf("failed %+v", fs)
	}
	if fs := Models(context.Background(), dial, []string{"codex"}); len(fs) != 0 {
		t.Fatalf("codex %+v", fs)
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
