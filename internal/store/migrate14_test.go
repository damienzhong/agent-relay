package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migration 0014 keeps the tasks of P2.2 as they were (an imported note,
// AgentRelay dispatching it), lets artifacts be materials and evidence,
// and leaves a database that passes the integrity check.
func TestMigration0014KeepsTeamTasks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 13); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project, handoff) VALUES (1, '团队', '/p', '/h')`,
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, created_at, updated_at)
		 VALUES (1, 1, 1, '旧任务', 'PR #1', 'v.md', 'x', 'v', 'digest', 'pending', 'b', 1, 1, '[]', 'd1', 'pending', 0, 0)`,
		`INSERT INTO team_artifact (task_id, kind, path, sha256, size, origin, at) VALUES (1, 'report', 'r.md', 's', 1, 'executed', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO team_artifact (task_id, kind, path, sha256, size, origin, at) VALUES (1, 'material', 'm.png', 'm', 1, 'manual', 0)`); err == nil {
		t.Fatal("material accepted before 0014")
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var kind, mode, goal string
	var visible bool
	if err := db2.QueryRow(`SELECT t.source_kind, t.mode, t.goal, a.ide_visible FROM team_task t JOIN ai_team a ON a.id=t.team_id WHERE t.id=1`).Scan(&kind, &mode, &goal, &visible); err != nil ||
		kind != "note" || mode != "auto" || goal != "" || visible {
		t.Fatalf("old task %q %q %q %v %v", kind, mode, goal, visible, err)
	}
	for _, q := range []string{
		`INSERT INTO team_artifact (task_id, kind, path, sha256, size, origin, at) VALUES (1, 'material', 'm.png', 'm', 1, 'manual', 0)`,
		`INSERT INTO team_artifact (task_id, kind, path, sha256, size, origin, at) VALUES (1, 'evidence', 'e.png', 'e', 1, 'manual', 0)`,
		`INSERT INTO team_evidence (task_id, item, result, record, at) VALUES (1, 'Excel', 'measured', '看过', 0)`,
	} {
		if _, err := db2.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO team_artifact (task_id, kind, path, sha256, size, origin, at) VALUES (1, 'other', 'o', 'o', 1, 'manual', 0)`,
		`INSERT INTO team_evidence (task_id, item, result, record, at) VALUES (1, 'Excel', 'simulated', '看过', 0)`,
		`UPDATE team_task SET mode='later' WHERE id=1`,
		`UPDATE team_task SET source_kind='pr' WHERE id=1`,
	} {
		if _, err := db2.Exec(q); err == nil {
			t.Fatalf("%s accepted", q)
		}
	}
	var ok string
	if err := db2.QueryRow(`PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity %s %v", ok, err)
	}
}
