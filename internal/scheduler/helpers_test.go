package scheduler

import (
	"errors"

	"agentrelay/internal/executor/kiro"
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/executortest"
	"agentrelay/internal/im"
	"agentrelay/internal/policy"
	"agentrelay/internal/pushproxy"
	"agentrelay/internal/store"
	"agentrelay/internal/task"
)

// testHome is HOME for the whole test binary: git never reads the real
// user's configuration (TestMain).
var testHome string

// TestMain isolates git from the real user the way internal/pushproxy's
// tests do: HOME is a temporary directory with its own .gitconfig, and
// inherited GIT_* and gh variables are cleared. Remotes are local bare
// repositories and gh is never on the workspaces' PATH.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "agentrelay-scheduler-test-")
	if err != nil {
		panic(err)
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		panic(err)
	}
	testHome = filepath.Join(dir, "home")
	if err := os.Mkdir(testHome, 0o700); err != nil {
		panic(err)
	}
	cfg := "[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n[user]\n\tname = Relay Test\n\temail = relay-test@example.invalid\n"
	if err := os.WriteFile(filepath.Join(testHome, ".gitconfig"), []byte(cfg), 0o600); err != nil {
		panic(err)
	}
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_") || strings.HasPrefix(k, "GH_") || k == "GITHUB_TOKEN" {
			os.Unsetenv(k)
		}
	}
	os.Unsetenv("XDG_CONFIG_HOME")
	os.Setenv("HOME", testHome)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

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

// recorder is the Notifier: it keeps every intent and, like the card
// renderer, gives each delivered card the platform ID "pf-<card id>".
type recorder struct {
	store *task.Store
	mu    sync.Mutex
	all   []Intent
}

func platformID(card int64) string { return fmt.Sprintf("pf-%d", card) }

func (r *recorder) Notify(ctx context.Context, n Intent) {
	var card int64
	switch c := n.(type) {
	case TaskCard:
		card = c.CardID
	case ApprovalCard:
		card = c.CardID
	}
	if card != 0 {
		if err := r.store.SetCardPlatformID(context.Background(), card, platformID(card)); err != nil {
			panic(err)
		}
	}
	r.mu.Lock()
	r.all = append(r.all, n)
	r.mu.Unlock()
}

func (r *recorder) intents() []Intent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Intent(nil), r.all...)
}

func (r *recorder) replies() []Reply {
	var out []Reply
	for _, n := range r.intents() {
		if rep, ok := n.(Reply); ok {
			out = append(out, rep)
		}
	}
	return out
}

func (r *recorder) taskCards(round int64) []TaskCard {
	var out []TaskCard
	for _, n := range r.intents() {
		if c, ok := n.(TaskCard); ok && c.RoundID == round {
			out = append(out, c)
		}
	}
	return out
}

// approvalCardOf waits for the approval card intent of approval id:
// pendingApproval sees the card row registered, which comes just before
// the intent.
func (f *fixture) approvalCardOf(id int64) ApprovalCard {
	f.t.Helper()
	var c ApprovalCard
	f.eventually(fmt.Sprintf("the approval card of approval %d", id), func() bool {
		for _, ac := range f.rec.approvalCards() {
			if ac.ApprovalID == id {
				c = ac
			}
		}
		return c.ApprovalID == id
	})
	return c
}

func (r *recorder) approvalCards() []ApprovalCard {
	var out []ApprovalCard
	for _, n := range r.intents() {
		if c, ok := n.(ApprovalCard); ok {
			out = append(out, c)
		}
	}
	return out
}

// play is what one fake executor run does after Started.
type play func(l *live) executor.Result

// live is a fake run in progress.
type live struct {
	ctx context.Context
	req executor.Request
	cb  executor.Callbacks
	mu  sync.Mutex
	got []executor.Judgement
}

func (l *live) judge(a policy.Action) executor.Judgement {
	j := l.cb.OnJudge(l.ctx, executor.ActionRequest{Action: a, RequestID: "req", ItemID: "item"})
	l.mu.Lock()
	l.got = append(l.got, j)
	l.mu.Unlock()
	return j
}

