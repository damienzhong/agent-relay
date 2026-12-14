package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migration 0009 lets the four executor columns hold claude: rows stay,
// other values are still refused, and the database passes the integrity
// check on a fresh connection.
func TestMigration0009AcceptsClaude(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 8); err != nil {
		t.Fatal(err)
	}
	seedTask(t, db, 1)
	if _, err := db.Exec(`UPDATE task SET executor='claude' WHERE number=1`); err == nil {
		t.Fatal("claude accepted before 0009")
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
		`UPDATE task SET executor='claude' WHERE number=1`,
		`UPDATE workspace SET executor='claude'`,
		`UPDATE executor_profile SET executor='claude'`,
	} {
		if _, err := db2.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := db2.Exec(`UPDATE task SET executor='gemini' WHERE number=1`); err == nil {
		t.Fatal("an unknown executor was accepted")
	}
	var n int
	if err := db2.QueryRow(`SELECT COUNT(*) FROM task WHERE executor='claude'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("tasks %d %v", n, err)
	}
	var ok string
	if err := db2.QueryRow(`PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("integrity %s %v", ok, err)
	}
	var sqlText string
	db2.QueryRow(`SELECT sql FROM sqlite_schema WHERE name='session_import'`).Scan(&sqlText)
	if !contains(sqlText, "'claude'") {
		t.Fatalf("session_import: %s", sqlText)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
