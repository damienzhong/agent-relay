package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migration 0017 keeps the tasks before it as they were (nothing is woken
// or upgraded), adds the problems, the stops and the card records, and
// lets a need have fix and recheck steps.
func TestMigration0017KeepsNeeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 16); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project, handoff) VALUES (1, '团队', '/p', '/h')`,
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, source_kind, created_at, updated_at)
		 VALUES (1, 1, 1, '需求', '需求', '', 'y', 'sha256:y', 'digest', 'pending', 'b', 1, 3, '[]', 'd1', 'ready', 'need', 0, 0)`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (1, 1, 'acceptance', 1, '{}', 1, 'product-r1@x', 'waiting_start')`,
		`INSERT INTO team_attempt (step_id, n, mode, state, created_at) VALUES (1, 1, 'auto', 'prepared', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO team_step (task_id, kind, member_id, member, round, input_version, state) VALUES (1, 'fix', 1, '{}', 1, 'fix:1@x', 'waiting_start')`); err == nil {
		t.Fatal("fix step accepted before 0017")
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
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (2, 1, 'fix', 1, '{}', 1, 'fix:1@x', 'waiting_start')`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (3, 1, 'recheck', 1, '{}', 1, 'recheck:2@y', 'waiting_start')`,
		`INSERT INTO team_issue (task_id, step_id, code, title, kind, at) VALUES (1, 1, 'Q1', '问题', 'fix', 0)`,
		`INSERT INTO team_stop (task_id, step_id, code, text, at) VALUES (1, 1, 'limit', '上限', 0)`,
		`INSERT INTO team_card (task_id, step_id, kind, at) VALUES (1, 1, 'assess', 0)`,
		`INSERT INTO team_decision (task_id, step_id, kind, channel, request, report_sha, at) VALUES (1, 3, 'handoff', 'console', 'req-h', '', 0)`,
	} {
		if _, err := db2.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO team_issue (task_id, step_id, code, title, kind, at) VALUES (1, 1, 'Q1', '同一编号', 'fix', 0)`, // one per step and code
		`INSERT INTO team_issue (task_id, step_id, code, title, kind, at) VALUES (1, 1, 'Q9', '类型', 'release', 0)`,
		`INSERT INTO team_stop (task_id, step_id, code, text, at) VALUES (1, 1, 'same', '第二次', 0)`, // one per step
		`INSERT INTO team_card (task_id, step_id, kind, at) VALUES (1, 1, 'assess', 0)`,
		`INSERT INTO team_decision (task_id, step_id, kind, channel, request, report_sha, at) VALUES (1, 2, 'release', 'console', 'req-r', '', 0)`,
	} {
		if _, err := db2.Exec(q); err == nil {
			t.Fatalf("accepted %s", q)
		}
	}
}
