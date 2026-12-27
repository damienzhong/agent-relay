package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migrations 0053 and 0054: the executor and tool columns take custom,
// rows stay, other values are still refused, and tasks and runs get the
// custom model's columns.
func TestMigration0053AcceptsCustom(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 50); err != nil {
		t.Fatal(err)
	}
	seedTask(t, db, 1)
	if _, err := db.Exec(`UPDATE task SET executor='custom' WHERE number=1`); err == nil {
		t.Fatal("custom accepted before 0053")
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
	for _, q := range []string{
		`UPDATE task SET executor='custom', model_ref='cm-0123456789ab' WHERE number=1`,
		`UPDATE workspace SET executor='custom'`,
		`UPDATE executor_profile SET executor='custom'`,
		`UPDATE run SET input_tokens=12, output_tokens=3`,
	} {
		if _, err := db2.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db2.Exec(`UPDATE task SET executor='gemini' WHERE number=1`); err == nil {
		t.Fatal("an unknown executor was accepted")
	}
	var ref string
	if err := db2.QueryRow(`SELECT model_ref FROM task WHERE number=1`).Scan(&ref); err != nil || ref != "cm-0123456789ab" {
		t.Fatalf("model_ref %q %v", ref, err)
	}
	var member string
	db2.QueryRow(`SELECT sql FROM sqlite_schema WHERE name='team_member'`).Scan(&member)
	// 0043 lets every tool but Kiro set an effort without a model.
	if !contains(member, "CHECK(effort = '' OR tool <> 'kiro' OR model <> '')") || !contains(member, "tool IN ('kiro','codex','claude','custom')") {
		t.Errorf("team_member effort check:\n%s", member)
	}
	for _, name := range []string{"session_import", "team_member", "team_run"} {
		var sqlText string
		db2.QueryRow(`SELECT sql FROM sqlite_schema WHERE name=?`, name).Scan(&sqlText)
		if !contains(sqlText, "'custom'") {
			t.Errorf("%s does not take custom:\n%s", name, sqlText)
		}
	}
	var ok string
	if err := db2.QueryRow(`PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity %s %v", ok, err)
	}
}
