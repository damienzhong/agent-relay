package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migration 0018 keeps the tasks before it as they were, counts the
// result cards of the needs already in their test loop as posted (an
// upgrade never posts an assessment card again, 约定 12) and adds the
// release tables: one release at a time per team and environment, each
// step recorded once per attempt.
func TestMigration0018KeepsNeeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 17); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project, handoff) VALUES (1, '团队', '/p', '/h')`,
		// A need in its test loop (its latest step is a recheck), one still
		// in development, and an acceptance task (not a need).
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, source_kind, created_at, updated_at)
		 VALUES (1, 1, 1, '需求', '需求', '', 'y', 'sha256:y', 'digest', 'pending', 'b', 1, 3, '[]', 'd1', 'pending', 'need', 0, 7)`,
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, source_kind, created_at, updated_at)
		 VALUES (2, 1, 1, '研发中', '需求', '', 'z', 'sha256:z', 'digest', 'pending', 'b', 1, 3, '[]', 'd2', 'running', 'need', 0, 0)`,
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, source_kind, created_at, updated_at)
		 VALUES (3, 1, 1, '送验', '送验单', 'a.md', 'w', 'sha256:w', 'digest', 'pending', 'b', 1, 1, '[]', 'd3', 'pending', 'note', 0, 0)`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (1, 1, 'acceptance', 1, '{}', 1, 'product-r1@x', 'reported')`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (2, 1, 'fix', 1, '{}', 1, 'fix:1@x', 'reported')`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (3, 1, 'recheck', 1, '{}', 1, 'recheck:2@y', 'reported')`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (4, 2, 'develop', 1, '{}', 1, 'design-r1@x', 'waiting_report')`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (5, 3, 'acceptance', 1, '{}', 1, 'sha256:w', 'reported')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := migrate(ctx, db, 18); err != nil {
		t.Fatal(err)
	}
	var state string
	var updated int64
	if err := db.QueryRow(`SELECT state, updated_at FROM team_task WHERE id=1`).Scan(&state, &updated); err != nil || state != "pending" || updated != 7 {
		t.Fatalf("old task %q %d %v", state, updated, err)
	}
	var cards, sent, step int64
	db.QueryRow(`SELECT COUNT(*), MIN(sent), MAX(step_id) FROM team_card`).Scan(&cards, &sent, &step)
	if cards != 1 || sent != 1 || step != 3 {
		t.Fatalf("cards %d sent %d step %d: only the need's latest check step counts as posted", cards, sent, step)
	}
	for _, q := range []string{
		`INSERT INTO team_release_config (team_id, program, sha256, size, mode, envs, updated_at) VALUES (1, '/p/release', 'abc', 1, 493, '[]', 0)`,
		`INSERT INTO team_release (id, team_id, task_id, kind, code, env, production, digest, program_sha, expires_at, state, held, created_at, updated_at) VALUES (1, 1, 1, 'release', 'R-1-1', '生产', 1, 'd', 'abc', 1, 'running', 1, 0, 0)`,
		`INSERT INTO team_release (id, team_id, task_id, kind, code, env, production, digest, program_sha, expires_at, state, held, created_at, updated_at) VALUES (2, 1, 1, 'release', 'R-1-2', '预发', 0, 'e', 'abc', 1, 'running', 1, 0, 0)`,
		`INSERT INTO team_release_step (release_id, action, attempt, request, state, started_at) VALUES (1, 'merge', 1, 'R-1-1-M', 'sending', 0)`,
		`INSERT INTO team_release_card (release_id, kind, at) VALUES (1, 'notice', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, q := range []string{
		// A second release running on the same team and environment.
		`INSERT INTO team_release (id, team_id, task_id, kind, code, env, production, digest, program_sha, expires_at, state, held, created_at, updated_at) VALUES (3, 1, 1, 'release', 'R-1-3', '生产', 1, 'f', 'abc', 1, 'approved', 1, 0, 0)`,
		`INSERT INTO team_release_step (release_id, action, attempt, request, state, started_at) VALUES (1, 'merge', 1, 'R-1-1-M', 'done', 0)`,
		`INSERT INTO team_release_card (release_id, kind, at) VALUES (1, 'notice', 0)`,
	} {
		if _, err := db.Exec(q); err == nil {
			t.Fatalf("accepted %s", q)
		}
	}
}
