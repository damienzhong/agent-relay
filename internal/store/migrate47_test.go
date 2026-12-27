package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// 0047：升级前的审计记录没有哈希，清理锚点为空。
func TestMigration0047AuditChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 46); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO audit_event (at, event_type) VALUES (1, 'task_created')`)
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var prev, hash string
	if err := db.QueryRow("SELECT prev_hash, entry_hash FROM audit_event").Scan(&prev, &hash); err != nil || prev != "" || hash != "" {
		t.Fatalf("%q %q %v", prev, hash, err)
	}
	_, err = db.Exec(`INSERT INTO audit_anchor (id, last_id, hash, updated_at) VALUES (2, 1, 'x', 0)`)
	expectConstraint(t, err, "one anchor")
}
