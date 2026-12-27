package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 0040：已有的团队按最早的协作任务补上建团队的时间，没有任务的记 0。
func TestMigration0040TeamCreated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 39); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project) VALUES (1, 'a', '/a'), (2, 'b', '/b')`,
		`INSERT INTO team_task (team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, created_at, updated_at)
		 VALUES (1, 1, 't', 's', '', '', 'v', 'digest', 'pending', 'b', 1, 1, '[]', 'd1', 'closed', 500, 600),
		        (1, 1, 't', 's', '', '', 'v', 'digest', 'pending', 'b', 1, 1, '[]', 'd2', 'closed', 300, 700)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int]int64{1: 300, 2: 0} {
		var got int64
		if err := db.QueryRow("SELECT created_at FROM ai_team WHERE id=?", id).Scan(&got); err != nil || got != want {
			t.Fatalf("team %d created_at %d want %d (%v)", id, got, want, err)
		}
	}
}
