package task

import (
	"context"
	"database/sql"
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

var keySeq atomic.Int64

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, created_at)
		VALUES (1, 'lark', 'larksuite', 'cli_test', 'kc-test', 'ou_test', 0)`); err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	return &env{db: db, s: New(db, clock.Now), clock: clock, ctx: context.Background()}
}

func newKey() string { return fmt.Sprintf("lark:cli_test:msg-%d", keySeq.Add(1)) }

func taskInput(key string, exec Executor) NewTaskInput {
	return NewTaskInput{DedupKey: key, Channel: "lark", BindingID: 1, BindingVersion: 1,
		Executor: exec, ExecutorConfigVersion: 1, Slug: "fix-login", Prompt: "synthetic prompt"}
}

func (e *env) newTask(t *testing.T, exec Executor) Intake {
	t.Helper()
	in, err := e.s.NewTask(e.ctx, taskInput(newKey(), exec))
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// running creates a task and claims its first run.
func (e *env) running(t *testing.T, exec Executor) Intake {
	t.Helper()
	in := e.newTask(t, exec)
	if err := e.s.Claim(e.ctx, in.RunID, 4242, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	return in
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
