package card

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/store"
	"agentrelay/internal/task"
)

// fakeClock moves only when a test advances it.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	c    *fakeClock
	at   time.Time
	ch   chan time.Time
	done bool
}

func newClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 7, 14, 30, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) NewTimer(d time.Duration) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, at: c.now.Add(d), ch: make(chan time.Time, 1)}
	if d <= 0 {
		t.done = true
		t.ch <- c.now
		return t
	}
	c.timers = append(c.timers, t)
	return t
}

func (t *fakeTimer) C() <-chan time.Time { return t.ch }
func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := !t.done
	t.done = true
	return was
}

// Advance moves the clock and fires the timers that are due.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	keep := c.timers[:0]
	for _, t := range c.timers {
		switch {
		case t.done:
		case !t.at.After(c.now):
			t.done = true
			t.ch <- c.now
		default:
			keep = append(keep, t)
		}
	}
	c.timers = keep
}

// call is one request the fake sender got.
type call struct {
	op      string // send_card, update_card or send_text
	at      time.Time
	chatID  string
	replyTo string
	key     string
	ref     im.MessageRef
	card    im.Card
	text    string
	err     error
}

// fakeOut is a channel's sender. Lark-like: a send returns a new message
// ID, the same key returns the same message; DingTalk-like: the card's ID
// is its key. fail, when set, decides each request's error.
type fakeOut struct {
	mu    sync.Mutex
	ch    im.ID
	clock *fakeClock
	calls []call
	seq   int
	keys  map[string]string
	fail  func(c call, attempt int) error
	tries map[string]int
}

func newOut(ch im.ID, clock *fakeClock) *fakeOut {
	return &fakeOut{ch: ch, clock: clock, keys: map[string]string{}, tries: map[string]int{}}
}

func (f *fakeOut) record(c call) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c.at = f.clock.Now()
	f.tries[c.op]++
	if f.fail != nil && c.err == nil {
		c.err = f.fail(c, f.tries[c.op])
	}
	f.calls = append(f.calls, c)
	return c.err
}

func (f *fakeOut) SendText(_ context.Context, m im.TextMessage) (im.MessageRef, error) {
	f.mu.Lock()
	f.seq++
	ref := im.MessageRef{Channel: f.ch, ID: fmt.Sprintf("%s-text-%d", f.ch, f.seq)}
	f.mu.Unlock()
	if err := f.record(call{op: "send_text", chatID: m.ChatID, replyTo: m.ReplyTo, key: m.Key, text: m.Text, ref: ref}); err != nil {
		return im.MessageRef{}, err
	}
	return ref, nil
}

func (f *fakeOut) SendCard(_ context.Context, m im.CardMessage) (im.MessageRef, error) {
	f.mu.Lock()
	id := f.keys[m.Key]
	if f.ch == DingTalk {
		id = m.Key
	} else if id == "" {
		f.seq++
		id = fmt.Sprintf("om_%d", f.seq)
	}
	f.mu.Unlock()
	ref := im.MessageRef{Channel: f.ch, ID: id}
	err := f.record(call{op: "send_card", chatID: m.ChatID, replyTo: m.ReplyTo, key: m.Key, card: m.Card, ref: ref})
	if err == nil || isUnsure(err) {
		f.mu.Lock()
		f.keys[m.Key] = id // an unsure send may still have created the card
		f.mu.Unlock()
	}
	if err != nil {
		return im.MessageRef{}, err
	}
	return ref, nil
}

func (f *fakeOut) UpdateCard(_ context.Context, ref im.MessageRef, c im.Card) error {
	f.mu.Lock()
	known := false
	for _, id := range f.keys {
		known = known || id == ref.ID
	}
	f.mu.Unlock()
	if !known {
		f.record(call{op: "update_card", ref: ref, card: c, err: errUnknownCard})
		return errUnknownCard
	}
	return f.record(call{op: "update_card", ref: ref, card: c})
}

var errUnknownCard = fmt.Errorf("synthetic: no such card")

func (f *fakeOut) snapshot() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

// ok are the requests that succeeded.
func (f *fakeOut) ok() []call {
	var out []call
	for _, c := range f.snapshot() {
		if c.err == nil {
			out = append(out, c)
		}
	}
	return out
}

type unsureErr struct{}

