package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 0044：升级前的检查记空的证据。
func TestMigration0044CheckEvidence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 43); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project) VALUES (1, 'a', '/a')`,
		`INSERT INTO team_check (team_id, member_id, kind, due_at, state, started_at) VALUES (1, 1, 'daily', 1, 'done', 1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var ev string
	if err := db.QueryRow("SELECT evidence FROM team_check").Scan(&ev); err != nil || ev != "" {
		t.Fatalf("evidence %q %v", ev, err)
	}
}
