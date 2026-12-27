package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 0045：团队管家。升级前的团队没有管家设置（跟着最好的模型），推荐的状态只认五种。
func TestMigration0045Butler(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 44); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO ai_team (id, name, project) VALUES (1, 'a', '/a')`)
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM team_butler").Scan(&n); err != nil || n != 0 {
		t.Fatalf("butlers %d %v", n, err)
	}
	mustExec(t, db, `INSERT INTO butler_rec (team_id, request, goal, state, tool, created_at) VALUES (1, 'r1', '做一件事', 'thinking', 'kiro', 1)`)
	_, err = db.Exec(`INSERT INTO butler_rec (team_id, request, goal, state, tool, created_at) VALUES (1, 'r2', '做一件事', 'merged', 'kiro', 1)`)
	expectConstraint(t, err, "unknown state")
	_, err = db.Exec(`INSERT INTO butler_rec (team_id, request, goal, state, tool, created_at) VALUES (1, 'r1', '又一件', 'ready', 'kiro', 1)`)
	expectConstraint(t, err, "same request")
}
