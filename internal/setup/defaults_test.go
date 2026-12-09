package setup

import (
	"os"
	"path/filepath"
	"testing"
)

// The daily status starts on (R10.4); the IDE push stays off until the owner
// confirms the hook files (R9.3). A choice the owner saved stands on the next open.
func TestDailyStatusDefaultsOnAndIDEPushOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	f, err := openState(path)
	if err != nil {
		t.Fatal(err)
	}
	if f.p.Settings.IDEPush || !f.p.Settings.DailyStatus {
		t.Fatalf("new state: IDE push %v, daily status %v; want off and on", f.p.Settings.IDEPush, f.p.Settings.DailyStatus)
	}
	f.p.Settings.DailyStatus = false
	if err := f.update(func(p *persisted) { p.Settings = f.p.Settings; p.Defaults = f.p.Defaults }); err != nil {
		t.Fatal(err)
	}
	g, err := openState(path)
	if err != nil {
		t.Fatal(err)
	}
	if g.p.Settings.DailyStatus {
		t.Fatalf("the owner's choice was lost: %+v", g.p.Settings)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
