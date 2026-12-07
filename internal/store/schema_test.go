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

func lastID(t *testing.T, res sql.Result) int64 {
	t.Helper()
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func expectConstraint(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "constraint") {
		t.Fatalf("%s: want constraint error, got %v", what, err)
	}
}

// seedWorkspace inserts a binding and a git workspace once.
func seedWorkspace(t *testing.T, db *sql.DB) {
	t.Helper()
	mustExec(t, db, `INSERT OR IGNORE INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, created_at)
		VALUES (1, 'lark', 'larksuite', 'cli_x', 'kc', 'ou_x', 0)`)
	mustExec(t, db, `INSERT OR IGNORE INTO workspace (id, name, real_path, detected_kind, kind, default_branch, copy_root, added_at)
		VALUES (1, 'repo', '/synthetic/repo', 'git', 'git', 'main', '/synthetic/data', 0)`)
}

// seedTask inserts a task with a running round and a running run.
func seedTask(t *testing.T, db *sql.DB, n int) (taskID, roundID, runID int64) {
	t.Helper()
	seedWorkspace(t, db)
	taskID = lastID(t, mustExec(t, db, `INSERT INTO task (number, channel, binding_id, binding_version, executor,
		executor_config_version, workspace_id, source, branch, last_activity_at, created_at)
		VALUES (?, 'lark', 1, 1, 'kiro', 1, 1, 'message', ?, 0, 0)`, n, fmt.Sprintf("ar/%d/task", n)))
	roundID = lastID(t, mustExec(t, db, `INSERT INTO round (task_id, kind, state, created_at) VALUES (?, 'initial', 'running', 0)`, taskID))
	runID = lastID(t, mustExec(t, db, `INSERT INTO run (round_id, task_id, kind, state, created_at) VALUES (?, ?, 'start', 'running', 0)`, roundID, taskID))
	return
}

func TestMigrateCreatesAllTablesAndIsIdempotent(t *testing.T) {
	db, path := openTemp(t)
	want := []string{"setup_profile", "executor_profile", "workspace", "binding", "chat_state", "inbound_event",
		"task_counter", "task", "round", "run", "approval", "proxy_action", "put_back", "put_back_file", "attachment",
		"session_import", "ide_notice", "intake_state", "ops_state", "card", "audit_event", "dingtalk_card"}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
	}
	rows.Close()
	for _, name := range want {
		if !got[name] {
			t.Errorf("table %s missing", name)
		}
		delete(got, name)
	}
	if len(got) != 0 {
		t.Errorf("unexpected tables %v (control_action is gone)", got)
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 3 {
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
	for _, table := range []string{"task_counter", "intake_state", "ops_state"} {
		var n int
		if err := db2.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%s rows=%d err=%v", table, n, err)
		}
	}
}

// Guard: at most one pending or running run per task.
func TestRunPartialUniqueIndex(t *testing.T) {
	db, _ := openTemp(t)
	taskID, roundID, runID := seedTask(t, db, 1)
	_, err := db.Exec(`INSERT INTO run (round_id, task_id, kind, state, created_at) VALUES (?, ?, 'resume', 'pending', 0)`, roundID, taskID)
	expectConstraint(t, err, "second pending run beside running run")
	mustExec(t, db, `UPDATE run SET state='succeeded' WHERE id=?`, runID)
	mustExec(t, db, `INSERT INTO run (round_id, task_id, kind, state, created_at) VALUES (?, ?, 'replay', 'pending', 0)`, roundID, taskID)
}

// Guard: at most one active round per task; queued rounds do not count.
func TestRoundPartialUniqueIndex(t *testing.T) {
	db, _ := openTemp(t)
	taskID, roundID, _ := seedTask(t, db, 1)
	for _, state := range []string{"accepted", "running", "waiting_approval"} {
		_, err := db.Exec(`INSERT INTO round (task_id, kind, state, created_at) VALUES (?, 'follow_up', ?, 0)`, taskID, state)
		expectConstraint(t, err, "second active round "+state)
	}
	for i := 0; i < 3; i++ {
		mustExec(t, db, `INSERT INTO round (task_id, kind, state, created_at) VALUES (?, 'follow_up', 'queued', 0)`, taskID)
	}
	mustExec(t, db, `UPDATE round SET state='done' WHERE id=?`, roundID)
	mustExec(t, db, `UPDATE round SET state='accepted' WHERE id=(SELECT MIN(id) FROM round WHERE task_id=? AND state='queued')`, taskID)
	_, err := db.Exec(`UPDATE round SET state='accepted' WHERE id=(SELECT MIN(id) FROM round WHERE task_id=? AND state='queued')`, taskID)
	expectConstraint(t, err, "promoting a second queued round")
}

