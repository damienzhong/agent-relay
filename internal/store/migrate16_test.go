package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migration 0016 keeps the tasks and decisions before it as they were
// (nothing is woken or upgraded), adds the product versions, the marks and
// the resends, and lets a product version be sent back to design.
func TestMigration0016KeepsNeeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 15); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project, handoff) VALUES (1, '团队', '/p', '/h')`,
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, source_kind, created_at, updated_at)
		 VALUES (1, 1, 1, '需求', '需求', '', 'y', 'sha256:y', 'digest', 'pending', 'b', 1, 3, '[]', 'd1', 'pending', 'need', 0, 0)`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (1, 1, 'design', 1, '{}', 1, 'design-v1', 'reported')`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (2, 1, 'develop', 2, '{}', 1, 'design-v1@c', 'reported')`,
		`INSERT INTO team_attempt (step_id, n, mode, state, created_at) VALUES (2, 1, 'auto', 'reported', 0)`,
		`INSERT INTO team_decision (task_id, step_id, kind, channel, request, report_sha, at) VALUES (1, 1, 'approve', 'console', 'req-1', 's', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO team_decision (task_id, step_id, kind, channel, request, report_sha, at) VALUES (1, 2, 'redesign', 'console', 'req-2', 's', 0)`); err == nil {
		t.Fatal("redesign accepted before 0016")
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
	var state, astate, kind string
	if err := db2.QueryRow(`SELECT t.state, a.state, d.kind FROM team_task t JOIN team_step s ON s.task_id=t.id AND s.id=2 JOIN team_attempt a ON a.step_id=s.id JOIN team_decision d ON d.step_id=1 WHERE t.id=1`).Scan(&state, &astate, &kind); err != nil ||
		state != "pending" || astate != "reported" || kind != "approve" {
		t.Fatalf("old need %q %q %q %v", state, astate, kind, err)
	}
	for _, q := range []string{
		`INSERT INTO team_decision (task_id, step_id, kind, channel, request, report_sha, at) VALUES (1, 2, 'redesign', 'console', 'req-2', 's', 0)`,
		`INSERT INTO team_product (task_id, step_id, n, digest, copy, design, at) VALUES (1, 2, 1, 'sha256:x', 'c', 1, 0)`,
		`INSERT INTO team_mark (task_id, step_id, digest, path, sha256, shapes, text, request, at) VALUES (1, 2, 'sha256:x', 'a.png', 's', '[]', '改这里', 'm-1', 0)`,
		`INSERT INTO team_resend (task_id, step_id, path, sha256, request, state, at) VALUES (1, 2, 'a.png', 's', 'r-1', 'sent', 0)`,
	} {
		if _, err := db2.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO team_product (task_id, step_id, n, digest, copy, design, at) VALUES (1, 2, 2, 'sha256:y', 'c', 1, 0)`,           // one per version
		`INSERT INTO team_resend (task_id, step_id, path, sha256, request, state, at) VALUES (1, 2, 'a.png', 's', 'r-2', 'sent', 0)`, // once per file
		`INSERT INTO team_decision (task_id, step_id, kind, channel, request, report_sha, at) VALUES (1, 2, 'merge', 'console', 'req-3', 's', 0)`,
	} {
		if _, err := db2.Exec(q); err == nil {
			t.Fatalf("accepted %s", q)
		}
	}
}
