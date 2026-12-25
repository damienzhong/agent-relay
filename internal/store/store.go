// Package store opens the AgentRelay SQLite database with the pure Go driver,
// so builds work with CGO_ENABLED=0.
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Open opens or creates the database at path with WAL, foreign keys and a
// busy timeout enabled on every connection, then applies pending migrations.
//
// Write transactions start with BEGIN IMMEDIATE (_txlock=immediate): a
// deferred transaction that reads and then writes fails with "database is
// locked" when another writer got in between, and busy_timeout cannot retry
// that upgrade. Taking the write lock at BEGIN lets busy_timeout queue writers.
// The timeout is 30 seconds: with 50 concurrent writers on a loaded machine
// 5 seconds was not enough for the last one in the queue.
func Open(path string) (*sql.DB, error) {
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() +
		"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(30000)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: open: %w", err)
	}
	if err := Migrate(context.Background(), db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// Migrate applies the embedded migrations newer than PRAGMA user_version,
// each in its own transaction together with the version bump. Running it
// again is a no-op.
func Migrate(ctx context.Context, db *sql.DB) error {
	return migrate(ctx, db, 0)
}

// migrate applies the migrations up to version upTo (0: all of them).
func migrate(ctx context.Context, db *sql.DB, upTo int) error {
	names, err := fs.Glob(migrationFS, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	sort.Strings(names)
	if upTo > 0 && upTo < len(names) {
		names = names[:upTo]
	}
	for i, name := range names {
		version := i + 1
		body, err := migrationFS.ReadFile(name)
		if err != nil {
			return fmt.Errorf("store: migrate: %w", err)
		}
		if err := applyMigration(ctx, db, version, string(body)); err != nil {
			return fmt.Errorf("store: migrate %s: %w", name, err)
		}
	}
	return nil
}

func applyMigration(ctx context.Context, db *sql.DB, version int, body string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	if current >= version {
		return nil
	}
	// A migration that edits table definitions in place (writable_schema)
	// must bump schema_version, so every connection reads the new
	// definitions, and leave a database that passes the integrity check.
	editsSchema := strings.Contains(body, "writable_schema")
	var schemaVersion int
	if editsSchema {
		if err := tx.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&schemaVersion); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, body); err != nil {
		return err
	}
	if editsSchema {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA schema_version = %d", schemaVersion+1)); err != nil {
			return err
		}
		var ok string
		if err := tx.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&ok); err != nil {
			return err
		}
		if ok != "ok" {
			return fmt.Errorf("integrity check after the schema edit: %s", ok)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
		return err
	}
	return tx.Commit()
}

// Migrations are the embedded migrations' file names, in order (the
// database's user_version is how many of them it has).
func Migrations() []string {
	names, _ := fs.Glob(migrationFS, "migrations/*.sql")
	sort.Strings(names)
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = path.Base(n)
	}
	return out
}
