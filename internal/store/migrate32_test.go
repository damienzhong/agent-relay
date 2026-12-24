package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migration 0032 marks the needs done before it as retro'd (skipped): no
// retro is made up for them, nothing spends credits.
func TestMigration0032SkipsOldNeeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 31); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project, handoff) VALUES (1, '团队', '/p', '/h')`,
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, source_kind, created_at, updated_at)
		 VALUES (1, 1, 1, '做完的', '需求', '', 'y', 'sha256:y', 'digest', 'pending', 'b', 1, 3, '[]', 'd1', 'closed', 'need', 0, 7),
		        (2, 1, 1, '在做的', '需求', '', 'z', 'sha256:z', 'digest', 'pending', 'b', 1, 3, '[]', 'd2', 'pending', 'need', 0, 7),
		        (3, 1, 1, '取消的', '需求', '', 'w', 'sha256:w', 'digest', 'pending', 'b', 1, 3, '[]', 'd3', 'cancelled', 'need', 0, 7)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	rows, _ := db.Query(`SELECT task_id FROM team_retro WHERE state='skipped' ORDER BY task_id`)
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("skipped %v", ids)
	}
}
