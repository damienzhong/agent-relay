package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migration 0031 moves the facts and rules a team kept when it was made
// (team_rule) into the memories, as confirmed by the owner, once each.
func TestMigration0031MovesTeamRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 30); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project, handoff) VALUES (1, '团队', '/p', '/h')`,
		`INSERT INTO team_rule (team_id, kind, text, source, pos, created_at) VALUES (1, 'fact', '技术：Go', '', 0, 5), (1, 'rule', '必须先跑测试', 'AGENTS.md', 1, 5), (1, 'rule', '必须先跑测试 ', '.kiro/steering/a.md', 2, 5)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT kind, text, origin, state, source FROM memory ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var k, text, o, s, src string
		rows.Scan(&k, &text, &o, &s, &src)
		got = append(got, k+"|"+text+"|"+o+"|"+s+"|"+src)
	}
	if len(got) != 2 || got[0] != "fact|技术：Go|confirmed|active|建团队时读项目" || got[1] != "rule|必须先跑测试|confirmed|active|AGENTS.md" {
		t.Fatalf("memories %q", got)
	}
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='team_rule'`).Scan(&n)
	if n != 0 {
		t.Fatal("team_rule kept")
	}
}