// Guard: at most one pending approval per round.
func TestApprovalOnePendingPerRound(t *testing.T) {
	db, _ := openTemp(t)
	taskID, roundID, runID := seedTask(t, db, 1)
	insert := `INSERT INTO approval (task_id, round_id, run_id, state, expires_at, created_at) VALUES (?, ?, ?, 'pending', 0, 0)`
	first := lastID(t, mustExec(t, db, insert, taskID, roundID, runID))
	_, err := db.Exec(insert, taskID, roundID, runID)
	expectConstraint(t, err, "second pending approval in one round")
	mustExec(t, db, `UPDATE approval SET state='declined', decided_at=1, source='button' WHERE id=?`, first)
	mustExec(t, db, insert, taskID, roundID, runID)
	_, err = db.Exec(`INSERT INTO approval (task_id, round_id, run_id, state, expires_at, created_at) VALUES (?, ?, ?, 'approved', 0, 0)`,
		taskID, roundID, runID)
	expectConstraint(t, err, "decided approval without decided_at and source")
}

// Guard: at most one put back in progress per task.
func TestPutBackOneLivePerTask(t *testing.T) {
	db, _ := openTemp(t)
	taskID, _, _ := seedTask(t, db, 1)
	insert := `INSERT INTO put_back (task_id, kind, source, state, decided_at) VALUES (?, 'put_back', 'button', ?, 0)`
	first := lastID(t, mustExec(t, db, insert, taskID, "writing"))
	for _, state := range []string{"writing", "waiting_choice"} {
		_, err := db.Exec(insert, taskID, state)
		expectConstraint(t, err, "second live put back "+state)
	}
	mustExec(t, db, insert, taskID, "done")
	mustExec(t, db, `UPDATE put_back SET state='rolled_back' WHERE id=?`, first)
	second := lastID(t, mustExec(t, db, insert, taskID, "waiting_choice"))
	_, err := db.Exec(`INSERT INTO put_back (task_id, kind, source, state, decided_at) VALUES (?, 'undo', 'reply', 'done', 0)`, taskID)
	expectConstraint(t, err, "undo without undo_of")
	mustExec(t, db, `INSERT INTO put_back_file (put_back_id, path, change, state) VALUES (?, 'a.txt', 'modified', 'conflict')`, second)
	_, err = db.Exec(`INSERT INTO put_back_file (put_back_id, path, change, state) VALUES (?, 'a.txt', 'modified', 'safe')`, second)
	expectConstraint(t, err, "duplicate put_back_file path")
}

// Guard: a live workspace path is unique; a removed one can be added again.
func TestWorkspaceLivePathUnique(t *testing.T) {
	db, _ := openTemp(t)
	insert := `INSERT INTO workspace (name, real_path, detected_kind, kind, default_branch, copy_root, added_at)
		VALUES ('notes', '/synthetic/notes', 'plain', 'plain', NULL, '/synthetic/data', 0)`
	first := lastID(t, mustExec(t, db, insert))
	_, err := db.Exec(insert)
	expectConstraint(t, err, "second live workspace on the same path")
	mustExec(t, db, `UPDATE workspace SET removed_at=1 WHERE id=?`, first)
	mustExec(t, db, insert)
	_, err = db.Exec(`INSERT INTO workspace (name, real_path, detected_kind, treat_as_plain, kind, default_branch, copy_root, added_at)
		VALUES ('x', '/synthetic/x', 'git', 1, 'git', 'main', '/d', 0)`)
	expectConstraint(t, err, "kind ignores treat_as_plain")
	_, err = db.Exec(`INSERT INTO workspace (name, real_path, detected_kind, kind, copy_root, added_at)
		VALUES ('y', '/synthetic/y', 'git', 'git', '/d', 0)`)
	expectConstraint(t, err, "git workspace without default branch")
	mustExec(t, db, `INSERT INTO workspace (name, real_path, detected_kind, treat_as_plain, kind, copy_root, added_at)
		VALUES ('z', '/synthetic/z', 'git', 1, 'plain', '/d', 0)`)
}

func TestSetupProfileLineState(t *testing.T) {
	db, _ := openTemp(t)
	seedWorkspace(t, db)
	mustExec(t, db, `INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, updated_at)
		VALUES (1, 'kiro', '/synthetic/kiro-cli', '3.8.2', '/synthetic/kiro-home', 0)`)
	insert := `INSERT INTO setup_profile (binding_id, executor_profile_id, effective, line_state, pause_reason, paused_at, updated_at)
		VALUES (1, 1, ?, ?, ?, ?, 0)`
	line := lastID(t, mustExec(t, db, insert, 1, "active", nil, nil))
	_, err := db.Exec(insert, 1, "active", nil, nil)
	expectConstraint(t, err, "second effective profile for one binding")
	mustExec(t, db, insert, 0, "verifying", nil, nil) // a draft beside the effective one
	_, err = db.Exec(`UPDATE setup_profile SET line_state='paused' WHERE id=?`, line)
	expectConstraint(t, err, "paused without a reason")
	mustExec(t, db, `UPDATE setup_profile SET line_state='paused', pause_reason='login_expired', paused_at=5 WHERE id=?`, line)
	_, err = db.Exec(`UPDATE setup_profile SET line_state='active' WHERE id=?`, line)
	expectConstraint(t, err, "active with a stale pause reason")
	mustExec(t, db, `UPDATE setup_profile SET line_state='active', pause_reason=NULL, paused_at=NULL WHERE id=?`, line)
}

