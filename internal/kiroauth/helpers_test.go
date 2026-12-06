package kiroauth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fake is a synthetic IDE login and kiro-cli database in a temp directory
// whose path has spaces, like the real "Application Support".
type fake struct {
	t      *testing.T
	paths  Paths
	hash   string
	tokens []string // every synthetic secret written, to look for leaks
	n      int
}

func newFake(t *testing.T) *fake {
	t.Helper()
	root := filepath.Join(t.TempDir(), "home dir")
	f := &fake{t: t, hash: randHex(t, 20)}
	f.paths = Paths{
		IDEToken: filepath.Join(root, ".aws", "sso", "cache", "kiro-auth-token.json"),
		Database: filepath.Join(root, "Library", "Application Support", "kiro-cli", "data.sqlite3"),
		State:    filepath.Join(root, "AgentRelay", "kiro-auth-sync.json"),
		Backups:  filepath.Join(root, "AgentRelay", "kiro-auth-backups"),
	}
	for _, d := range []string{filepath.Dir(f.paths.IDEToken), filepath.Dir(f.paths.Database)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	db := f.open()
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE auth_kv (key TEXT PRIMARY KEY, value TEXT);
		INSERT INTO auth_kv VALUES ('other:key', '{"keep":"me"}')`); err != nil {
		t.Fatal(err)
	}
	return f
}

func randHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func (f *fake) open() *sql.DB {
	db, err := sql.Open("sqlite", f.paths.Database)
	if err != nil {
		f.t.Fatal(err)
	}
	return db
}

func (f *fake) secret(kind string) string {
	s := "SYNTH-" + kind + "-" + randHex(f.t, 8)
	f.tokens = append(f.tokens, s)
	return s
}

// ideLogin writes a new IDE login expiring at expires and returns its
// access and refresh tokens.
func (f *fake) ideLogin(expires time.Time) (access, refresh string) {
	f.t.Helper()
	access, refresh = f.secret("ACCESS"), f.secret("REFRESH")
	f.writeJSON(f.paths.IDEToken, map[string]any{
		"accessToken": access, "refreshToken": refresh, "expiresAt": expires.UTC().Format("2006-01-02T15:04:05.000Z"),
		"clientIdHash": f.hash, "region": "us-east-1", "authMethod": "IdC", "provider": "Enterprise",
	})
	serialized, _ := json.Marshal(map[string]string{"initiateLoginUri": "https://d-0000000000.awsapps.com/start"})
	payload, _ := json.Marshal(map[string]string{"serialized": string(serialized)})
	jwt := "eyJhbGciOiJIUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(payload) + "." + f.secret("SIG")
	f.writeJSON(filepath.Join(filepath.Dir(f.paths.IDEToken), f.hash+".json"), map[string]any{
		"clientId": f.secret("CLIENTID"), "clientSecret": jwt, "expiresAt": expires.Add(90 * 24 * time.Hour).UTC().Format(time.RFC3339),
	})
	f.tokens = append(f.tokens, jwt)
	return access, refresh
}

func (f *fake) writeJSON(path string, v any) {
	f.t.Helper()
	b, _ := json.Marshal(v)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// row returns the raw value of key in the database, "" when missing.
func (f *fake) row(key string) string {
	f.t.Helper()
	db := f.open()
	defer db.Close()
	var v string
	err := db.QueryRow("SELECT value FROM auth_kv WHERE key = ?", key).Scan(&v)
	if err == sql.ErrNoRows {
		return ""
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *fake) setRow(key string, v map[string]any) {
	f.t.Helper()
	b, _ := json.Marshal(v)
	db := f.open()
	defer db.Close()
	if _, err := db.Exec("INSERT OR REPLACE INTO auth_kv (key, value) VALUES (?, ?)", key, string(b)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fake) tokenRow() map[string]any {
	f.t.Helper()
	m := map[string]any{}
	if v := f.row(KeyToken); v != "" {
		if err := json.Unmarshal([]byte(v), &m); err != nil {
			f.t.Fatal(err)
		}
	}
	return m
}

func (f *fake) backups() []string {
	names, _ := filepath.Glob(filepath.Join(f.paths.Backups, backupPattern))
	return names
}

// sync runs one sync at a clock that moves one second per call, and checks
// that neither the result nor the error carries a synthetic secret.
func (f *fake) sync() (Result, error) {
	f.t.Helper()
	f.n++
	s := &Syncer{Paths: f.paths, Now: func() time.Time { return time.Date(2026, 12, 7, 3, 0, f.n, 0, time.UTC) }}
	res, err := s.Sync(context.Background())
	f.noSecrets(fmt.Sprintf("%+v", res))
	if err != nil {
		f.noSecrets(err.Error())
	}
	if b, rerr := os.ReadFile(f.paths.State); rerr == nil {
		f.noSecrets(string(b))
	}
	return res, err
}

func (f *fake) noSecrets(s string) {
	f.t.Helper()
	for _, tok := range f.tokens {
		if strings.Contains(s, tok) {
			f.t.Fatalf("output contains a synthetic secret: %q", s)
		}
	}
}
