package idesessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A session the Kiro IDE holds but that is idle and quiet may be bound
// (TeamIDEIdle); another program's lease, a lease being taken, a lease
// that cannot be read, a session generating, written in the last 15
// seconds or of unknown status may not. Binding never touches the lease.
func TestTeamUse(t *testing.T) {
	home := t.TempDir()
	k := KiroStore{Root: filepath.Join(home, ".kiro", "sessions")}
	leases := filepath.Join(home, ".kiro", "session-leases")
	if err := os.MkdirAll(leases, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	n := 0
	session := func(status string, written time.Duration) KiroSession {
		n++
		id := "sess_1111111" + string(rune('0'+n)) + "-1111-4111-8111-111111111111"
		dir := filepath.Join(k.Root, "h", id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, messagesFile)
		os.WriteFile(p, []byte("x"), 0o600)
		at := now.Add(-written)
		os.Chtimes(p, at, at)
		return KiroSession{ID: id, Dir: dir, Status: status}
	}
	lease := func(s KiroSession, body string) string {
		p := filepath.Join(leases, s.ID+".lease")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ide, _ := json.Marshal(map[string]any{"v": 1, "pid": 999999, "clientName": "kiro-ide"})
	cli, _ := json.Marshal(map[string]any{"v": 1, "pid": os.Getpid(), "clientName": "kiro-cli"})

	free := session("idle", time.Minute)
	held := session("idle", time.Minute)
	heldFile := lease(held, string(ide))
	other := session("idle", time.Minute)
	lease(other, string(cli))
	taking := session("idle", time.Minute)
	lease(taking, string(ide))
	os.WriteFile(filepath.Join(leases, taking.ID+".lease.lock"), []byte("{}"), 0o600)
	garbled := session("idle", time.Minute)
	lease(garbled, "held")
	generating := session("in_progress", time.Minute)
	lease(generating, string(ide))
	fresh := session("idle", 5*time.Second)
	lease(fresh, string(ide))
	unknown := session("", time.Minute)
	lease(unknown, string(ide))
	for _, c := range []struct {
		name string
		s    KiroSession
		want TeamUse
	}{
		{"free", free, TeamFree}, {"IDE, idle", held, TeamIDEIdle}, {"another program", other, TeamBlocked},
		{"lease being taken", taking, TeamBlocked}, {"unreadable lease", garbled, TeamBlocked}, {"generating", generating, TeamBlocked},
		{"written just now", fresh, TeamBlocked}, {"unknown status", unknown, TeamBlocked},
	} {
		if got := k.TeamUse(c.s, now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
		if k.AvailableForTeam(c.s, now) != (c.want != TeamBlocked) {
			t.Errorf("%s: AvailableForTeam disagrees", c.name)
		}
	}
	if b, err := os.ReadFile(heldFile); err != nil || string(b) != string(ide) {
		t.Fatal("the IDE's lease was touched")
	}
}
