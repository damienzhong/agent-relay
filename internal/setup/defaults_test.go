package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The IDE push starts on (R9.3) and the daily status off (the owner asks
// with /status); a choice the owner saved stands on the next open.
func TestIDEPushOnDailyStatusOffByDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	f, err := openState(path)
	if err != nil {
		t.Fatal(err)
	}
	if !f.p.Settings.IDEPush || f.p.Settings.DailyStatus {
		t.Fatalf("new state: IDE push %v, daily status %v; want on, off", f.p.Settings.IDEPush, f.p.Settings.DailyStatus)
	}
	f.p.Settings.IDEPush, f.p.Settings.DailyStatus = false, true
	if err := f.update(func(p *persisted) { p.Settings = f.p.Settings; p.Defaults = f.p.Defaults }); err != nil {
		t.Fatal(err)
	}
	g, err := openState(path)
	if err != nil {
		t.Fatal(err)
	}
	if g.p.Settings.IDEPush || !g.p.Settings.DailyStatus {
		t.Fatalf("the owner's choice was lost: %+v", g.p.Settings)
	}
}

// A state from before version 3 had the daily status on by default: it is
// turned off once, the IDE push left as the owner had it.
func TestDailyStatusTurnedOffOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	old, _ := json.Marshal(map[string]any{"defaults": 2, "settings": map[string]any{"ide_push": false, "daily_status": true}})
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := openState(path)
	if err != nil {
		t.Fatal(err)
	}
	if f.p.Settings.IDEPush || f.p.Settings.DailyStatus || f.p.Defaults != settingsDefaults {
		t.Fatalf("migrated %+v defaults %d", f.p.Settings, f.p.Defaults)
	}
}
