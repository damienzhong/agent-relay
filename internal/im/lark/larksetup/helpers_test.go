package larksetup

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/im/lark"
	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/secret"
	"agentrelay/internal/setup"
	"agentrelay/internal/store"
	"agentrelay/internal/task"
)

// Synthetic identities.
const (
	appA    = "cli_synthetic_scan_a"
	secretA = "synthetic-app-secret-a-0001"
	tenantA = "tenant_synthetic_a"
	owner   = "ou_owner_synthetic_7f3a91"
	chatA   = "oc_owner_chat_synthetic"
)

type keychain struct {
	mu    sync.Mutex
	items map[string]string
}

func (k *keychain) Get(service, account string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.items[service+"/"+account]
	if !ok {
		return "", secret.ErrNotFound
	}
	return v, nil
}

func (k *keychain) Set(service, account, value string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.items[service+"/"+account] = value
	return nil
}

func (k *keychain) Delete(service, account string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.items, service+"/"+account)
	return nil
}

func (k *keychain) get(ref string) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.items[ref]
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

// fx: a database, a fake Lark (API, long connection and accounts domain)
// accepting appA, the real Channel and card Notifier on it, and the
// Provider. The scheduler side records what the gate admits.
type fx struct {
	t     *testing.T
	ctx   context.Context
	db    *sql.DB
	srv   *larktest.Server
	kc    *keychain
	ch    *lark.Channel
	n     *card.Notifier
	p     *Provider
	clock *clock
	state string

	mu     sync.Mutex
	menu   bool
	events []im.Event
}

func newFx(t *testing.T) *fx {
	t.Helper()
	f := &fx{t: t, kc: &keychain{items: map[string]string{}}, clock: &clock{t: time.Now()}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f.ctx = ctx
	dir := t.TempDir()
	f.state = filepath.Join(dir, "lark-setup.json")
	var err error
	if f.db, err = store.Open(filepath.Join(dir, "relay.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Close() })
	f.exec(`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, updated_at) VALUES (1, 'kiro', '/synthetic/kiro-cli', '3.8.2', '/synthetic/kiro-home', 0)`)
	f.srv = larktest.New(t, appA, secretA)
	f.ch, err = lark.New(lark.Config{DB: f.db, Secrets: f.kc, BaseURL: f.srv.URL,
		Latest: func(ctx context.Context, id string) (im.Card, error) { return f.n.Latest(ctx, id) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.ch.Close)
	f.n, err = card.New(card.Config{DB: f.db, Store: task.New(f.db, time.Now), Location: time.UTC,
		Outbound: func(id im.ID) im.Outbound {
			if id == lark.ID {
				return f.ch
			}
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- f.n.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	recv := make(chan error, 1)
	go func() {
		recv <- f.ch.Receive(ctx, func(ev im.Event) {
			f.mu.Lock()
			f.events = append(f.events, ev)
			f.mu.Unlock()
		})
	}()
	t.Cleanup(func() { cancel(); <-recv })
	f.start()
	return f
}

// start makes the Provider (again, as after a restart).
func (f *fx) start() {
	f.t.Helper()
	if f.p != nil {
		f.p.Close()
	}
	p, err := New(Config{Channel: f.ch, DB: f.db, Secrets: f.kc, Cards: f.n, StateFile: f.state, AccountsURL: f.srv.URL, BootstrapURL: f.srv.URL, ConfirmPage: f.srv.URL + "/page/cli",
		Location: time.UTC, Now: f.clock.Now, MenuEnabled: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.menu
		}})
	if err != nil {
		f.t.Fatal(err)
	}
	f.p = p
	f.t.Cleanup(p.Close)
}

func (f *fx) exec(q string, args ...any) int64 {
	f.t.Helper()
	res, err := f.db.Exec(q, args...)
	if err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *fx) check(step string) setup.Result {
	f.t.Helper()
	r, err := f.p.Check(f.ctx, step)
	if err != nil {
		f.t.Fatalf("check %s: %v", step, err)
	}
	return r
}

// until runs the step's check until cond holds (the page's 3-second
// recheck, faster).
func (f *fx) until(step string, cond func(setup.Result) bool) setup.Result {
	f.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		r := f.check(step)
		if cond(r) {
			return r
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("%s: last result %s", step, show(r))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// newScanFx is newFx switched from the default 创建或选择应用 to the scan.
func newScanFx(t *testing.T) *fx {
	t.Helper()
	f := newFx(t)
	if err := f.p.Act(f.ctx, stepApp, "scan"); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fx) step(id string) setup.ChannelStep {
	f.t.Helper()
	steps, err := f.p.Steps(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, s := range steps {
		if s.ID == id {
			return s
		}
	}
	f.t.Fatalf("no step %s in %v", id, ids(steps))
	return setup.ChannelStep{}
}

func ids(steps []setup.ChannelStep) []string {
	var out []string
	for _, s := range steps {
		out = append(out, s.ID)
	}
	return out
}

// item returns the result's item id.
func item(r setup.Result, id string) setup.Item {
	for _, it := range r.Items {
		if it.ID == id {
			return it
		}
	}
	return setup.Item{}
}

func show(r setup.Result) string {
	var b strings.Builder
	for _, it := range r.Items {
		b.WriteString(it.ID + "=" + string(it.Status))
		if it.Code != "" {
			b.WriteString("(" + it.Code + ")")
		}
		b.WriteString(" ")
	}
	return b.String()
}

func passed(r setup.Result) bool { return r.Passed() }

// waitFor polls cond.
func (f *fx) waitFor(what string, cond func() bool) {
	f.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// codeText is the binding step's code message: the code alone, no word in
// front of it (the page cannot say whether the word is to be sent).
func (f *fx) codeText(step string) string {
	f.t.Helper()
	d, _ := f.step(step).Data.(map[string]any)
	s, _ := d["code"].(string)
	if len(s) != 7 || strings.Contains(s, "验证") || strings.Contains(s, " ") {
		f.t.Fatalf("no code on %s: %v", step, f.step(step).Data)
	}
	return s
}

func (f *fx) push(app string, payload []byte) []byte {
	f.t.Helper()
	code, data, err := f.srv.Push(app, payload)
	if err != nil || code != 200 {
		f.t.Fatalf("push: %d %v", code, err)
	}
	return data
}

func (f *fx) admitted() []im.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]im.Event(nil), f.events...)
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// configureExisting takes the existing-app path up to accepted
// credentials and an online connection.
func (f *fx) configureExisting() {
	f.t.Helper()
	if err := f.p.Act(f.ctx, stepScan, "existing"); err != nil {
		f.t.Fatal(err)
	}
	f.kc.Set(lark.KeychainService, pendingAccount, secretA)
	r, err := f.p.Submit(f.ctx, stepCred, map[string]string{"app_id": appA}, map[string]string{"app_secret": "••••0001"})
	if err != nil || !passed(r) {
		f.t.Fatalf("submit: %v %s", err, show(r))
	}
}