func (l *live) judgements() []executor.Judgement {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]executor.Judgement(nil), l.got...)
}

// fakeExec is an executor whose runs play the queued plays in order (the
// default play succeeds at once) and are announced on starts.
type fakeExec struct {
	defModel string // ListModels's default model
	id       executor.ID
	starts   chan *live
	mu       sync.Mutex
	queue    []play
	reqs     []executor.Request
	// refuse are results returned before a process starts, in order, as
	// the executors' checks before the start do.
	refuse []executor.Result
	// models and answers are the model list and the tool-less turns'
	// answers (Asker); asks records the turns' prompts and models.
	models  []string
	answers []string
	asks    []string
}

func (f *fakeExec) Ask(_ context.Context, _ executor.Request, prompt, model, effort string) (kiro.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, model+"|"+effort+"|"+prompt)
	if len(f.answers) == 0 {
		return kiro.Answer{}, errors.New("no answer")
	}
	a := f.answers[0]
	f.answers = f.answers[1:]
	return kiro.Answer{Text: a, Credits: 0.01}, nil
}

func (f *fakeExec) ListModels(context.Context, executor.Request) ([]string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.models, f.defModel, nil
}

func newFakeExec(id executor.ID) *fakeExec {
	return &fakeExec{id: id, starts: make(chan *live, 64)}
}

func (f *fakeExec) ID() executor.ID { return f.id }

func (f *fakeExec) then(ps ...play) {
	f.mu.Lock()
	f.queue = append(f.queue, ps...)
	f.mu.Unlock()
}

func (f *fakeExec) requests() []executor.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]executor.Request(nil), f.reqs...)
}

func (f *fakeExec) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	if len(f.refuse) > 0 {
		r := f.refuse[0]
		f.refuse = f.refuse[1:]
		f.mu.Unlock()
		return r, nil
	}
	var p play
	if len(f.queue) > 0 {
		p, f.queue = f.queue[0], f.queue[1:]
	}
	f.mu.Unlock()
	if err := cb.OnStarted(executortest.FakePID, time.Now()); err != nil {
		return executor.Result{}, err
	}
	l := &live{ctx: ctx, req: req, cb: cb}
	f.starts <- l
	if p == nil {
		p = done("做完了")
	}
	res := p(l)
	if res.SessionID == "" {
		res.SessionID = req.SessionID
	}
	if res.SessionID == "" {
		res.SessionID = fmt.Sprintf("%s-session-%d", f.id, req.Task)
	}
	return res, nil
}

// done reports one step and succeeds with reply.
func done(reply string) play {
	return func(l *live) executor.Result {
		l.cb.OnOutput()
		l.cb.OnStep(executor.Step{Text: "读了文件"})
		return executor.Result{Outcome: executor.Succeeded, Reply: reply}
	}
}

// hold runs until release is closed (then succeeds) or the run is
// cancelled.
func hold(release <-chan struct{}) play {
	return func(l *live) executor.Result {
		l.cb.OnOutput()
		l.cb.OnStep(executor.Step{Text: "在跑 go test"})
		select {
		case <-release:
			return executor.Result{Outcome: executor.Succeeded, Reply: "做完了"}
		case <-l.ctx.Done():
			return executor.Result{Outcome: executor.Cancelled}
		}
	}
}

// writeFile writes a file in the run's copy, as the AI would.
func writeFile(name, content string, next play) play {
	return func(l *live) executor.Result {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(l.req.Workspace, name)), 0o755); err != nil {
			panic(err)
		}
		if err := os.WriteFile(filepath.Join(l.req.Workspace, name), []byte(content), 0o644); err != nil {
			panic(err)
		}
		return next(l)
	}
}

// ask judges the actions in order, as both executors do: Kiro's run ends
// paused when a judgement pauses, a cancel ends any run; otherwise it
// succeeds after the last one.
func ask(actions ...policy.Action) play {
	return func(l *live) executor.Result {
		l.cb.OnOutput()
		for _, a := range actions {
			j := l.judge(a)
			switch {
			case j.Verdict == executor.Cancel:
				return executor.Result{Outcome: executor.Cancelled}
			case j.Paused:
				return executor.Result{Outcome: executor.PausedForApproval, Reply: "要先问用户"}
			}
		}
		return executor.Result{Outcome: executor.Succeeded, Reply: "做完了"}
	}
}