func (unsureErr) Error() string { return "synthetic: connection reset" }

func isUnsure(err error) bool { _, ok := err.(unsureErr); return ok }

type permanentErr struct{}

func (permanentErr) Error() string   { return "synthetic: rejected" }
func (permanentErr) Permanent() bool { return true }

type tooOldErr struct{}

func (tooOldErr) Error() string { return "synthetic: 230031" }
func (tooOldErr) TooOld() bool  { return true }

// fixture: a database with binding 1 (chat-a) and one task per test that
// needs it, a Notifier on fake senders for both channels and a fake clock.
type fixture struct {
	t      *testing.T
	ctx    context.Context
	cancel context.CancelFunc
	db     *sql.DB
	store  *task.Store
	clock  *fakeClock
	outs   map[im.ID]*fakeOut
	// sendsFiles makes a channel's sender an im.Files (filesOut).
	sendsFiles map[im.ID]bool
	n          *Notifier
	secrets    []string
	files      Files
	running    chan error
	seq        int64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, clock: newClock(), outs: map[im.ID]*fakeOut{}, sendsFiles: map[im.ID]bool{}}
	f.outs[Lark] = newOut(Lark, f.clock)
	f.outs[DingTalk] = newOut(DingTalk, f.clock)
	var err error
	f.db, err = store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Close() })
	f.store = task.New(f.db, f.clock.Now)
	f.exec(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
		VALUES (1, 'lark', 'synthetic', 'app-a', 'kc-a', 'owner-a', 'chat-a', 0),
		       (2, 'dingtalk', 'synthetic', 'app-b', 'kc-b', 'owner-b', 'chat-b', 0)`)
	f.exec(`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
		VALUES (1, 'kiro', '工作资料', '', 'plain', 'plain', '', 0), (2, 'kiro', 'repo', '', 'plain', 'plain', '', 0)`)
	f.exec(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, added_at)
		VALUES (1, 0, '/synthetic/notes', 'plain', NULL, 0), (2, 0, '/synthetic/repo', 'git', 'main', 0)`)
	f.start()
	return f
}

// start runs a Notifier on the fixture's database.
func (f *fixture) start() {
	f.t.Helper()
	n, err := New(Config{DB: f.db, Store: f.store, Clock: f.clock, Location: time.UTC, Files: f.files,
		Outbound: func(ch im.ID) im.Outbound {
			if f.sendsFiles[ch] {
				return filesOut{f.outs[ch]}
			}
			return f.outs[ch]
		},
		Secrets: func() []string { return f.secrets },
		Logf:    func(string, ...any) {}})
	if err != nil {
		f.t.Fatal(err)
	}
	f.n = n
	ctx, cancel := context.WithCancel(context.Background())
	f.ctx, f.cancel = ctx, cancel
	f.running = make(chan error, 1)
	go func() { f.running <- n.Run(ctx) }()
	f.t.Cleanup(f.stop)
}

// stop ends Run, as a restart of the background process does.
func (f *fixture) stop() {
	if f.cancel == nil {
		return
	}
	f.cancel()
	<-f.running
	f.cancel = nil
}

