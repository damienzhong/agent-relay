package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 0043：Claude Code 和 Codex 的成员能设模型和强度，Kiro 仍要先指定模型；原来的成员不变。
func TestMigrationMemberModel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	version := 0
	for i, n := range Migrations() {
		if filepath.Base(n) == "0043_member_model.sql" {
			version = i + 1
		}
	}
	if version == 0 {
		t.Fatalf("migrations %v", Migrations())
	}
	if err := migrate(ctx, db, version-1); err != nil {
		t.Fatal(err)
	}
	add := func(id int, tool, model, effort string) error {
		_, err := db.Exec(`INSERT INTO team_member (id, module_id, name, role, deliverable, prompt, tool, model, effort, per_task, daily)
			VALUES (?, 1, ?, 'dev', 'd', 'p', ?, ?, ?, 0, 0)`, id, "m"+string(rune('a'+id)), tool, model, effort)
		return err
	}
	for _, q := range []string{`INSERT INTO ai_team (id, name, project) VALUES (1, 'a', '/a')`, `INSERT INTO team_module (id, team_id, name) VALUES (1, 1, 'm')`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := add(1, "claude", "opus", ""); err != nil {
		t.Fatal(err)
	}
	if add(2, "claude", "opus", "high") == nil || add(2, "codex", "gpt", "") == nil {
		t.Fatal("the old limits are not there: the migration has nothing to change")
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var model string
	if err := db.QueryRow("SELECT model FROM team_member WHERE id=1").Scan(&model); err != nil || model != "opus" {
		t.Fatalf("member 1: %q %v", model, err)
	}
	for i, c := range []struct {
		tool, model, effort string
		ok                  bool
	}{
		{"claude", "opus", "max", true}, {"claude", "", "high", true}, {"codex", "gpt-6.3-astra", "ultra", true}, {"codex", "", "high", true},
		{"kiro", "claude-opus-5-6", "high", true}, {"kiro", "", "high", false}, {"other", "", "", false},
	} {
		if err := add(10+i, c.tool, c.model, c.effort); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
