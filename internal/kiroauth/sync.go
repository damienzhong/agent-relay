package kiroauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Row keys in kiro-cli's auth_kv table.
const (
	KeyToken        = "kirocli:odic:token"
	KeyRegistration = "kirocli:odic:device-registration"
)

// Keep is how many backups of the login database are kept.
const Keep = 5

// scopes and oauthFlow are what kiro-cli records for an IAM Identity
// Center login.
var scopes = []string{
	"codewhisperer:completions", "codewhisperer:analysis", "codewhisperer:conversations",
	"codewhisperer:transformations", "codewhisperer:taskassist",
}

const oauthFlow = "Pkce"

// Paths are the files the sync reads and writes. All are required.
type Paths struct {
	// IDEToken is the IDE's kiro-auth-token.json; the registration is read
	// from the same directory.
	IDEToken string
	// Database is kiro-cli's login database (data.sqlite3).
	Database string
	// State records the fingerprint of the last IDE login written, in
	// AgentRelay's application data directory.
	State string
	// Backups is the directory for database backups, in AgentRelay's
	// application data directory.
	Backups string
}

// DefaultPaths are the real locations for the owner with home directory
// home and AgentRelay's application data directory appData.
func DefaultPaths(home, appData string) Paths {
	return Paths{
		IDEToken: filepath.Join(home, ".aws", "sso", "cache", "kiro-auth-token.json"),
		Database: filepath.Join(home, "Library", "Application Support", "kiro-cli", "data.sqlite3"),
		State:    filepath.Join(appData, "kiro-auth-sync.json"),
		Backups:  filepath.Join(appData, "kiro-auth-backups"),
	}
}

// Status is what a sync did.
type Status string

const (
	// Synced: the IDE login was written to kiro-cli's database.
	Synced Status = "synced"
	// Unchanged: the IDE login did not change since the last sync and the
	// database still has it.
	Unchanged Status = "unchanged"
	// CLIRefreshed: the IDE login did not change but the database differs,
	// so kiro-cli refreshed the login itself; it is kept.
	CLIRefreshed Status = "cli_refreshed"
	// CLINewer: the IDE login changed, but the database has the same login
	// (the same client registration) expiring later: kiro-cli refreshed
	// after the IDE did; it is kept.
	CLINewer Status = "cli_newer"
	// AlreadyEqual: the IDE login changed and the database already has it.
	AlreadyEqual Status = "already_equal"
	// IDENotLoggedIn: there is no IDE login to copy.
	IDENotLoggedIn Status = "ide_not_logged_in"
	// IDEUnsupported: the IDE login is not an IAM Identity Center login
	// (no client registration), the only kind supported.
	IDEUnsupported Status = "ide_unsupported"
)

// Result says what happened; it never contains tokens.
type Result struct {
	Status Status
	// ExpiresAt is when the IDE's access token expires (zero when there is
	// no IDE login).
	ExpiresAt time.Time
	// Backup is the backup written before the database was changed.
	Backup string
}

// Syncer syncs the IDE login. Calls are serialized: rounds start in
// parallel and would otherwise race on the database and the backups.
type Syncer struct {
	Paths Paths
	// Now defaults to time.Now.
	Now func() time.Time

	mu sync.Mutex
}

type state struct {
	Fingerprint string `json:"fingerprint"`
	SyncedAt    string `json:"synced_at"`
	ExpiresAt   string `json:"expires_at"`
	Backup      string `json:"backup,omitempty"`
}

// fingerprint identifies an IDE login without keeping its tokens.
func fingerprint(tok ideToken) string {
	h := sha256.Sum256([]byte(tok.AccessToken + "\n" + tok.RefreshToken + "\n" + tok.ExpiresAt))
	return hex.EncodeToString(h[:])
}

