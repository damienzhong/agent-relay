package idesessions

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/store"
	"agentrelay/internal/task"
)

// TestMain doubles as a fake codex CLI for the AppServer test: the test
// binary run as `<bin> --version` or `<bin> app-server ...` plays codex.
func TestMain(m *testing.M) {
	switch {
	case len(os.Args) == 2 && os.Args[1] == "--version":
		fmt.Println("codex-cli 0.174.0")
		os.Exit(0)
	case len(os.Args) > 1 && os.Args[1] == "app-server":
		fakeAppServer()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeAppServer answers JSON-RPC requests on stdin from
// $CODEX_HOME/fake.json (method -> result), logs every line it reads to
// $CODEX_HOME/requests.jsonl, sends a notification before each answer and
// a server request before answering thread/list.
func fakeAppServer() {
	home := os.Getenv("CODEX_HOME")
	script := map[string]json.RawMessage{}
	if b, err := os.ReadFile(filepath.Join(home, "fake.json")); err == nil {
		json.Unmarshal(b, &script)
	}
	for k, v := range script { // one message per line
		var b bytes.Buffer
		json.Compact(&b, v)
		script[k] = b.Bytes()
	}
	logf, _ := os.OpenFile(filepath.Join(home, "requests.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	defer logf.Close()
	w := bufio.NewWriter(os.Stdout)
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		line := sc.Bytes()
		logf.Write(append(append([]byte(nil), line...), '\n'))
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(line, &msg) != nil || len(msg.ID) == 0 || msg.Method == "" {
			continue // a notification, or our answer to the server request
		}
		fmt.Fprintln(w, `{"method":"thread/status/changed","params":{}}`)
		if msg.Method == "thread/list" {
			fmt.Fprintln(w, `{"id":"srv-1","method":"item/tool/requestUserInput","params":{}}`)
		}
		if res, ok := script[msg.Method]; ok {
			fmt.Fprintf(w, `{"id":%s,"result":%s}`+"\n", msg.ID, res)
		} else {
			fmt.Fprintf(w, `{"id":%s,"error":{"code":-32600,"message":"unknown method"}}`+"\n", msg.ID)
		}
		w.Flush()
	}
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// recorder is the Notifier; like the card renderer it gives each card
// (task cards and IDE pushes) the platform ID "pf-<card id>".
type recorder struct {
	store *task.Store
	mu    sync.Mutex
	all   []scheduler.Intent
}

func pf(card int64) string { return fmt.Sprintf("pf-%d", card) }

func (r *recorder) Notify(ctx context.Context, n scheduler.Intent) {
	var card int64
	switch c := n.(type) {
	case scheduler.TaskCard:
		card = c.CardID
	case scheduler.IDENotice:
		card = c.CardID
	}
	if card != 0 {
		if err := r.store.SetCardPlatformID(context.Background(), card, pf(card)); err != nil {
			panic(err)
		}
	}
	r.mu.Lock()
	r.all = append(r.all, n)
	r.mu.Unlock()
}

func (r *recorder) replies() []scheduler.Reply {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []scheduler.Reply
	for _, n := range r.all {
		if rep, ok := n.(scheduler.Reply); ok {
			out = append(out, rep)
		}
	}
	return out
}

func (r *recorder) notices() []scheduler.IDENotice {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []scheduler.IDENotice
	for _, n := range r.all {
		if c, ok := n.(scheduler.IDENotice); ok {
			out = append(out, c)
		}
	}
	return out
}

func (r *recorder) cards(round int64) []scheduler.TaskCard {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []scheduler.TaskCard
	for _, n := range r.all {
		if c, ok := n.(scheduler.TaskCard); ok && c.RoundID == round {
			out = append(out, c)
		}
	}
	return out
}

// fakeKiro plays kiro-cli: a run with a session appends a line to that
// session's messages.jsonl in KIRO_HOME, where kiro-cli would look for it
// from the copy (sessions/<hash of the copy's real path>/<ID>/); a run
// without one starts a new session.
type fakeKiro struct {
	id       executor.ID
	kiroHome string
	mu       sync.Mutex
	reqs     []executor.Request
	missing  []string // sessions a run could not find
	n        atomic.Int64
}

func (f *fakeKiro) ID() executor.ID { return f.id }

func (f *fakeKiro) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	if err := cb.OnStarted(1<<30, time.Now()); err != nil {
		return executor.Result{}, err
	}
	cb.OnOutput()
	session := req.SessionID
	if session != "" && f.id == "kiro" {
		path := filepath.Join(f.kiroHome, "sessions", HashDir(req.Workspace), session, messagesFile)
		fh, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			f.mu.Lock()
			f.missing = append(f.missing, session)
			f.mu.Unlock()
			return executor.Result{Outcome: executor.Failed, ErrorCode: "kiro_error"}, nil
		}
		fmt.Fprintf(fh, `{"payload":{"type":"assistant","operationType":"Say","content":"手机上第 %d 轮"}}`+"\n", f.n.Add(1))
		fh.Close()
	}
	if session == "" {
		session = fmt.Sprintf("%s-new-%d", f.id, req.Run)
	}
	return executor.Result{Outcome: executor.Succeeded, Reply: "做完了", SessionID: session}, nil
}

func (f *fakeKiro) requests() []executor.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]executor.Request(nil), f.reqs...)
}

