package setup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/netproxy"
)

// The setup page's kiro-cli calls (the model list here) and the run check
// get the system proxy the tasks get; without Config.Proxy they get none.
func TestSetupCLIGetsSystemProxy(t *testing.T) {
	p := netproxy.Settings{HTTP: "127.0.0.1:7890", HTTPS: "127.0.0.1:7890"}
	f := newFixture(t, func(f *fixture) {
		f.cfg.Proxy = func(context.Context) netproxy.Settings { return p }
	})
	seen := filepath.Join(f.cli, "kiro-env")
	writeScript(t, filepath.Join(f.bin, "kiro-cli"), `env > `+seen+`
echo '[{"model_name":"Claude Haiku 5.5","model_id":"claude-haiku-5.5"}]'
`)
	ms, err := f.svc.ListModels(context.Background(), filepath.Join(f.bin, "kiro-cli"))
	if err != nil || len(ms) != 1 {
		t.Fatalf("ListModels = %v, %v", ms, err)
	}
	b, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"HTTPS_PROXY=http://127.0.0.1:7890", "http_proxy=http://127.0.0.1:7890",
		"NO_PROXY=localhost,127.0.0.1,::1", "KIRO_HOME=" + f.svc.kiroHome()} {
		if !strings.Contains(string(b), want+"\n") {
			t.Errorf("kiro-cli env lacks %s:\n%s", want, b)
		}
	}
	if got := f.svc.proxy(); got.HTTPS != p.HTTPS {
		t.Errorf("run check proxy = %+v", got)
	}

	g := newFixture(t)
	for _, kv := range g.svc.envFor(Kiro) {
		if name, _, _ := strings.Cut(kv, "="); strings.Contains(strings.ToLower(name), "proxy") {
			t.Errorf("no Config.Proxy, yet %s", kv)
		}
	}
}
