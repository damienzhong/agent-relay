package setup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The console's health says when the earlier bridge on this Mac runs with
// the app of a Lark line, with 「帮我停掉旧桥接」; not when it runs with
// another app or does not run.
func TestOldBridgeConflictInTheHealth(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.db.Exec(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
		VALUES (1, 'lark', 'lark', 'cli_same', 'kc', 'o', 'c', 0)`); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(f.home, ".kiro"), 0o700)
	os.WriteFile(filepath.Join(f.home, oldBridgeFile), []byte("LARK_APP_ID=cli_same\nLARK_APP_SECRET=s3cret\n"), 0o600)
	running := true
	oldBridgeRunning = func(context.Context, string) (OldBridgeProc, error) { return OldBridgeProc{Running: running}, nil }
	t.Cleanup(func() { oldBridgeRunning = OldBridgeRunning })
	find := func() string {
		f.svc.bridge.at = f.svc.bridge.at.AddDate(-1, 0, 0) // not the cached answer
		v, err := f.svc.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range v.Health {
			if h.Action == "stop_bridge" {
				return h.Text
			}
		}
		return ""
	}
	if got := find(); !strings.Contains(got, "cli_same") || strings.Contains(got, "s3cret") {
		t.Fatalf("conflict %q", got)
	}
	running = false
	if got := find(); got != "" {
		t.Fatalf("not running: %q", got)
	}
	running = true
	os.WriteFile(filepath.Join(f.home, oldBridgeFile), []byte("LARK_APP_ID=cli_other\n"), 0o600)
	if got := find(); got != "" {
		t.Fatalf("another app: %q", got)
	}
}
