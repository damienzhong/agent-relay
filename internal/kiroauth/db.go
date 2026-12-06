package kiroauth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"modernc.org/sqlite"
)

// openDB opens kiro-cli's existing login database; it never creates one.
// kiro-cli may hold it at the same time, hence the busy timeout.
func openDB(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, errors.New("kiroauth: kiro-cli's login database is missing")
	}
	q := url.Values{}
	q.Set("mode", "rw")
	q.Add("_pragma", "busy_timeout(10000)")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String())
	if err != nil {
		return nil, errors.New("kiroauth: cannot open kiro-cli's login database")
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// readRow returns the JSON object stored under key, nil when there is none.
func readRow(ctx context.Context, db *sql.DB, key string) (map[string]any, error) {
	var value string
	err := db.QueryRowContext(ctx, "SELECT value FROM auth_kv WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("kiroauth: cannot read kiro-cli's login database")
	}
	m := map[string]any{}
	if json.Unmarshal([]byte(value), &m) != nil {
		return nil, nil // unreadable rows are replaced like missing ones
	}
	return m, nil
}

// writeRows replaces the rows in one transaction. UPDATE first, INSERT when
// there was none, so it does not depend on a unique index on key.
func writeRows(ctx context.Context, db *sql.DB, rows map[string]map[string]any) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("kiroauth: cannot write kiro-cli's login database")
	}
	defer tx.Rollback()
	for key, v := range rows {
		b, err := json.Marshal(v)
		if err != nil {
			return errors.New("kiroauth: cannot encode the login")
		}
		r, err := tx.ExecContext(ctx, "UPDATE auth_kv SET value = ? WHERE key = ?", string(b), key)
		if err != nil {
			return errors.New("kiroauth: cannot write kiro-cli's login database")
		}
		if n, err := r.RowsAffected(); err == nil && n > 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO auth_kv (key, value) VALUES (?, ?)", key, string(b)); err != nil {
			return errors.New("kiroauth: cannot write kiro-cli's login database")
		}
	}
	if tx.Commit() != nil {
		return errors.New("kiroauth: cannot write kiro-cli's login database")
	}
	return nil
}

// verify reads the rows back and compares them with the IDE login.
func verify(ctx context.Context, db *sql.DB, tok ideToken, reg ideRegistration) error {
	t, err := readRow(ctx, db, KeyToken)
	if err != nil {
		return err
	}
	r, err := readRow(ctx, db, KeyRegistration)
	if err != nil {
		return err
	}
	if t == nil || r == nil || t["access_token"] != tok.AccessToken || t["refresh_token"] != tok.RefreshToken ||
		r["client_id"] != reg.ClientID || r["client_secret"] != reg.ClientSecret {
		return errors.New("kiroauth: kiro-cli's login database does not match the IDE login after writing")
	}
	return nil
}

// backuper is the backup API of modernc.org/sqlite's connection.
type backuper interface {
	NewBackup(dstURI string) (*sqlite.Backup, error)
}

// backupDB copies the whole database with the SQLite backup API into a new
// file in dir, readable only by the owner, and prunes old backups.
func backupDB(ctx context.Context, db *sql.DB, dir string, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("kiroauth: backup directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("kiroauth: backup directory: %w", err)
	}
	dst := filepath.Join(dir, "kiro-cli-"+now.UTC().Format("20060102-150405.000000000")+".sqlite3")
	// Create the file first so it is never readable by others.
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("kiroauth: backup file: %w", err)
	}
	f.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		os.Remove(dst)
		return "", errors.New("kiroauth: cannot back up kiro-cli's login database")
	}
	defer conn.Close()
	err = conn.Raw(func(dc any) error {
		b, ok := dc.(backuper)
		if !ok {
			return errors.New("kiroauth: the SQLite driver has no backup API")
		}
		bk, err := b.NewBackup(dst)
		if err != nil {
			return err
		}
		for more := true; more; {
			if more, err = bk.Step(-1); err != nil {
				bk.Finish()
				return err
			}
		}
		return bk.Finish()
	})
	if err != nil {
		os.Remove(dst)
		return "", errors.New("kiroauth: cannot back up kiro-cli's login database")
	}
	pruneBackups(dir)
	return dst, nil
}
