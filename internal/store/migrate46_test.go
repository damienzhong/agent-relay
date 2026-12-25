package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 0046：管家的记录；升级前的推荐都是电脑上的，还没发过手机。
func TestMigration0046ButlerNote(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 45); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO butler_rec (team_id, request, goal, state, tool, created_at) VALUES (1, 'r1', '做一件事', 'ready', 'kiro', 1)`)
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var source string
	var posted int64
	if err := db.QueryRow("SELECT source, posted_at FROM butler_rec").Scan(&source, &posted); err != nil || source != "console" || posted != 0 {
		t.Fatalf("%q %d %v", source, posted, err)
	}
	mustExec(t, db, `INSERT INTO butler_note (team_id, kind, key, text, state, created_at) VALUES (1, 'done', 'busy-1', '重派了', 'closed', 1)`)
	_, err = db.Exec(`INSERT INTO butler_note (team_id, kind, key, text, state, created_at) VALUES (1, 'done', 'busy-1', '又一次', 'closed', 1)`)
	expectConstraint(t, err, "same key")
	_, err = db.Exec(`INSERT INTO butler_note (team_id, kind, key, text, state, created_at) VALUES (1, 'chat', 'k2', 'x', 'closed', 1)`)
	expectConstraint(t, err, "unknown kind")
}