func command(cmd string) policy.Action { return policy.Action{Kind: policy.KindCommand, Command: cmd} }

// fixture: binding 1 (channel under test, its line on the executor under
// test) and binding 2 (the other channel, the other executor), each with a
// private chat; workspace 1 is a git repository with a bare remote
// origin (branches main and other), workspace 2 a plain folder.
type fixture struct {
	t      *testing.T
	ctx    context.Context
	root   string
	app    string
	db     *sql.DB
	store  *task.Store
	clock  *fakeClock
	rec    *recorder
	exec   map[task.Executor]*fakeExec
	reg    *executor.Registry
	s      *Scheduler
	gate   im.Gate
	repo   string
	bare   string
	plain  string
	reaped atomic.Int64
	seq    atomic.Int64
	chans  map[int64]im.ID
	att    Attachments // nil unless withFiles
}

// The two bindings and their lines.
const (
	chatA int64 = 1
	chatB int64 = 2
)

func other(ch im.ID) im.ID {
	if ch == "lark" {
		return "dingtalk"
	}
	return "lark"
}

func otherExec(e task.Executor) task.Executor {
	if e == task.Kiro {
		return task.Codex
	}
	return task.Kiro
}

func newFixture(t *testing.T, ch im.ID, ex task.Executor) *fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, ctx: context.Background(), root: root, app: filepath.Join(root, "app"),
		clock: &fakeClock{t: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)},
		exec:  map[task.Executor]*fakeExec{task.Kiro: newFakeExec("kiro"), task.Codex: newFakeExec("codex")},
		chans: map[int64]im.ID{chatA: ch, chatB: other(ch)}}
	for _, d := range []string{f.app, filepath.Join(root, "tmp"), filepath.Join(root, "bin")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.db, err = store.Open(filepath.Join(root, "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Close() })
	f.store = task.New(f.db, f.clock.Now)
	f.rec = &recorder{store: f.store}

	f.repo, f.bare, f.plain = filepath.Join(root, "repo"), filepath.Join(root, "remote.git"), filepath.Join(root, "notes")
	f.git(root, "init", "-q", f.repo)
	f.writeTo(filepath.Join(f.repo, "a.txt"), "1\n2\n3\n")
	f.git(f.repo, "add", "a.txt")
	f.git(f.repo, "commit", "-q", "-m", "init")
	f.git(f.repo, "branch", "other")
	f.git(root, "init", "-q", "--bare", f.bare)
	f.git(f.repo, "remote", "add", "origin", f.bare)
	f.git(f.repo, "push", "-q", "origin", "main", "other")
	f.writeTo(filepath.Join(f.plain, "周报", "草稿.md"), "第一版\n")
	f.writeTo(filepath.Join(f.plain, "notes.txt"), "keep\n")

	path := filepath.Join(root, "bin") // no gh: PRs fall back to web links
	f.sql(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
		VALUES (1, ?, 'synthetic', 'app-a', 'kc-a', 'owner-a', 'chat-a', 0), (2, ?, 'synthetic', 'app-b', 'kc-b', 'owner-b', 'chat-b', 0)`,
		string(ch), string(other(ch)))
	// Workspaces 1 (repo) and 2 (notes) are chat A's executor's; 3 and 4
	// are the same folders for the other executor (chat B).
	f.sql(`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
		VALUES (1, ?1, 'repo', '', 'plain', 'plain', '', 0), (2, ?1, 'notes', '', 'plain', 'plain', '', 0),
		       (3, ?2, 'repo', '', 'plain', 'plain', '', 0), (4, ?2, 'notes', '', 'plain', 'plain', '', 0)`,
		string(ex), string(otherExec(ex)))
	f.sql(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, login_path, added_at)
		VALUES (1, 0, ?1, 'git', 'main', ?3, 0), (2, 0, ?2, 'plain', NULL, ?3, 0),
		       (3, 0, ?1, 'git', 'main', ?3, 0), (4, 0, ?2, 'plain', NULL, ?3, 0)`, f.repo, f.plain, path)
	f.sql(`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, login_state, git_run_check, plain_run_check, updated_at)
		VALUES (1, ?, '/synthetic/cli-1', 'v', '/synthetic/home-1', 'passed', 'passed', 'passed', 0),
		       (2, ?, '/synthetic/cli-2', 'v', '/synthetic/home-2', 'passed', 'passed', 'passed', 0)`, string(ex), string(otherExec(ex)))
	f.sql(`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, verify_state, line_state, updated_at)
		VALUES (1, 1, 1, 1, 'verified', 'active', 0), (2, 2, 2, 1, 'verified', 'active', 0)`)

	f.reg = executor.NewRegistry()
	for _, e := range f.exec {
		if err := f.reg.Register(e); err != nil {
			t.Fatal(err)
		}
	}
	f.s = f.newScheduler()
	t.Cleanup(func() { f.s.Close() })
	return f
}

func (f *fixture) newScheduler() *Scheduler {
	f.t.Helper()
	s, err := New(Config{Store: f.store, Executors: f.reg, Notifier: f.rec, PushProxy: &pushproxy.Proxy{Store: f.store},
		Attachments: f.att,
		AppData:     f.app, KiroHome: filepath.Join(f.app, "kiro-home"), Home: testHome, User: "tester", TmpDir: filepath.Join(f.root, "tmp"), Now: f.clock.Now,
		Reap: func(int, time.Time) error { f.reaped.Add(1); return nil }})
	if err != nil {
		f.t.Fatal(err)
	}
	s.poll = 20 * time.Millisecond
	return s
}

// restart simulates a crash and a new start of the background process.
func (f *fixture) restart() Recovery {
	f.t.Helper()
	f.s.Close()
	f.s = f.newScheduler()
	r, err := f.s.Recover(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *fixture) git(dir string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) writeTo(path, content string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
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

func (f *fixture) binding(chat int64) im.Binding {
	letter := map[int64]string{chatA: "a", chatB: "b"}[chat]
	return im.Binding{ID: chat, Channel: f.chans[chat], AppID: "app-" + letter, OwnerID: "owner-" + letter, ChatID: "chat-" + letter}
}

// event is a platform event from chat's owner in chat's private chat.
func (f *fixture) event(chat int64, kind im.EventKind) im.Event {
	b := f.binding(chat)
	id := fmt.Sprintf("m-%d", f.seq.Add(1))
	ev := im.Event{Kind: kind, Channel: b.Channel, AppID: b.AppID, SenderID: b.OwnerID, ChatID: b.ChatID, ChatType: im.ChatDirect,
		DedupKey: im.DedupKey(b.Channel, b.AppID, id)}
	if kind == im.EventMessage {
		ev.MessageID = id
	}
	return ev
}

func (f *fixture) text(chat int64, text string) im.Event {
	ev := f.event(chat, im.EventMessage)
	ev.Text = text
	return ev
}

// quoting is a long-press reply on card (its platform ID).
func (f *fixture) quoting(chat, card int64, text string) im.Event {
	ev := f.text(chat, text)
	ev.QuotedID = platformID(card)
	return ev
}

func (f *fixture) button(chat int64, cb im.Callback) im.Event {
	ev := f.event(chat, im.EventCallback)
	ev.Callback = &cb
	return ev
}

// send passes ev through the adapter's gate and hands it to the scheduler.
func (f *fixture) send(ev im.Event) im.Event {
	f.t.Helper()
	if !f.gate.Admit(f.binding(chatOf(ev)), &ev) {
		f.t.Fatalf("event %+v not admitted", ev)
	}
	if err := f.s.Handle(f.ctx, ev); err != nil {
		f.t.Fatalf("handle %+v: %v", ev, err)
	}
	return ev
}

func chatOf(ev im.Event) int64 {
	if ev.ChatID == "chat-b" {
		return chatB
	}
	return chatA
}

// started waits for the next run of executor e.
func (f *fixture) started(e task.Executor) *live {
	f.t.Helper()
	select {
	case l := <-f.exec[e].starts:
		return l
	case <-time.After(20 * time.Second):
		f.t.Fatalf("no %s run started", e)
		return nil
	}
}

// eventually polls cond until it holds.
func (f *fixture) eventually(what string, cond func() bool) {
	f.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	f.t.Fatalf("timed out waiting for %s", what)
}

// roundState is state[/reason] of round id.
func (f *fixture) roundState(id int64) string {
	return f.str(`SELECT state || COALESCE('/' || reason, '') FROM round WHERE id=?`, id)
}

func (f *fixture) waitRound(id int64, want string) {
	f.t.Helper()
	f.eventually(fmt.Sprintf("round %d %s (now %s)", id, want, f.roundState(id)), func() bool { return f.roundState(id) == want })
}

// lastRound is the newest round of the chat's tasks.
func (f *fixture) lastRound(chat int64) int64 {
	var id int64
	f.db.QueryRow(`SELECT COALESCE(MAX(r.id), 0) FROM round r JOIN task t ON t.id = r.task_id WHERE t.binding_id=?`, chat).Scan(&id)
	return id
}

func (f *fixture) taskOf(round int64) task.TaskInfo {
	f.t.Helper()
	var id int64
	if err := f.db.QueryRow(`SELECT task_id FROM round WHERE id=?`, round).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	t, err := f.store.Task(f.ctx, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return t
}

// cardOf is the task card of round id.
func (f *fixture) cardOf(round int64) int64 {
	f.t.Helper()
	var id sql.NullInt64
	f.eventually(fmt.Sprintf("card of round %d", round), func() bool {
		f.db.QueryRow(`SELECT card_id FROM round WHERE id=?`, round).Scan(&id)
		return id.Valid
	})
	return id.Int64
}

// pendingApproval waits for the pending approval of task id.
func (f *fixture) pendingApproval(taskID int64) task.ApprovalInfo {
	f.t.Helper()
	var a task.ApprovalInfo
	f.eventually(fmt.Sprintf("an approval of task %d", taskID), func() bool {
		id, err := f.store.PendingApprovalOf(f.ctx, taskID)
		if err != nil || id == 0 {
			return false
		}
		a, err = f.store.Approval(f.ctx, id)
		return err == nil && a.CardID != 0
	})
	return a
}

func (f *fixture) lastReply() Reply {
	f.t.Helper()
	rs := f.rec.replies()
	if len(rs) == 0 {
		f.t.Fatal("no reply")
	}
	return rs[len(rs)-1]
}

func (f *fixture) tasks() int  { return f.count(`SELECT COUNT(*) FROM task`) }
func (f *fixture) rounds() int { return f.count(`SELECT COUNT(*) FROM round`) }

// idle waits until no run is executing.
func (f *fixture) idle() {
	f.t.Helper()
	f.eventually("no run executing", func() bool {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		return len(f.s.runs) == 0
	})
}

// dump lists the intents, for failure messages.
func (r *recorder) dump() string {
	s := ""
	for _, n := range r.intents() {
		switch c := n.(type) {
		case TaskCard:
			s += fmt.Sprintf("TaskCard round=%d state=%s reason=%s err=%s\n", c.RoundID, c.State, c.Reason, c.ErrorCode)
		case Reply:
			s += fmt.Sprintf("Reply %s #%d %s\n", c.Kind, c.Number, c.Reason)
		default:
			s += fmt.Sprintf("%T\n", n)
		}
	}
	return s
}

// endCard waits for the card that shows round id ended.
func (f *fixture) endCard(round int64) TaskCard {
	f.t.Helper()
	var c TaskCard
	f.eventually(fmt.Sprintf("the final card of round %d", round), func() bool {
		for _, tc := range f.rec.taskCards(round) {
			if tc.State == CardDone || tc.State == CardNotDone || tc.State == CardNeedsOwner {
				c = tc
				return true
			}
		}
		return false
	})
	return c
}
