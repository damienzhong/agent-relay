package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migration 0006 adds approval.via: rows, their references and the
// one-pending index are untouched.
func TestMigration0006KeepsApprovals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if err := migrate(ctx, db, 5); err != nil {
		t.Fatal(err)
	}
	taskID, roundID, runID := seedTask(t, db, 1)
	mustExec(t, db, `INSERT INTO approval (id, task_id, round_id, run_id, rule_id, summary, state, decided_at, source, expires_at, created_at)
		VALUES (7, ?, ?, ?, 'ask.push', 'git push', 'approved', 2, 'button', 9, 1)`, taskID, roundID, runID)
	mustExec(t, db, `INSERT INTO approval (id, task_id, round_id, run_id, rule_id, summary, state, expires_at, created_at)
		VALUES (8, ?, ?, ?, 'ask.dependency', 'npm install', 'pending', 9, 1)`, taskID, roundID, runID)
	mustExec(t, db, `UPDATE round SET grant_approval_id=7 WHERE id=?`, roundID)
	mustExec(t, db, `INSERT INTO proxy_action (task_id, round_id, approval_id, kind, remote, branch, state, started_at)
		VALUES (?, ?, 7, 'push', 'origin', 'feat', 'succeeded', 3)`, taskID, roundID)
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM approval`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("approvals after 0006: %d %v", n, err)
	}
	var src, state string
	if err := db.QueryRow(`SELECT source, state FROM approval WHERE id=7`).Scan(&src, &state); err != nil || src != "button" || state != "approved" {
		t.Fatalf("approval 7: %s %s %v", src, state, err)
	}
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Fatal("foreign key violations after 0006")
	}
	rows.Close()
	var grant int64
	if err := db.QueryRow(`SELECT r.grant_approval_id FROM round r JOIN approval a ON a.id = r.grant_approval_id WHERE r.id=?`, roundID).Scan(&grant); err != nil || grant != 7 {
		t.Fatalf("round grant after 0006: %d %v", grant, err)
	}
	// The one-pending index is back.
	_, err = db.Exec(`INSERT INTO approval (task_id, round_id, run_id, state, expires_at, created_at) VALUES (?, ?, ?, 'pending', 9, 1)`, taskID, roundID, runID)
	expectConstraint(t, err, "second pending approval")
	// The new column.
	mustExec(t, db, `UPDATE approval SET state='approved', decided_at=5, source='button', via='console' WHERE id=8`)
	mustExec(t, db, `INSERT INTO approval (task_id, round_id, run_id, rule_id, state, decided_at, source, via, proxied, expires_at, created_at)
		VALUES (?, ?, ?, 'ask.push', 'approved', 6, 'button', 'owner_rule', 1, 9, 6)`, taskID, roundID, runID)
	_, err = db.Exec(`UPDATE approval SET via='phone' WHERE id=8`)
	expectConstraint(t, err, "unknown via")
	// Deleting a referenced approval is still refused.
	_, err = db.Exec(`DELETE FROM approval WHERE id=7`)
	if err == nil {
		t.Fatal("deleting a referenced approval succeeded: foreign keys lost")
	}
}

func TestOwnerPermissionTable(t *testing.T) {
	db, _ := openTemp(t)
	seedWorkspace(t, db)
	mustExec(t, db, `INSERT INTO workspace_root (id, workspace_id, ordinal, real_path, kind, default_branch, added_at)
		VALUES (3, 1, 0, '/synthetic/repo', 'git', 'main', 0)`)
	mustExec(t, db, `INSERT INTO owner_permission (root_id, perm_key, allowed, updated_at) VALUES (3, 'push', 1, 0)`)
	_, err := db.Exec(`INSERT INTO owner_permission (root_id, perm_key, allowed, updated_at) VALUES (3, 'deploy', 1, 0)`)
	expectConstraint(t, err, "unknown permission")
	_, err = db.Exec(`INSERT INTO owner_permission (root_id, perm_key, allowed, updated_at) VALUES (99, 'push', 1, 0)`)
	if err == nil {
		t.Fatal("a permission for a missing folder was accepted")
	}
}
