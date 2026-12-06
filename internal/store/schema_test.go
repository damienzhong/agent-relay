package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func openTemp(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

func mustExec(t *testing.T, db *sql.DB, query string, args ...any) sql.Result {
	t.Helper()
	res, err := db.Exec(query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return res
}

func expectConstraint(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "constraint") {
		t.Fatalf("%s: want constraint error, got %v", what, err)
	}
}

// seedTask inserts a binding, a task and an active round with a pending run.
func seedTask(t *testing.T, db *sql.DB, n int) (taskID, roundID, runID int64) {
	t.Helper()
	mustExec(t, db, `INSERT OR IGNORE INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, created_at)
		VALUES (1, 'lark', 'larksuite', 'cli_x', 'kc', 'ou_x', 0)`)
	res := mustExec(t, db, `INSERT INTO task (number, channel, binding_id, binding_version, executor, executor_config_version, branch, last_activity_at, created_at)
		VALUES (?, 'lark', 1, 1, 'kiro', 1, ?, 0, 0)`, n, fmt.Sprintf("ar/%d", n))
	taskID, _ = res.LastInsertId()
	res = mustExec(t, db, `INSERT INTO round (task_id, kind, state, created_at) VALUES (?, 'initial', 'running', 0)`, taskID)
	roundID, _ = res.LastInsertId()
	res = mustExec(t, db, `INSERT INTO run (round_id, task_id, kind, state, created_at) VALUES (?, ?, 'start', 'running', 0)`, roundID, taskID)
	runID, _ = res.LastInsertId()
	return
}

func TestMigrateCreatesAllTablesAndIsIdempotent(t *testing.T) {
	db, path := openTemp(t)
	want := []string{"setup_profile", "executor_profile", "workspace", "binding", "inbound_event",
		"task_counter", "task", "round", "run", "approval", "card", "audit_event", "intake_state", "control_action"}
	for _, name := range want {
		var got string
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&got); err != nil {
			t.Fatalf("table %s: %v", name, err)
		}
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatalf("user_version=%d err=%v", version, err)
	}
	if err := Migrate(context.Background(), db); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	db.Close()
	db2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer db2.Close()
	var counters, intake int
	db2.QueryRow("SELECT COUNT(*) FROM task_counter").Scan(&counters)
	db2.QueryRow("SELECT COUNT(*) FROM intake_state").Scan(&intake)
	if counters != 1 || intake != 1 {
		t.Fatalf("seed rows duplicated: task_counter=%d intake_state=%d", counters, intake)
	}
}

// Guard: at most one pending or running run per task.
func TestRunPartialUniqueIndex(t *testing.T) {
	db, _ := openTemp(t)
	taskID, roundID, runID := seedTask(t, db, 1)
	_, err := db.Exec(`INSERT INTO run (round_id, task_id, kind, state, created_at) VALUES (?, ?, 'resume', 'pending', 0)`, roundID, taskID)
	expectConstraint(t, err, "second pending run beside running run")
	mustExec(t, db, `UPDATE run SET state='succeeded' WHERE id=?`, runID)
	mustExec(t, db, `INSERT INTO run (round_id, task_id, kind, state, created_at) VALUES (?, ?, 'resume', 'pending', 0)`, roundID, taskID)
}

// Guard: at most one active round per task.
func TestRoundPartialUniqueIndex(t *testing.T) {
	db, _ := openTemp(t)
	taskID, roundID, _ := seedTask(t, db, 1)
	for _, state := range []string{"accepted", "running", "waiting_approval"} {
		_, err := db.Exec(`INSERT INTO round (task_id, kind, state, created_at) VALUES (?, 'follow_up', ?, 0)`, taskID, state)
		expectConstraint(t, err, "second active round "+state)
	}
	mustExec(t, db, `UPDATE round SET state='done' WHERE id=?`, roundID)
	mustExec(t, db, `INSERT INTO round (task_id, kind, state, created_at) VALUES (?, 'follow_up', 'accepted', 0)`, taskID)
}