// restart stops the Notifier and runs a new one on the same database.
func (f *fixture) restart() {
	f.t.Helper()
	f.stop()
	f.start()
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRow(q, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return n
}

// newTask inserts task number n on binding b (1 Lark, 2 DingTalk) in
// workspace ws with one round, and its task card; it returns the task,
// round and card IDs.
func (f *fixture) newTask(b, n, ws int64, exec string) (taskID, roundID, cardID int64) {
	f.t.Helper()
	ch := "lark"
	if b == 2 {
		ch = "dingtalk"
	}
	res, err := f.db.Exec(`INSERT INTO task (number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id,
		source, last_activity_at, created_at) VALUES (?, ?, ?, 1, ?, 1, ?, 'message', 0, 0)`, n, ch, b, exec, ws)
	if err != nil {
		f.t.Fatal(err)
	}
	taskID, _ = res.LastInsertId()
	roundID = f.newRound(taskID)
	cardID, err = f.store.RegisterCard(context.Background(), task.CardInput{Kind: task.CardTask, TaskID: taskID, RoundID: roundID,
		Channel: ch, ChatID: chatOf(b)})
	if err != nil {
		f.t.Fatal(err)
	}
	return taskID, roundID, cardID
}

func (f *fixture) newRound(taskID int64) int64 {
	f.t.Helper()
	res, err := f.db.Exec(`INSERT INTO round (task_id, kind, state, created_at) VALUES (?, 'initial', 'done', 0)`, taskID)
	if err != nil {
		f.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// card inserts a card row of kind on binding b's chat.
func (f *fixture) card(b int64, kind string, taskID int64) int64 {
	f.t.Helper()
	ch := "lark"
	if b == 2 {
		ch = "dingtalk"
	}
	res, err := f.db.Exec(`INSERT INTO card (channel, kind, task_id, chat_id, updated_at) VALUES (?, ?, NULLIF(?, 0), ?, 0)`,
		ch, kind, taskID, chatOf(b))
	if err != nil {
		f.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func chatOf(b int64) string {
	if b == 2 {
		return "chat-b"
	}
	return "chat-a"
}

func chatFor(b int64) scheduler.Chat {
	if b == 2 {
		return scheduler.Chat{BindingID: 2, Channel: DingTalk, ChatID: "chat-b"}
	}
	return scheduler.Chat{BindingID: 1, Channel: Lark, ChatID: "chat-a"}
}

// settle waits until the Notifier has nothing to do before the clock
// moves.
func (f *fixture) settle() {
	f.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for streak := 0; streak < 3; {
		if time.Now().After(deadline) {
			f.n.mu.Lock()
			state := fmt.Sprintf("idle %v, queue %d, inflight %d, next %v, now %v", f.n.idle, len(f.n.queue), f.n.inflight, f.n.next, f.clock.Now())
			f.n.mu.Unlock()
			f.t.Fatal("the notifier did not settle: " + state)
		}
		time.Sleep(time.Millisecond)
		if f.n.settled() {
			streak++
		} else {
			streak = 0
		}
	}
}

// notify hands intents to the Notifier and waits for it to settle.
func (f *fixture) notify(ins ...scheduler.Intent) {
	f.t.Helper()
	for _, in := range ins {
		f.n.Notify(context.Background(), in)
	}
	f.settle()
}

// advance moves the clock in steps, settling after each.
func (f *fixture) advance(d, step time.Duration) {
	f.t.Helper()
	for moved := time.Duration(0); moved < d; moved += step {
		f.clock.Advance(step)
		f.settle()
	}
}

func (f *fixture) row(id int64) cardRow {
	f.t.Helper()
	r, err := loadCard(context.Background(), f.db, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// texts are every string a call put on the platform.
func (c call) texts() []string {
	out := []string{c.text, c.card.Title, c.card.Subtitle, c.card.Body, c.card.Footer}
	for _, b := range c.card.Buttons {
		out = append(out, b.Text, b.Callback.ID, b.Callback.Option)
	}
	for _, r := range c.card.Rows {
		out = append(out, r.Text, r.Note)
		if r.Button != nil {
			out = append(out, r.Button.Text, r.Button.Callback.ID)
		}
	}
	return out
}

// decode undoes the entity escapes of Lark markdown, so a check sees what
// the owner reads.
func decode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '&' && i+2 < len(s) && s[i+1] == '#' {
			if j := strings.IndexByte(s[i:], ';'); j > 2 {
				var r int
				if _, err := fmt.Sscanf(s[i+2:i+j], "%d", &r); err == nil {
					b.WriteRune(rune(r))
					i += j + 1
					continue
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// filesOut is a sender that also sends files (im.Files): a send is a
// send_file call with the file's name in text and its content in card.Body.
type filesOut struct{ *fakeOut }

func (f filesOut) Download(context.Context, im.FileRequest) (io.ReadCloser, error) {
	return nil, im.ErrFileUnavailable
}

func (f filesOut) SendFile(_ context.Context, m im.FileMessage) (im.MessageRef, error) {
	f.mu.Lock()
	f.seq++
	ref := im.MessageRef{Channel: f.ch, ID: fmt.Sprintf("%s-file-%d", f.ch, f.seq)}
	f.mu.Unlock()
	if err := f.record(call{op: "send_file", chatID: m.ChatID, replyTo: m.ReplyTo, text: m.Name, card: im.Card{Body: string(m.Data)}, ref: ref}); err != nil {
		return im.MessageRef{}, err
	}
	return ref, nil
}
