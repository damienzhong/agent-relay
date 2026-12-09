package setup

import (
	"path/filepath"
	"testing"
)

// The IDE push and the daily status start on (R9.3, R10.4); a choice the
// owner saved stands on the next open.
func TestIDEPushAndDailyStatusDefaultOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	f, err := openState(path)
	if err != nil {
		t.Fatal(err)
	}
	if !f.p.Settings.IDEPush || !f.p.Settings.DailyStatus {
		t.Fatalf("new state: IDE push %v, daily status %v; want both on", f.p.Settings.IDEPush, f.p.Settings.DailyStatus)
	}
	f.p.Settings.IDEPush, f.p.Settings.DailyStatus = false, false
	if err := f.update(func(p *persisted) { p.Settings = f.p.Settings; p.Defaults = f.p.Defaults }); err != nil {
		t.Fatal(err)
	}
	g, err := openState(path)
	if err != nil {
		t.Fatal(err)
	}
	if g.p.Settings.IDEPush || g.p.Settings.DailyStatus {
		t.Fatalf("the owner's choice was lost: %+v", g.p.Settings)
	}
}
