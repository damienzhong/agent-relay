package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 0049：原来的推荐都是从工作台来的（task_from 记 0）。
func TestMigration0049ButlerTask(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 48); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO butler_rec (team_id, request, goal, state, tool, created_at) VALUES (1, 'r1', 'g', 'ready', 'kiro', 1)`)
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var from int64 = -1
	if err := db.QueryRow("SELECT task_from FROM butler_rec").Scan(&from); err != nil || from != 0 {
		t.Fatalf("%d %v", from, err)
	}
}
