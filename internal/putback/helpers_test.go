package putback

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"agentrelay/internal/plaincopy"
	"agentrelay/internal/store"
	"agentrelay/internal/task"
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

// Synthetic fixture: one bound Lark chat on a Kiro line, two plain
// workspaces with synthetic files.
const (
	bindingID int64 = 1
	ws1ID     int64 = 1
	ws2ID     int64 = 2
)

type fixture struct {
	t        *testing.T
	ctx      context.Context
	db       *sql.DB
	store    *task.Store
	clock    *fakeClock
	svc      *Service
	cfg      Config
	root     string
	ws, ws2  string
	chatOnWS int64
}

var keySeq atomic.Int64

func newKey() string { return fmt.Sprintf("im:synthetic:evt-%d", keySeq.Add(1)) }

// tempDir returns a symlink-resolved temp dir (macOS /var -> /private/var).
func tempDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := tempDir(t)
	f := &fixture{t: t, ctx: context.Background(), root: root, ws: root + "/ws", ws2: root + "/ws2", chatOnWS: ws1ID,
		cfg: Config{Copies: root + "/data/copies", PutBacks: root + "/data/putbacks"}}
	db, err := store.Open(filepath.Join(root, "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f.db = db
	for _, q := range []string{
		`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
			VALUES (1, 'lark', 'larksuite', 'cli_test', 'kc-lark', 'ou_test', 'oc_test', 0)`,
		fmt.Sprintf(`INSERT INTO workspace (id, name, real_path, detected_kind, kind, copy_root, added_at)
			VALUES (1, 'notes', %q, 'plain', 'plain', %q, 0), (2, 'notes2', %q, 'plain', 'plain', %q, 0)`,
			f.ws, f.cfg.Copies, f.ws2, f.cfg.Copies),
		`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, login_state, git_run_check, plain_run_check, updated_at)
			VALUES (1, 'kiro', '/synthetic/kiro-cli', '3.8.2', '/synthetic/kiro-home', 'passed', 'passed', 'passed', 0)`,
		`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, verify_state, line_state, updated_at)
			VALUES (1, 1, 1, 1, 'verified', 'active', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	f.clock = &fakeClock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	f.store = task.New(db, f.clock.Now)
	f.svc = f.newService()
	for _, ws := range []string{f.ws, f.ws2} {
		write(t, ws+"/a.txt", "alpha\n")
		write(t, ws+"/b.txt", "bravo\n")
		write(t, ws+"/docs/c.md", "charlie\n")
		write(t, ws+"/docs/deep/d.md", "delta\n")
		write(t, ws+"/old/e.txt", "echo\n")
		ageTree(t, ws)
	}
	return f
}

// newService is a Service on the same database and directories, as after
// a restart.
func (f *fixture) newService() *Service {
	s, err := New(f.store, f.cfg)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// taskRef is a plain task with a running round.
type taskRef struct {
	id, number, round, run int64
	copy, files            string
}

// open starts a task in workspace wsID, makes its copy and claims its run,
// as the scheduler does before the agent starts working in files.
func (f *fixture) open(wsID int64) taskRef {
	f.t.Helper()
	if wsID != f.chatOnWS {
		if _, err := f.store.SwitchWorkspace(f.ctx, task.CommandInput{DedupKey: newKey(), BindingID: bindingID}, wsID); err != nil {
			f.t.Fatal(err)
		}
		f.chatOnWS = wsID
	}
	in, err := f.store.Submit(f.ctx, task.MessageInput{DedupKey: newKey(), BindingID: bindingID, Prompt: "synthetic", ForceNew: true})
	if err != nil {
		f.t.Fatal(err)
	}
	ref := taskRef{id: in.TaskID, number: in.Number, round: in.RoundID, run: in.RunID, copy: plaincopy.Path(f.cfg.Copies, int(in.Number))}
	ref.files = plaincopy.FilesDir(ref.copy)
	ws := map[int64]string{ws1ID: f.ws, ws2ID: f.ws2}[wsID]
	if _, err := plaincopy.Create(ws, ref.copy, plaincopy.Options{}); err != nil {
		f.t.Fatal(err)
	}
	f.claim(ref.run)
	return ref
}

func (f *fixture) claim(runID int64) {
	f.t.Helper()
	if err := f.store.Claim(f.ctx, runID, 4242, f.clock.Now()); err != nil {
		f.t.Fatal(err)
	}
}

// done ends the running round and offers the copy's changes.
func (f *fixture) done(ref taskRef) string {
	f.t.Helper()
	if _, err := f.store.FinishRun(f.ctx, ref.run, task.FinishInput{State: task.RunSucceeded}); err != nil {
		f.t.Fatal(err)
	}
	state, err := f.store.SetPutBackOffer(f.ctx, ref.id, f.diff(ref))
	if err != nil {
		f.t.Fatal(err)
	}
	return state
}

// followUp starts and claims another round of ref.
func (f *fixture) followUp(ref *taskRef) {
	f.t.Helper()
	in, err := f.store.Submit(f.ctx, task.MessageInput{DedupKey: newKey(), BindingID: bindingID, TaskID: ref.id, Prompt: "more"})
	if err != nil || in.RunID == 0 {
		f.t.Fatalf("follow-up: %+v %v", in, err)
	}
	ref.round, ref.run = in.RoundID, in.RunID
	f.claim(ref.run)
}

func (f *fixture) diff(ref taskRef) []plaincopy.Entry {
	f.t.Helper()
	entries, err := plaincopy.Diff(ref.copy)
	if err != nil {
		f.t.Fatal(err)
	}
	return entries
}

// pending lists the changes put-back can write.
func (f *fixture) pending(ref taskRef) []string {
	f.t.Helper()
	var out []string
	for _, e := range f.diff(ref) {
		if plaincopy.PutBackable(e) {
			out = append(out, string(e.Change)+" "+e.Path)
		}
	}
	return out
}

func (f *fixture) request(ref taskRef, source string, round int64) (task.PutBackResult, error) {
	return f.store.RequestPutBack(f.ctx, task.PutBackInput{DedupKey: newKey(), BindingID: bindingID, TaskID: ref.id, Source: source, RoundID: round})
}

// putBack decides a put-back by reply and carries it out.
func (f *fixture) putBack(ref taskRef) (Outcome, error) {
	r, err := f.request(ref, "reply", 0)
	if err != nil {
		return Outcome{}, err
	}
	if !r.Applied {
		return Outcome{}, fmt.Errorf("put back not applied: %+v", r)
	}
	return f.svc.Run(f.ctx, r.PutBackID)
}

func (f *fixture) mustPutBack(ref taskRef) Outcome {
	f.t.Helper()
	out, err := f.putBack(ref)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) undo(ref taskRef) (Outcome, error) {
	r, err := f.store.RequestUndo(f.ctx, task.UndoInput{DedupKey: newKey(), BindingID: bindingID, TaskID: ref.id, Source: "reply"})
	if err != nil {
		return Outcome{}, err
	}
	return f.svc.Run(f.ctx, r.PutBackID)
}

func (f *fixture) mustUndo(ref taskRef) Outcome {
	f.t.Helper()
	out, err := f.undo(ref)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) choose(id int64, choice string) Outcome {
	f.t.Helper()
	r, err := f.store.ChoosePutBack(f.ctx, task.ChoiceInput{DedupKey: newKey(), BindingID: bindingID, PutBackID: id, Choice: choice, Source: "button"})
	if err != nil || !r.Applied {
		f.t.Fatalf("choose %s: %+v %v", choice, r, err)
	}
	out, err := f.svc.Run(f.ctx, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (f *fixture) str(query string, args ...any) string {
	f.t.Helper()
	var v sql.NullString
	if err := f.db.QueryRow(query, args...).Scan(&v); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return v.String
}

// fileStates lists "path=state" for a record's files.
func (f *fixture) fileStates(id int64) string {
	return f.str(`SELECT group_concat(path || '=' || state, ' ') FROM (SELECT path, state FROM put_back_file WHERE put_back_id=? ORDER BY path)`, id)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// ageTree gives every entry under root an old modification time, so that
// later writes are told apart by time as well as content.
func ageTree(t *testing.T, root string) {
	t.Helper()
	old := unix.NsecToTimespec(time.Date(2024, 3, 4, 5, 6, 7, 891011121, time.UTC).UnixNano())
	err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return unix.UtimesNanoAt(unix.AT_FDCWD, p, []unix.Timespec{old, old}, unix.AT_SYMLINK_NOFOLLOW)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// tree records every entry under root: type and permissions, the size and
// SHA-256 of regular files with their modification times, link targets.
// Directory times are left out: writing a file changes its directory's.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		s := fi.Mode().String()
		switch {
		case fi.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			s += fmt.Sprintf(" size=%d sha256=%x mtime=%d", fi.Size(), sha256.Sum256(b), fi.ModTime().UnixNano())
		case fi.Mode()&fs.ModeSymlink != 0:
			target, _ := os.Readlink(p)
			s += " -> " + target
		}
		m[rel] = s
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// sameTree fails the test when two trees differ, listing the paths.
func sameTree(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	if maps.Equal(got, want) {
		return
	}
	var lines []string
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if got[k] != want[k] {
			lines = append(lines, fmt.Sprintf("  %s: got %q, want %q", k, got[k], want[k]))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[k]; !ok {
			lines = append(lines, fmt.Sprintf("  %s: unexpected %q", k, got[k]))
		}
	}
	t.Errorf("%s differs:\n%s", what, strings.Join(lines, "\n"))
}

// parallel runs fn n times at once and returns the errors in order.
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
