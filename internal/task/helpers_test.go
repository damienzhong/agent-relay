package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentrelay/internal/store"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	db    *sql.DB
	s     *Store
	clock *fakeClock
	ctx   context.Context
}

// Synthetic fixture: two bound chats, binding 1 (Lark, line 1 on Kiro) and
// binding 2 (DingTalk, line 2 on Codex). Kiro's workspace 1 is git, 2 is
// plain, 3 is another git repo; Codex's workspace 4 is the same git folder
// as 1 and 5 the same plain folder as 2. Both executors passed both kinds.
const (
	larkKiro    int64 = 1
	dingCodex   int64 = 2
	wsGit       int64 = 1
	wsPlain     int64 = 2
	wsGit2      int64 = 3
	cwsGit      int64 = 4
	cwsPlain    int64 = 5
	lineKiro    int64 = 1
	lineCodex   int64 = 2
	profileKiro int64 = 1
)

var keySeq atomic.Int64

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
			VALUES (1, 'lark', 'larksuite', 'cli_test', 'kc-lark', 'ou_test', 'oc_test', 0),
			       (2, 'dingtalk', 'dingtalk', 'ding_test', 'kc-ding', 'staff_test', 'cid_test', 0)`,
		`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
			VALUES (1, 'kiro', 'repo', '', 'plain', 'plain', '', 0), (2, 'kiro', 'notes', '', 'plain', 'plain', '', 0),
			       (3, 'kiro', 'repo2', '', 'plain', 'plain', '', 0), (4, 'codex', 'repo', '', 'plain', 'plain', '', 0),
			       (5, 'codex', 'notes', '', 'plain', 'plain', '', 0)`,
		`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, added_at)
			VALUES (1, 0, '/synthetic/repo', 'git', 'main', 0), (2, 0, '/synthetic/notes', 'plain', NULL, 0),
			       (3, 0, '/synthetic/repo2', 'git', 'master', 0), (4, 0, '/synthetic/repo', 'git', 'main', 0),
			       (5, 0, '/synthetic/notes', 'plain', NULL, 0)`,
		`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, login_state, git_run_check, plain_run_check, updated_at)
			VALUES (1, 'kiro', '/synthetic/kiro-cli', '3.8.2', '/synthetic/kiro-home', 'passed', 'passed', 'passed', 0),
			       (2, 'codex', '/synthetic/codex', '0.174.0', '/synthetic/codex-home', 'passed', 'passed', 'passed', 0)`,
		`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, verify_state, line_state, updated_at)
			VALUES (1, 1, 1, 1, 'verified', 'active', 0), (2, 2, 2, 1, 'verified', 'active', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	clock := &fakeClock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	return &env{db: db, s: New(db, clock.Now), clock: clock, ctx: context.Background()}
}

func newKey() string { return fmt.Sprintf("im:synthetic:msg-%d", keySeq.Add(1)) }

func bindingFor(exec Executor) int64 {
	if exec == Codex {
		return dingCodex
	}
	return larkKiro
}

// submit sends a routed message and fails on any error.
func (e *env) submit(t *testing.T, in MessageInput) Intake {
	t.Helper()
	if in.DedupKey == "" {
		in.DedupKey = newKey()
	}
	if in.Prompt == "" {
		in.Prompt = "synthetic prompt"
	}
	out, err := e.s.Submit(e.ctx, in)
	if err != nil {
		t.Fatalf("submit %+v: %v", in, err)
	}
	return out
}

// newTask opens a task with "/new 内容" on the executor's chat (current
// workspace: workspace 1, git).
func (e *env) newTask(t *testing.T, exec Executor) Intake {
	t.Helper()
	return e.submit(t, MessageInput{BindingID: bindingFor(exec), ForceNew: true})
}

func (e *env) claim(t *testing.T, runID int64) {
	t.Helper()
	if err := e.s.Claim(e.ctx, runID, 4242, e.clock.Now()); err != nil {
		t.Fatalf("claim %d: %v", runID, err)
	}
}

// running creates a task and claims its first run.
func (e *env) running(t *testing.T, exec Executor) Intake {
	t.Helper()
	in := e.newTask(t, exec)
	e.claim(t, in.RunID)
	return in
}

func (e *env) finish(t *testing.T, runID int64, st RunState) Finished {
	t.Helper()
	f, err := e.s.FinishRun(e.ctx, runID, FinishInput{State: st})
	if err != nil {
		t.Fatalf("finish %d: %v", runID, err)
	}
	return f
}

func (e *env) followUp(t *testing.T, taskID int64) Intake {
	t.Helper()
	var binding int64
	if err := e.db.QueryRow(`SELECT binding_id FROM task WHERE id=?`, taskID).Scan(&binding); err != nil {
		t.Fatal(err)
	}
	return e.submit(t, MessageInput{BindingID: binding, TaskID: taskID, Prompt: "synthetic follow-up"})
}

func (e *env) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := e.db.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func (e *env) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (e *env) str(t *testing.T, query string, args ...any) string {
	t.Helper()
	var v sql.NullString
	if err := e.db.QueryRow(query, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return v.String
}

func (e *env) roundState(t *testing.T, roundID int64) string {
	t.Helper()
	return e.str(t, `SELECT state || COALESCE('/' || reason, '') FROM round WHERE id=?`, roundID)
}

// parallel runs fn n times concurrently and returns the errors in order.
func parallel(n int, fn func(i int) error) []error {
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = fn(i)
		}(i)
	}
	close(start)
	wg.Wait()
	return errs
}

// onlyConflicts fails unless every error is nil or ErrConflict and returns
// how many were nil.
func onlyConflicts(t *testing.T, errs []error) int {
	t.Helper()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrConflict):
			t.Fatalf("unexpected error: %v", err)
		}
	}
	return ok
}
