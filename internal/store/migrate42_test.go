package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// 0042：已有的活记空的 need_guess；只收新功能、小改动、修问题。
func TestMigration0042NeedGuess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 41); err != nil {
		t.Fatal(err)
	}
	ins := `INSERT INTO team_task (team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, created_at, updated_at)
	 VALUES (1, 1, 't', 's', '', '', 'v', 'digest', 'pending', 'b', 1, 1, '[]', ?, 'closed', 1, 1)`
	if _, err := db.Exec(`INSERT INTO ai_team (id, name, project) VALUES (1, 'a', '/a')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ins, "d1"); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var guess string
	if err := db.QueryRow("SELECT need_guess FROM team_task WHERE dedupe='d1'").Scan(&guess); err != nil || guess != "" {
		t.Fatalf("need_guess %q %v", guess, err)
	}
	if _, err := db.Exec("UPDATE team_task SET need_guess='small' WHERE dedupe='d1'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE team_task SET need_guess='solo' WHERE dedupe='d1'"); err == nil || !strings.Contains(err.Error(), "CHECK") {
		t.Fatalf("took solo as a guess: %v", err)
	}
}
