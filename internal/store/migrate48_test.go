package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// 0048：能招「调研」成员、交「调研整理」的活；原来的成员和活不变，member_models 记空。
func TestMigration0048Research(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 47); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO ai_team (id, name, project) VALUES (1, 'a', '/a')`)
	mustExec(t, db, `INSERT INTO team_module (id, team_id, name) VALUES (1, 1, 'm')`)
	member := `INSERT INTO team_member (id, module_id, name, role, deliverable, prompt, tool, per_task, daily) VALUES (?, 1, ?, ?, 'd', 'p', 'kiro', 0, 0)`
	task := `INSERT INTO team_task (team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, need_flow, created_at, updated_at)
	 VALUES (1, 1, 't', 's', '', '', 'v', 'digest', 'pending', 'b', 1, 3, '[]', ?, 'closed', ?, 1, 1)`
	mustExec(t, db, member, 1, "dev", "dev")
	mustExec(t, db, task, "d1", "solo")
	if _, err := db.Exec(member, 2, "r", "research"); err == nil || !strings.Contains(err.Error(), "CHECK") {
		t.Fatalf("research before 0048: %v", err)
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, member, 2, "r", "research")
	mustExec(t, db, task, "d2", "research")
	var models, flow string
	if err := db.QueryRow("SELECT member_models, need_flow FROM team_task WHERE dedupe='d1'").Scan(&models, &flow); err != nil || models != "" || flow != "solo" {
		t.Fatalf("old task: %q %q %v", models, flow, err)
	}
	if _, err := db.Exec(member, 3, "x", "butler"); err == nil || !strings.Contains(err.Error(), "CHECK") {
		t.Fatalf("took an unknown role: %v", err)
	}
	if _, err := db.Exec(task, "d3", "answer"); err == nil || !strings.Contains(err.Error(), "CHECK") {
		t.Fatalf("took answer as a task flow: %v", err)
	}
	if _, err := db.Exec("UPDATE team_task SET need_guess='research' WHERE dedupe='d1'"); err == nil || !strings.Contains(err.Error(), "CHECK") {
		t.Fatalf("took research as a guess: %v", err)
	}
}