func TestUniqueColumns(t *testing.T) {
	db, _ := openTemp(t)
	taskID, roundID, runID := seedTask(t, db, 1)
	insertTask := `INSERT INTO task (number, channel, binding_id, binding_version, executor, executor_config_version,
		workspace_id, source, branch, last_activity_at, created_at) VALUES (?, 'lark', 1, 1, 'kiro', 1, 1, 'message', ?, 0, 0)`
	_, err := db.Exec(insertTask, 1, "ar/1/other")
	expectConstraint(t, err, "duplicate task.number")
	_, err = db.Exec(insertTask, 2, "ar/1/task")
	expectConstraint(t, err, "duplicate task.branch")
	mustExec(t, db, insertTask, 3, nil) // plain tasks have no branch
	mustExec(t, db, insertTask, 4, nil)
	mustExec(t, db, `INSERT INTO inbound_event (dedup_key, kind, result, received_at) VALUES ('lark:app:m1', 'message', 'created', 0)`)
	_, err = db.Exec(`INSERT INTO inbound_event (dedup_key, kind, result, received_at) VALUES ('lark:app:m1', 'message', 'created', 0)`)
	expectConstraint(t, err, "duplicate inbound_event.dedup_key")
	mustExec(t, db, `INSERT INTO card (channel, kind, platform_id, chat_id, updated_at) VALUES ('lark', 'task', 'om_1', 'oc', 0)`)
	mustExec(t, db, `INSERT INTO card (channel, kind, chat_id, updated_at) VALUES ('lark', 'page', 'oc', 0)`)
	mustExec(t, db, `INSERT INTO card (channel, kind, chat_id, updated_at) VALUES ('lark', 'ide_notice', 'oc', 0)`) // unsent cards: NULL ok
	_, err = db.Exec(`INSERT INTO card (channel, kind, platform_id, chat_id, updated_at) VALUES ('lark', 'task', 'om_1', 'oc', 0)`)
	expectConstraint(t, err, "duplicate card.platform_id")
	approvalID := lastID(t, mustExec(t, db, `INSERT INTO approval (task_id, round_id, run_id, state, decided_at, source, expires_at, created_at)
		VALUES (?, ?, ?, 'approved', 0, 'button', 0, 0)`, taskID, roundID, runID))
	mustExec(t, db, `UPDATE run SET state='paused_for_approval' WHERE id=?`, runID)
	mustExec(t, db, `INSERT INTO run (round_id, task_id, kind, approval_id, state, created_at) VALUES (?, ?, 'approval_continue', ?, 'succeeded', 0)`, roundID, taskID, approvalID)
	_, err = db.Exec(`INSERT INTO run (round_id, task_id, kind, approval_id, state, created_at) VALUES (?, ?, 'approval_continue', ?, 'pending', 0)`, roundID, taskID, approvalID)
	expectConstraint(t, err, "duplicate run.approval_id")
	mustExec(t, db, `INSERT INTO ide_notice (dedup_key, session_id, created_at) VALUES ('s1:abc', 's1', 0)`)
	_, err = db.Exec(`INSERT INTO ide_notice (dedup_key, session_id, created_at) VALUES ('s1:abc', 's1', 0)`)
	expectConstraint(t, err, "duplicate ide_notice.dedup_key")
	mustExec(t, db, `INSERT INTO chat_state (binding_id, updated_at) VALUES (1, 0)`)
	_, err = db.Exec(`INSERT INTO chat_state (binding_id, updated_at) VALUES (1, 0)`)
	expectConstraint(t, err, "second chat_state for one binding")
	mustExec(t, db, `UPDATE round SET state='not_done', reason='invalid_config' WHERE id=?`, roundID)
}

// Guard: audit_event is append-only.
func TestAuditEventRejectsUpdate(t *testing.T) {
	db, _ := openTemp(t)
	id := lastID(t, mustExec(t, db, `INSERT INTO audit_event (at, event_type, decision) VALUES (1, 'approval_decided', 'approved')`))
	for _, q := range []string{
		`UPDATE audit_event SET decision='declined' WHERE id=?`,
		`UPDATE audit_event SET target=NULL WHERE id=?`,
		`UPDATE audit_event SET at=at WHERE id=?`,
	} {
		_, err := db.Exec(q, id)
		if err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Fatalf("%s: want append-only error, got %v", q, err)
		}
	}
	var decision string
	if err := db.QueryRow(`SELECT decision FROM audit_event WHERE id=?`, id).Scan(&decision); err != nil || decision != "approved" {
		t.Fatalf("decision=%q err=%v", decision, err)
	}
	mustExec(t, db, `DELETE FROM audit_event WHERE id=?`, id) // whole-row deletes stay possible for the 90-day purge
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
