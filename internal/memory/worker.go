package memory

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sort"
	"sync"
	"time"

	"agentrelay/internal/executor"
)

const (
	tick     = time.Minute
	idle     = 10 * time.Minute // a conversation is left alone this long before it is read
	retry    = 10 * time.Minute // after a failed extraction
	maxFails = 3                // of one batch, then it is skipped
	// pause is how long an assistant that cannot answer (logged out, over
	// its limit, no network) is left alone. That is not the batch's
	// failure and is not counted.
	pause = 30 * time.Minute
)

// Job is one conversation to read.
type Job struct {
	Task      int64
	Number    int64
	Executor  string
	Workspace int64
	Folder    string // the workspace's real path (its first folder)
	LoginPath string // that folder's PATH
	Run       int64  // the conversation's last run: whose CLI to use
}

// Worker reads idle conversations, one at a time.
type Worker struct {
	DB *sql.DB
	// Ask runs one tool-less turn of the conversation's own assistant, so
	// its messages go to no other vendor.
	Ask func(ctx context.Context, j Job, prompt string) (executor.Answer, error)
	// Folder is the workspace's real path and PATH, as its tasks run with
	// (task.Store.Workspace); "" when it has no folder any more.
	Folder func(ctx context.Context, workspace int64) (path, loginPath string, err error)
	On     func() bool // the owner's switch
	// Secrets are raw values to keep out (nil: none).
	Secrets func() []string
	Logf    func(format string, args ...any)
	Now     func() time.Time // nil: time.Now

	mu     sync.Mutex
	paused map[string]time.Time // executor → until
}

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Worker) logf(format string, args ...any) {
	if w.Logf != nil {
		w.Logf(format, args...)
	}
}

func (w *Worker) secrets() []string {
	if w.Secrets == nil {
		return nil
	}
	return w.Secrets()
}

// Paused are the assistants whose conversations wait because the last try
// got no answer.
func (w *Worker) Paused() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	var out []string
	for e, until := range w.paused {
		if until.After(now) {
			out = append(out, e)
		}
	}
	sort.Strings(out)
	return out
}

// Run works until ctx ends. Nothing here ever holds up a task.
func (w *Worker) Run(ctx context.Context) {
	t := time.NewTicker(tick)
	defer t.Stop()
	var pruned time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if now := w.now(); now.Sub(pruned) > 24*time.Hour {
			pruned = now
			if err := prune(ctx, w.DB, now); err != nil && ctx.Err() == nil {
				w.logf("memory: prune: %v", err)
			}
		}
		for ctx.Err() == nil {
			more, err := w.Once(ctx)
			if err != nil && ctx.Err() == nil {
				w.logf("memory: %v", err)
			}
			if err != nil || !more {
				break
			}
		}
	}
}

// Once reads one batch of one conversation; false when there was nothing
// to do.
func (w *Worker) Once(ctx context.Context) (bool, error) {
	if !w.On() {
		return false, nil
	}
	j, err := candidate(ctx, w.DB, w.now(), w.Paused())
	if err != nil || j.Task == 0 {
		return false, err
	}
	all, err := unread(ctx, w.DB, j.Task, maxMessages)
	if err != nil || len(all) == 0 {
		return false, err
	}
	if j.Folder, j.LoginPath, err = w.Folder(ctx, j.Workspace); err != nil {
		return false, err
	}
	secrets := w.secrets()
	ms, upTo := batch(all, secrets)
	if len(ms) == 0 || j.Folder == "" { // 「好」「继续」, or no project: nothing to ask about
		return true, w.commit(ctx, func(tx *sql.Tx) error { return advance(ctx, tx, j.Task, upTo) })
	}
	have, err := For(ctx, w.DB, j.Folder)
	if err != nil {
		return false, err
	}
	ans, err := w.Ask(ctx, j, buildPrompt(have, ms))
	if ctx.Err() != nil {
		return false, nil // stopping: the batch is read again next time
	}
	if err != nil {
		timeout := errors.Is(err, context.DeadlineExceeded)
		if !timeout && ans.TokensIn == 0 && ans.Credits == 0 {
			w.logf("memory: %s cannot read conversation #%d now: %v", j.Executor, j.Number, err)
			w.mu.Lock()
			if w.paused == nil {
				w.paused = map[string]time.Time{}
			}
			w.paused[j.Executor] = w.now().Add(pause)
			w.mu.Unlock()
			return true, nil
		}
		w.logf("memory: conversation #%d: %v", j.Number, err)
		return true, w.fail(ctx, j.Task, upTo, ans, map[bool]string{true: "timeout", false: "no_answer"}[timeout])
	}
	ops, err := parse(ans.Text, have, ms, secrets)
	if err != nil {
		w.logf("memory: conversation #%d: %v", j.Number, err) // never the answer itself
		return true, w.fail(ctx, j.Task, upTo, ans, "bad_answer")
	}
	return true, w.commit(ctx, func(tx *sql.Tx) error {
		if !w.On() { // turned off while the model answered
			return errOff
		}
		changed, err := apply(ctx, tx, j.Folder, ops, w.now())
		if err != nil {
			return err
		}
		if err := advance(ctx, tx, j.Task, upTo); err != nil {
			return err
		}
		return w.record(ctx, tx, j.Task, upTo, ans, changed, "")
	})
}

var errOff = errors.New("off")

func (w *Worker) commit(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := w.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		if errors.Is(err, errOff) {
			return nil
		}
		return err
	}
	return tx.Commit()
}

func (w *Worker) record(ctx context.Context, tx *sql.Tx, task, upTo int64, a executor.Answer, changed int, code string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO conv_memory_batch (task_id, up_to, tokens_in, tokens_out, credits, changed, error, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, task, upTo, a.TokensIn, a.TokensOut, a.Credits, changed, code, w.now().UnixMilli())
	return err
}

// fail records a failed batch; the third time it is skipped.
func (w *Worker) fail(ctx context.Context, task, upTo int64, a executor.Answer, code string) error {
	return w.commit(ctx, func(tx *sql.Tx) error {
		if err := w.record(ctx, tx, task, upTo, a, 0, code); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM conv_memory_batch WHERE task_id = ? AND up_to = ? AND error <> ''", task, upTo).Scan(&n); err != nil {
			return err
		}
		if n < maxFails {
			return nil
		}
		return advance(ctx, tx, task, upTo)
	})
}

// Reset forgets that exec could not answer: its login or its connection
// changed.
func (w *Worker) Reset(execs ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for e := range w.paused {
		if len(execs) == 0 || slices.Contains(execs, e) {
			delete(w.paused, e)
		}
	}
}
