package kiroauth

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

var expiry = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

func TestSyncIDENotLoggedIn(t *testing.T) {
	f := newFake(t)
	before, _ := os.ReadFile(f.paths.Database)
	res, err := f.sync()
	if err != nil || res.Status != IDENotLoggedIn {
		t.Fatalf("no token file: %+v, %v", res, err)
	}
	// A token file without tokens is not a login either.
	f.writeJSON(f.paths.IDEToken, map[string]any{"clientIdHash": f.hash, "expiresAt": "2026-12-07T12:00:00Z"})
	if res, err := f.sync(); err != nil || res.Status != IDENotLoggedIn {
		t.Fatalf("token file without tokens: %+v, %v", res, err)
	}
	after, _ := os.ReadFile(f.paths.Database)
	if !bytes.Equal(before, after) {
		t.Fatal("database changed")
	}
	if _, err := os.Stat(f.paths.Backups); !os.IsNotExist(err) {
		t.Fatal("backup directory created without a sync")
	}
}

func TestSyncIDEUnsupported(t *testing.T) {
	f := newFake(t)
	f.ideLogin(expiry)
	os.Remove(filepath.Join(filepath.Dir(f.paths.IDEToken), f.hash+".json"))
	if res, err := f.sync(); err != nil || res.Status != IDEUnsupported {
		t.Fatalf("no registration: %+v, %v", res, err)
	}
	// clientIdHash names a file next to the token; anything but a hash is
	// refused before a path is built from it.
	for _, h := range []string{"", "../../../etc/passwd", "abc"} {
		f.writeJSON(f.paths.IDEToken, map[string]any{"accessToken": f.secret("A"), "refreshToken": f.secret("R"),
			"expiresAt": "2026-12-07T12:00:00Z", "clientIdHash": h})
		if res, err := f.sync(); err != nil || res.Status != IDEUnsupported {
			t.Fatalf("clientIdHash %q: %+v, %v", h, res, err)
		}
	}
	if f.row(KeyToken) != "" {
		t.Fatal("database written")
	}
}

// The first sync backs the database up, writes both rows, keeps fields
// kiro-cli added, reads them back and records the IDE fingerprint.
func TestSyncWritesBacksUpAndVerifies(t *testing.T) {
	f := newFake(t)
	f.setRow(KeyToken, map[string]any{"access_token": f.secret("OLDACCESS"), "refresh_token": f.secret("OLDREFRESH"),
		"expires_at": "2026-12-01T00:00:00Z", "start_url": "https://d-0000000000.awsapps.com/start", "telemetry_generation": 3})
	oldRow := f.row(KeyToken)
	access, refresh := f.ideLogin(expiry)

	res, err := f.sync()
	if err != nil || res.Status != Synced || !res.ExpiresAt.Equal(expiry) {
		t.Fatalf("sync: %+v, %v", res, err)
	}
	tok := f.tokenRow()
	if tok["access_token"] != access || tok["refresh_token"] != refresh || tok["expires_at"] != "2026-12-07T12:00:00Z" ||
		tok["start_url"] != "https://d-0000000000.awsapps.com/start" || tok["oauth_flow"] != "Pkce" || tok["region"] != "us-east-1" {
		t.Fatalf("token row %v", tok)
	}
	if tok["telemetry_generation"] != float64(3) {
		t.Fatalf("field kiro-cli added was dropped: %v", tok)
	}
	if f.row(KeyRegistration) == "" || f.row("other:key") != `{"keep":"me"}` {
		t.Fatal("registration missing or other rows changed")
	}

	// The backup is the database as it was before the write.
	backups := f.backups()
	if len(backups) != 1 || backups[0] != res.Backup {
		t.Fatalf("backups %v, result %q", backups, res.Backup)
	}
	fi, err := os.Stat(res.Backup)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode: %v %v", fi, err)
	}
	bf := &fake{t: t, paths: Paths{Database: res.Backup}}
	if got := bf.row(KeyToken); got != oldRow {
		t.Fatalf("backup token row %q; want the old one", got)
	}
	if fi, err := os.Stat(f.paths.State); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file: %v %v", fi, err)
	}
}

// IDE unchanged, database different: kiro-cli refreshed the login and the
// sync leaves it alone. IDE unchanged and database equal: nothing to do.
func TestSyncKeepsCLIRefresh(t *testing.T) {
	f := newFake(t)
	f.ideLogin(expiry)
	if res, err := f.sync(); err != nil || res.Status != Synced {
		t.Fatalf("first sync: %+v, %v", res, err)
	}
	if res, err := f.sync(); err != nil || res.Status != Unchanged || res.Backup != "" {
		t.Fatalf("second sync: %+v, %v", res, err)
	}
	refreshed := f.tokenRow()
	refreshed["access_token"] = f.secret("CLIACCESS")
	refreshed["expires_at"] = "2026-12-07T13:00:00Z"
	f.setRow(KeyToken, refreshed)
	before := f.row(KeyToken)
	res, err := f.sync()
	if err != nil || res.Status != CLIRefreshed {
		t.Fatalf("after kiro-cli refresh: %+v, %v", res, err)
	}
	if f.row(KeyToken) != before {
		t.Fatal("kiro-cli's own refresh was overwritten")
	}
	if n := len(f.backups()); n != 1 {
		t.Fatalf("%d backups; want only the first sync's", n)
	}
}

