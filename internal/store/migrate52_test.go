package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// 0052：能招「运维&支持」（ops）成员；原来的成员不变，别的角色仍然不收。
func TestMigration0052OpsRole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 51); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO ai_team (id, name, project) VALUES (1, 'a', '/a')`)
	mustExec(t, db, `INSERT INTO team_module (id, team_id, name) VALUES (1, 1, 'm')`)
	member := `INSERT INTO team_member (id, module_id, name, role, deliverable, prompt, tool, per_task, daily) VALUES (?, 1, ?, ?, 'd', 'p', 'kiro', 0, 0)`
	mustExec(t, db, member, 1, "r", "research")
	if _, err := db.Exec(member, 2, "o", "ops"); err == nil || !strings.Contains(err.Error(), "CHECK") {
		t.Fatalf("ops before 0052: %v", err)
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, member, 2, "o", "ops")
	var role string
	if err := db.QueryRow("SELECT role FROM team_member WHERE id=1").Scan(&role); err != nil || role != "research" {
		t.Fatalf("old member: %q %v", role, err)
	}
	if _, err := db.Exec(member, 3, "x", "butler"); err == nil || !strings.Contains(err.Error(), "CHECK") {
		t.Fatalf("took an unknown role: %v", err)
	}
}