// fakeCodex is the Codex client: threads by working directory, forks and
// deletes recorded.
type fakeCodex struct {
	mu       sync.Mutex
	threads  []Thread
	turns    map[string][]Turn
	forks    []string // "<source> <cwd>"
	deleted  []string
	forkErr  error
	listCwds [][]string
	n        int
}

func (c *fakeCodex) List(_ context.Context, cwds []string) ([]Thread, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listCwds = append(c.listCwds, cwds)
	var out []Thread
	for _, t := range c.threads {
		for _, cwd := range cwds {
			if t.Cwd == cwd {
				out = append(out, t)
			}
		}
	}
	return out, nil
}

func (c *fakeCodex) Fork(_ context.Context, id, cwd string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.forkErr != nil {
		return "", c.forkErr
	}
	c.n++
	c.forks = append(c.forks, id+" "+cwd)
	return fmt.Sprintf("fork-%d", c.n), nil
}

func (c *fakeCodex) Delete(_ context.Context, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deleted = append(c.deleted, id)
	return nil
}

func (c *fakeCodex) Turns(_ context.Context, id string, n int) ([]Turn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.turns[id]
	if len(t) > n {
		t = t[len(t)-n:]
	}
	return t, nil
}

// fixture: binding 1 (Lark, chat-a) with a line on exec; workspace 1 is
// the plain folder "notes", workspace 2 the plain folder "draft";
// "elsewhere" is a folder that was never added. The owner's Kiro sessions
// live in owner/.kiro/sessions.
type fixture struct {
	t        *testing.T
	ctx      context.Context
	root     string
	app      string
	sessions string
	db       *sql.DB
	store    *task.Store
	clock    *clock
	rec      *recorder
	kiro     *fakeKiro
	codexEx  *fakeKiro
	codex    *fakeCodex
	settings atomic.Value // Settings
	svc      *Service
	s        *scheduler.Scheduler
	notes    string
	draft    string
	other    string
	seq      atomic.Int64
	logs     []string
	logMu    sync.Mutex
}