// A new IDE login is written again; only the newest backups are kept.
func TestSyncIDEChangedAndBackupsPruned(t *testing.T) {
	f := newFake(t)
	for i := 0; i < Keep+2; i++ {
		access, _ := f.ideLogin(expiry.Add(time.Duration(i) * time.Hour))
		res, err := f.sync()
		if err != nil || res.Status != Synced {
			t.Fatalf("sync %d: %+v, %v", i, res, err)
		}
		if f.tokenRow()["access_token"] != access {
			t.Fatalf("sync %d did not write the new login", i)
		}
	}
	if n := len(f.backups()); n != Keep {
		t.Fatalf("%d backups; want %d", n, Keep)
	}
}

// ideClientID is the client ID of the IDE login's registration.
func (f *fake) ideClientID() string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(filepath.Dir(f.paths.IDEToken), f.hash+".json"))
	if err != nil {
		f.t.Fatal(err)
	}
	var r struct {
		ClientID string `json:"clientId"`
	}
	json.Unmarshal(b, &r)
	return r.ClientID
}

// The IDE changed, but kiro-cli's login (the same registration) expires
// later: it refreshed after the IDE did, and its login is newer, so it is
// kept.
func TestSyncKeepsNewerCLILogin(t *testing.T) {
	f := newFake(t)
	f.ideLogin(expiry)
	f.setRow(KeyRegistration, map[string]any{"client_id": f.ideClientID()})
	f.setRow(KeyToken, map[string]any{"access_token": f.secret("CLIACCESS"), "refresh_token": f.secret("CLIREFRESH"),
		"expires_at": "2026-12-07T15:00:00.123Z"})
	before := f.row(KeyToken)
	res, err := f.sync()
	if err != nil || res.Status != CLINewer {
		t.Fatalf("sync: %+v, %v", res, err)
	}
	if f.row(KeyToken) != before || len(f.backups()) != 0 {
		t.Fatal("newer kiro-cli login overwritten or backed up")
	}
}

// The owner switched accounts in the IDE (a new registration): the IDE's
// login is written although kiro-cli's old one expires later
// (2026-12-12: the old account's token outlived the new IDE login).
func TestSyncNewIDELoginWinsOverLaterExpiry(t *testing.T) {
	f := newFake(t)
	f.setRow(KeyRegistration, map[string]any{"client_id": f.secret("OLDCLIENT")})
	f.setRow(KeyToken, map[string]any{"access_token": f.secret("CLIACCESS"), "refresh_token": f.secret("CLIREFRESH"),
		"expires_at": "2026-12-07T15:00:00.123Z", "start_url": "https://d-0000000000.awsapps.com/start"})
	access, _ := f.ideLogin(expiry)
	res, err := f.sync()
	if err != nil || res.Status != Synced || f.tokenRow()["access_token"] != access {
		t.Fatalf("sync: %+v, %v", res, err)
	}
}

// When the rows read back differ from the IDE login, the sync fails, names
// the backup and says nothing about the tokens.
func TestSyncVerifyFailure(t *testing.T) {
	f := newFake(t)
	db := f.open()
	_, err := db.Exec(`CREATE TRIGGER mangle AFTER INSERT ON auth_kv WHEN NEW.key = 'kirocli:odic:token'
		BEGIN UPDATE auth_kv SET value = '{"access_token":"mangled"}' WHERE key = NEW.key; END`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	f.ideLogin(expiry)
	res, err := f.sync()
	if err == nil || res.Status == Synced {
		t.Fatalf("sync: %+v, %v; want a verification error", res, err)
	}
	if res.Backup == "" || !bytes.Contains([]byte(err.Error()), []byte(res.Backup)) {
		t.Fatalf("error %q does not name the backup %q", err, res.Backup)
	}
	if _, serr := os.Stat(f.paths.State); !os.IsNotExist(serr) {
		t.Fatal("fingerprint recorded for a failed sync")
	}
}

func TestSyncDatabaseMissing(t *testing.T) {
	f := newFake(t)
	f.ideLogin(expiry)
	os.Remove(f.paths.Database)
	if _, err := f.sync(); err == nil {
		t.Fatal("sync created a database")
	}
	if _, err := os.Stat(f.paths.Database); !os.IsNotExist(err) {
		t.Fatal("database created")
	}
}

// Rounds start in parallel; the syncs are serialized, so exactly one
// writes and backs up.
func TestSyncSerialized(t *testing.T) {
	f := newFake(t)
	f.ideLogin(expiry)
	s := &Syncer{Paths: f.paths}
	var wg sync.WaitGroup
	statuses := make(chan Status, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := s.Sync(context.Background())
			if err != nil {
				t.Error(err)
			}
			statuses <- res.Status
		}()
	}
	wg.Wait()
	close(statuses)
	synced := 0
	for st := range statuses {
		if st == Synced {
			synced++
		}
	}
	if synced != 1 || len(f.backups()) != 1 {
		t.Fatalf("%d syncs wrote, %d backups; want 1 and 1", synced, len(f.backups()))
	}
}