func TestUniqueColumns(t *testing.T) {
	db, _ := openTemp(t)
	taskID, roundID, runID := seedTask(t, db, 1)

	_, err := db.Exec(`INSERT INTO task (number, channel, binding_id, binding_version, executor, executor_config_version, branch, last_activity_at, created_at)
		VALUES (1, 'lark', 1, 1, 'kiro', 1, 'ar/other', 0, 0)`)
	expectConstraint(t, err, "duplicate task.number")
	_, err = db.Exec(`INSERT INTO task (number, channel, binding_id, binding_version, executor, executor_config_version, branch, last_activity_at, created_at)
		VALUES (2, 'lark', 1, 1, 'kiro', 1, 'ar/1', 0, 0)`)
	expectConstraint(t, err, "duplicate task.branch")

	mustExec(t, db, `INSERT INTO inbound_event (dedup_key, kind, result, received_at) VALUES ('lark:app:m1', 'message', 'created', 0)`)
	_, err = db.Exec(`INSERT INTO inbound_event (dedup_key, kind, result, received_at) VALUES ('lark:app:m1', 'message', 'created', 0)`)
	expectConstraint(t, err, "duplicate inbound_event.dedup_key")

	mustExec(t, db, `INSERT INTO card (channel, kind, platform_id, chat_id, updated_at) VALUES ('lark', 'task', 'om_1', 'oc', 0)`)
	mustExec(t, db, `INSERT INTO card (channel, kind, chat_id, updated_at) VALUES ('lark', 'task', 'oc', 0)`)
	mustExec(t, db, `INSERT INTO card (channel, kind, chat_id, updated_at) VALUES ('lark', 'task', 'oc', 0)`) // unsent cards: NULL ok
	_, err = db.Exec(`INSERT INTO card (channel, kind, platform_id, chat_id, updated_at) VALUES ('lark', 'task', 'om_1', 'oc', 0)`)
	expectConstraint(t, err, "duplicate card.platform_id")

	res := mustExec(t, db, `INSERT INTO approval (task_id, round_id, run_id, fingerprint, state, expires_at, created_at)
		VALUES (?, ?, ?, 'fp', 'approved', 0, 0)`, taskID, roundID, runID)
	approvalID, _ := res.LastInsertId()
	mustExec(t, db, `UPDATE run SET state='paused_for_approval' WHERE id=?`, runID)
	mustExec(t, db, `INSERT INTO run (round_id, task_id, kind, approval_id, state, created_at) VALUES (?, ?, 'approval_continue', ?, 'succeeded', 0)`, roundID, taskID, approvalID)
	_, err = db.Exec(`INSERT INTO run (round_id, task_id, kind, approval_id, state, created_at) VALUES (?, ?, 'approval_continue', ?, 'pending', 0)`, roundID, taskID, approvalID)
	expectConstraint(t, err, "duplicate run.approval_id")
}

// Guard for _txlock=immediate: concurrent read-then-write transactions must
// queue on busy_timeout instead of failing with "database is locked".
func TestConcurrentReadThenWriteTransactions(t *testing.T) {
	db, _ := openTemp(t)
	const n = 50
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tx, err := db.Begin()
			if err != nil {
				errs <- err
				return
			}
			defer tx.Rollback()
			var next int
			if err := tx.QueryRow("SELECT next_number FROM task_counter WHERE id=1").Scan(&next); err != nil {
				errs <- err
				return
			}
			if _, err := tx.Exec("UPDATE task_counter SET next_number=? WHERE id=1", next+1); err != nil {
				errs <- err
				return
			}
			errs <- tx.Commit()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var next int
	db.QueryRow("SELECT next_number FROM task_counter").Scan(&next)
	if next != n+1 {
		t.Fatalf("next_number=%d, want %d (lost update)", next, n+1)
	}
}