// Sync copies the IDE login into kiro-cli's database when the rules allow
// it. Errors never contain tokens or file contents.
func (s *Syncer) Sync(ctx context.Context) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.Paths
	if p.IDEToken == "" || p.Database == "" || p.State == "" || p.Backups == "" {
		return Result{}, errors.New("kiroauth: all paths are required")
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	tok, reg, err := readIDE(p.IDEToken)
	switch {
	case errors.Is(err, errNotLoggedIn):
		return Result{Status: IDENotLoggedIn}, nil
	case errors.Is(err, errUnsupported):
		return Result{Status: IDEUnsupported}, nil
	case err != nil:
		return Result{}, err
	}
	expires, _ := parseTime(tok.ExpiresAt)
	res := Result{ExpiresAt: expires}
	fp := fingerprint(tok)
	last, err := readState(p.State)
	if err != nil {
		return Result{}, err
	}

	db, err := openDB(p.Database)
	if err != nil {
		return Result{}, err
	}
	defer db.Close()
	cur, err := readRow(ctx, db, KeyToken)
	if err != nil {
		return Result{}, err
	}
	same := cur != nil && cur["access_token"] == tok.AccessToken && cur["refresh_token"] == tok.RefreshToken
	if last.Fingerprint == fp && cur != nil {
		res.Status = Unchanged
		if !same {
			res.Status = CLIRefreshed
		}
		return res, nil
	}
	record := func(backup string) error {
		return writeState(p.State, state{Fingerprint: fp, SyncedAt: now().UTC().Format(time.RFC3339),
			ExpiresAt: isoZ(expires), Backup: filepath.Base(backup)})
	}
	if same {
		res.Status = AlreadyEqual
		return res, record("")
	}
	// kiro-cli's login is newer only when it is the same login, refreshed
	// by kiro-cli after the IDE: the same OIDC client registration. A
	// different registration is a new login in the IDE (the owner logged
	// in again or switched accounts), and the IDE's wins whatever the
	// expiry says.
	curReg, err := readRow(ctx, db, KeyRegistration)
	if err != nil {
		return Result{}, err
	}
	sameLogin := curReg != nil && curReg["client_id"] == reg.ClientID
	if cur != nil && sameLogin {
		if exp, ok := cur["expires_at"].(string); ok {
			if t, err := parseTime(exp); err == nil && t.After(expires) {
				res.Status = CLINewer
				return res, record("")
			}
		}
	}

	startURL := startURLOf(reg.ClientSecret)
	if startURL == "" {
		startURL = tok.StartURL
	}
	if startURL == "" && cur != nil {
		startURL, _ = cur["start_url"].(string)
	}
	if startURL == "" {
		return Result{}, errors.New("kiroauth: no start URL for the IDE login; nothing written")
	}
	token := map[string]any{}
	for k, v := range cur { // keep fields kiro-cli added
		token[k] = v
	}
	token["access_token"] = tok.AccessToken
	token["refresh_token"] = tok.RefreshToken
	token["expires_at"] = isoZ(expires)
	token["region"] = tok.Region
	token["start_url"] = startURL
	token["oauth_flow"] = oauthFlow
	token["scopes"] = scopes
	registration := map[string]any{
		"client_id": reg.ClientID, "client_secret": reg.ClientSecret,
		"region": tok.Region, "oauth_flow": oauthFlow, "scopes": scopes,
	}
	if t, err := parseTime(reg.ExpiresAt); err == nil {
		registration["client_secret_expires_at"] = isoZ(t)
	}

	backup, err := backupDB(ctx, db, p.Backups, now())
	if err != nil {
		return Result{}, err
	}
	res.Backup = backup
	if err := writeRows(ctx, db, map[string]map[string]any{KeyToken: token, KeyRegistration: registration}); err != nil {
		return res, fmt.Errorf("%w; the database is unchanged or can be restored from %s", err, backup)
	}
	if err := verify(ctx, db, tok, reg); err != nil {
		return res, fmt.Errorf("%w; restore from %s", err, backup)
	}
	res.Status = Synced
	return res, record(backup)
}

func readState(path string) (state, error) {
	var st state
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, errors.New("kiroauth: cannot read the sync state")
	}
	if json.Unmarshal(b, &st) != nil {
		return state{}, nil // a damaged record only means "changed"
	}
	return st, nil
}

func writeState(path string, st state) error {
	b, _ := json.MarshalIndent(st, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("kiroauth: sync state: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".kiro-auth-sync-*")
	if err != nil {
		return fmt.Errorf("kiroauth: sync state: %w", err)
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o600)
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
		return fmt.Errorf("kiroauth: sync state: %w", err)
	}
	return nil
}

// backupPattern matches backup files; their names sort by time.
const backupPattern = "kiro-cli-*.sqlite3"

// pruneBackups keeps the Keep newest backups.
func pruneBackups(dir string) {
	names, err := filepath.Glob(filepath.Join(dir, backupPattern))
	if err != nil {
		return
	}
	sort.Strings(names)
	for ; len(names) > Keep; names = names[1:] {
		os.Remove(names[0])
	}
}
