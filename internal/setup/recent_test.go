package setup

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentrelay/internal/netproxy"
)

// The helper whose session folder changed last is marked recent and is the
// first screen's default among the ready ones; one not installed is never
// marked.
func TestMarkRecentPicksLastUsed(t *testing.T) {
	home := t.TempDir()
	old := time.Now().Add(-48 * time.Hour)
	for ex, dir := range sessionDirs {
		p := filepath.Join(home, dir)
		if err := os.MkdirAll(filepath.Join(p, "s"), 0o700); err != nil {
			t.Fatal(err)
		}
		at := old
		if ex == Claude {
			at = time.Now()
		}
		for _, x := range []string{filepath.Join(p, "s"), p} {
			if err := os.Chtimes(x, at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	found := &Detected{Path: "/bin/x", Verified: true}
	execs := []readiness{
		{Executor: Kiro, Found: found, Ready: true},
		{Executor: Codex, Found: found, Ready: true},
		{Executor: Claude, Found: found, Ready: true},
	}
	markRecent(execs, home)
	if !execs[2].Recent || execs[0].Recent || execs[1].Recent {
		t.Fatalf("recent %+v", execs)
	}
	if got := envExecutor(Flow{}, execs); got != Claude {
		t.Fatalf("default %s", got)
	}
	if got := envExecutor(Flow{Executor: Kiro}, execs); got != Kiro {
		t.Fatalf("the owner's choice wins: %s", got)
	}

	execs = []readiness{{Executor: Kiro, Found: found, Ready: true}, {Executor: Claude}}
	markRecent(execs, home)
	if execs[1].Recent || !execs[0].Recent {
		t.Fatalf("not installed is never recent: %+v", execs)
	}
}

// claudeScript is a fake claude: --version and `auth status --json`
// against a state file.
func claudeScript(state, version string) string {
	return fmt.Sprintf(`case "$1" in
--version) echo "%[2]s (Claude Code)" ;;
auth) if [ "$2" = status ]; then if [ -f %[1]q/claude-logged-in ]; then echo '{"loggedIn": true, "authMethod": "claude.ai", "email": "tester@example.invalid"}'; else echo '{"loggedIn": false}'; fi; exit 0; fi
  touch %[1]q/claude-logged-in ;;
*) exit 3 ;;
esac
`, state, version)
}

// Claude Code is detected at its location, its version gated on 2.1.x
// and its login read from `claude auth status --json`.
func TestClaudeDetectAndLogin(t *testing.T) {
	f := newFixture(t, func(f *fixture) {
		writeScript(t, filepath.Join(f.bin, "claude"), claudeScript(f.cli, "2.1.400"))
		f.cfg.Locations[Claude] = []string{filepath.Join(f.bin, "claude")}
	})
	ctx := context.Background()
	d := f.svc.Detect(ctx, Claude)
	best := d.Best()
	if best == nil || best.Version != "2.1.400" {
		t.Fatalf("detected %+v", d)
	}
	if ls := f.svc.CheckLogin(ctx, Claude, best.RealPath); ls.LoggedIn || ls.Code != "not_logged_in" {
		t.Fatalf("before login %+v", ls)
	}
	f.login(Claude, true)
	ls := f.svc.CheckLogin(ctx, Claude, best.RealPath)
	if !ls.LoggedIn || ls.Email != "tester@example.invalid" || ls.Account != "用 Claude 账号登录" {
		t.Fatalf("after login %+v", ls)
	}

	writeScript(t, filepath.Join(f.bin, "claude"), claudeScript(f.cli, "2.0.9"))
	if b := f.svc.Detect(ctx, Claude).Best(); b == nil || b.Verified {
		t.Fatalf("2.0.9 must not be verified: %+v", b)
	}
}

// 「网络代理」: a typed address is saved only when something listens on
// it, and then wins over the system proxy; empty follows the system again.
func TestProxyAddrSetting(t *testing.T) {
	sys := netproxy.Settings{HTTP: "10.0.0.1:3128", HTTPS: "10.0.0.1:3128"}
	f := newFixture(t, func(f *fixture) {
		f.cfg.Proxy = func(context.Context) netproxy.Settings { return sys }
	})
	ctx := context.Background()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	if err := f.svc.consoleSetting(ctx, "proxy_addr", addr); err == nil {
		t.Fatal("nothing listens there: refused")
	}
	if err := f.svc.consoleSetting(ctx, "proxy_addr", "socks5://127.0.0.1:1"); err == nil {
		t.Fatal("socks refused")
	}
	ln, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr = ln.Addr().String()
	if err := f.svc.consoleSetting(ctx, "proxy_addr", "http://"+addr); err != nil {
		t.Fatal(err)
	}
	if got := f.svc.proxy(); got.HTTPS != addr || got.HTTP != addr {
		t.Fatalf("typed proxy %+v", got)
	}
	if err := f.svc.consoleSetting(ctx, "proxy_addr", ""); err != nil {
		t.Fatal(err)
	}
	if got := f.svc.proxy(); got.HTTPS != sys.HTTPS {
		t.Fatalf("follows the system again: %+v", got)
	}
}

// Every console action the page sends goes through Do (the page's
// /api/action): 「工作站点」's "wt" was once refused there as 「不认识的操作」.
func TestConsoleActionsReachDo(t *testing.T) {
	f := newFixture(t)
	for _, a := range []string{"approve", "stop_task", "perm", "console_setting", "wt", "doctor", "health_recheck", "test_notify", "stop_bridge"} {
		err := f.svc.Do(context.Background(), ActionRequest{Action: a, Args: map[string]string{}})
		if we, ok := err.(ErrWorkspace); ok && we.Reason == "不认识的操作" {
			t.Errorf("%s: %v", a, err)
		}
	}
}