func newFixture(t *testing.T, exec task.Executor) *fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, ctx: context.Background(), root: root, app: filepath.Join(root, "app"),
		sessions: filepath.Join(root, "owner", ".kiro", "sessions"),
		clock:    &clock{t: time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)}, codex: &fakeCodex{turns: map[string][]Turn{}},
		notes: filepath.Join(root, "notes"), draft: filepath.Join(root, "draft"), other: filepath.Join(root, "elsewhere")}
	for _, d := range []string{f.app, f.sessions, filepath.Join(root, "home"), filepath.Join(root, "tmp")} {
		mkdir(t, d)
	}
	write(t, filepath.Join(f.notes, "a.txt"), "笔记\n")
	write(t, filepath.Join(f.draft, "b.txt"), "草稿\n")
	write(t, filepath.Join(f.other, "c.txt"), "别处\n")
	if f.db, err = store.Open(filepath.Join(root, "relay.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Close() })
	f.store = task.New(f.db, f.clock.Now)
	f.rec = &recorder{store: f.store}
	f.sql(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
		VALUES (1, 'lark', 'synthetic', 'app-a', 'kc-a', 'owner-a', 'chat-a', 0)`)
	f.sql(`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
		VALUES (1, ?1, 'notes', '', 'plain', 'plain', '', 0), (2, ?1, 'draft', '', 'plain', 'plain', '', 0)`, string(exec))
	f.sql(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, login_path, added_at)
		VALUES (1, 0, ?, 'plain', '/usr/bin:/bin', 0), (2, 0, ?, 'plain', '/usr/bin:/bin', 0)`, f.notes, f.draft)
	f.sql(`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, login_state, git_run_check, plain_run_check, updated_at)
		VALUES (1, ?, '/synthetic/cli', 'v', '/synthetic/home', 'passed', 'passed', 'passed', 0)`, string(exec))
	f.sql(`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, verify_state, line_state, updated_at)
		VALUES (1, 1, 1, 1, 'verified', 'active', 0)`)
	f.settings.Store(Settings{NotifyBinding: 1, IDEPush: true})
	f.svc, err = New(Config{DB: f.db, Store: f.store, Notifier: f.rec, Settings: func() Settings { return f.settings.Load().(Settings) },
		AppData: f.app, KiroSessions: f.sessions, Codex: f.codex, Now: f.clock.Now, Location: time.UTC,
		Logf: func(format string, args ...any) {
			f.logMu.Lock()
			f.logs = append(f.logs, fmt.Sprintf(format, args...))
			f.logMu.Unlock()
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.svc.Close)
	f.kiro = &fakeKiro{id: "kiro", kiroHome: filepath.Join(f.app, "kiro-home")}
	f.codexEx = &fakeKiro{id: "codex"}
	reg := executor.NewRegistry()
	for _, e := range []executor.Executor{f.kiro, f.codexEx} {
		if err := reg.Register(e); err != nil {
			t.Fatal(err)
		}
	}
	f.s, err = scheduler.New(scheduler.Config{Store: f.store, Executors: reg, Notifier: f.rec, Sessions: f.svc,
		AppData: f.app, Home: filepath.Join(root, "home"), User: "tester", TmpDir: filepath.Join(root, "tmp"), Now: f.clock.Now,
		Reap: func(int, time.Time) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.s.Close)
	return f
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) sql(query string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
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

// session writes a synthetic owner session: session.json with title and
// workspacePaths, messages.jsonl with lines, updated at mod.
func (f *fixture) session(id, title string, paths []string, mod time.Time, lines ...string) string {
	f.t.Helper()
	cwd := f.other
	if len(paths) > 0 {
		cwd = paths[0]
	}
	dir := filepath.Join(f.sessions, HashDir(cwd), id)
	meta, _ := json.Marshal(map[string]any{"title": title, "workspacePaths": paths, "modelId": "synthetic-model"})
	write(f.t, filepath.Join(dir, sessionFile), string(meta))
	write(f.t, filepath.Join(dir, messagesFile), strings.Join(lines, "\n")+"\n")
	for _, p := range []string{sessionFile, messagesFile} {
		if err := os.Chtimes(filepath.Join(dir, p), mod, mod); err != nil {
			f.t.Fatal(err)
		}
	}
	return dir
}

func say(role, text string) string {
	b, _ := json.Marshal(map[string]any{"payload": map[string]any{"type": role, "operationType": "Say", "content": text}})
	return string(b)
}

func toolUse(text string) string {
	b, _ := json.Marshal(map[string]any{"payload": map[string]any{"type": "assistant", "operationType": "ToolUse", "content": text}})
	return string(b)
}

func toolResult(text string) string {
	b, _ := json.Marshal(map[string]any{"payload": map[string]any{"type": "user", "operationType": "ToolResult", "content": text}})
	return string(b)
}

// event is a message from the owner of binding 1 in its private chat.
func (f *fixture) event(text string) im.Event {
	id := fmt.Sprintf("m-%d", f.seq.Add(1))
	return im.Event{Kind: im.EventMessage, Channel: "lark", AppID: "app-a", SenderID: "owner-a", ChatID: "chat-a",
		ChatType: im.ChatDirect, MessageID: id, Text: text, DedupKey: im.DedupKey("lark", "app-a", id), BindingID: 1}
}

func (f *fixture) handle(ev im.Event) {
	f.t.Helper()
	if err := f.s.Handle(f.ctx, ev); err != nil {
		f.t.Fatalf("handle %q: %v", ev.Text, err)
	}
}

func (f *fixture) send(text string) im.Event {
	f.t.Helper()
	ev := f.event(text)
	f.handle(ev)
	return ev
}

func (f *fixture) lastReply() string {
	f.t.Helper()
	rs := f.rec.replies()
	if len(rs) == 0 {
		f.t.Fatal("no reply")
	}
	if l := rs[len(rs)-1].Sessions; l != nil {
		return l.Text
	}
	return rs[len(rs)-1].Text
}

func (f *fixture) eventually(what string, cond func() bool) {
	f.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	f.t.Fatalf("timed out waiting for %s", what)
}

func (f *fixture) lastRound() int64 {
	var id int64
	f.db.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM round`).Scan(&id)
	return id
}

func (f *fixture) waitDone(round int64) {
	f.t.Helper()
	f.eventually(fmt.Sprintf("round %d done", round), func() bool {
		return f.str(`SELECT state FROM round WHERE id=?`, round) == task.RoundDone && len(f.idleRuns()) == 0
	})
}

// idleRuns lists the runs still pending or running.
func (f *fixture) idleRuns() []int64 {
	rows, err := f.db.Query(`SELECT id FROM run WHERE state IN ('pending', 'running')`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			f.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

// snapshot is every file under dir with its bytes, mode and time.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		v := fmt.Sprintf("%v %d", fi.Mode(), fi.ModTime().UnixNano())
		if d.Type().IsRegular() {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			v += " " + string(b)
		}
		out[rel] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
