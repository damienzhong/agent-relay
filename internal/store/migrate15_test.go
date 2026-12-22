package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migration 0015 keeps the tasks before it as they were (nothing is woken
// or upgraded), lets a task be a need with design and develop steps, and
// keeps one decision per design version.
func TestMigration0015KeepsTeamTasks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 14); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project, handoff) VALUES (1, '团队', '/p', '/h')`,
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, source_kind, created_at, updated_at)
		 VALUES (1, 1, 1, '旧任务', '本地提交', '', 'x', 'v', 'commit', 'local', 'b', 1, 2, '[]', 'd1', 'ready', 'commit', 0, 0)`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (1, 1, 'acceptance', 1, '{}', 1, 'v', 'waiting_start')`,
		`INSERT INTO team_attempt (step_id, n, mode, state, created_at) VALUES (1, 1, 'auto', 'prepared', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO team_step (task_id, kind, member_id, member, round, input_version, state) VALUES (1, 'design', 1, '{}', 1, 'design-v1', 'waiting_start')`); err == nil {
		t.Fatal("design step accepted before 0015")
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
	var state, mode, astate string
	if err := db2.QueryRow(`SELECT t.state, a.mode, a.state FROM team_task t JOIN team_step s ON s.task_id=t.id JOIN team_attempt a ON a.step_id=s.id WHERE t.id=1`).Scan(&state, &mode, &astate); err != nil ||
		state != "ready" || mode != "auto" || astate != "prepared" {
		t.Fatalf("old task %q %q %q %v", state, mode, astate, err)
	}
	for _, q := range []string{
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, source_kind, created_at, updated_at)
		 VALUES (2, 1, 1, '需求', '需求', '', 'y', 'sha256:y', 'digest', 'pending', 'b', 1, 3, '[]', 'd2', 'review', 'need', 0, 0)`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (2, 2, 'design', 1, '{}', 1, 'design-v1', 'reported')`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (3, 2, 'develop', 2, '{}', 1, 'design-v1', 'waiting_start')`,
		`INSERT INTO team_artifact (task_id, kind, path, sha256, size, origin, at) VALUES (2, 'design', '01.png', 'd', 1, 'executed', 0)`,
		`INSERT INTO team_decision (task_id, step_id, kind, channel, request, report_sha, at) VALUES (2, 2, 'approve', 'console', 'req-1', 's', 0)`,
		// Screens per version and path: the same content twice is two rows.
		`INSERT INTO team_screen (task_id, step_id, attempt_id, path, sha256, at) VALUES (2, 2, 1, 'v1/01.png', 'd', 0)`,
		`INSERT INTO team_screen (task_id, step_id, attempt_id, path, sha256, at) VALUES (2, 2, 1, 'v1/03.png', 'd', 0)`,
	} {
		if _, err := db2.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db2.Exec(`INSERT INTO team_decision (task_id, step_id, kind, channel, request, report_sha, at) VALUES (2, 2, 'approve', 'lark', 'req-2', 's', 0)`); err == nil {
		t.Fatal("a second decision on the same design version")
	}
	if _, err := db2.Exec(`INSERT INTO team_screen (task_id, step_id, attempt_id, path, sha256, at) VALUES (2, 2, 1, 'v1/01.png', 'e', 0)`); err == nil {
		t.Fatal("a second record of the same screen of a version")
	}
	var ok string
	if err := db2.QueryRow("PRAGMA integrity_check").Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity %q %v", ok, err)
	}
}
