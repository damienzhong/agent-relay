package dingtalksetup

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/im/dingtalk/dingtalktest"
	"agentrelay/internal/secret"
	"agentrelay/internal/setup"
	"agentrelay/internal/store"
	"agentrelay/internal/task"
)

// Synthetic identities.
const (
	clientA = "dingsyntheticclienta"
	secretA = "synthetic-client-secret-a-0001"
	corpA   = "dingcorpsynthetic01"
	staffA  = "staff-owner-7f3a91"
	convA   = "cidOwnerSyntheticA=="
	botA    = "$:LWCP_v1:$botSynthetic/A+x=="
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
	if v == "locked" {
		return "", secret.ErrAccessDenied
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

func (k *keychain) get(ref string) (string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.items[ref]
	return v, ok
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

// fx: a database, a fake DingTalk accepting clientA, the real Channel and
// card Notifier on it, and the Provider. The scheduler side records what
// the gate admits.
type fx struct {
	t     *testing.T
	ctx   context.Context
	db    *sql.DB
	srv   *dingtalktest.Server
	kc    *keychain
	ch    *dingtalk.Channel
	n     *card.Notifier
	p     *Provider
	clock *clock
	state string

	mu       sync.Mutex
	events   []im.Event
	revealed [][]string
	noReveal bool
}

func newFx(t *testing.T) *fx {
	t.Helper()
	f := &fx{t: t, kc: &keychain{items: map[string]string{}}, clock: &clock{t: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f.ctx = ctx
	dir := t.TempDir()
	f.state = filepath.Join(dir, "dingtalk-setup.json")
	var err error
	if f.db, err = store.Open(filepath.Join(dir, "relay.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Close() })
	f.exec(`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, updated_at) VALUES (1, 'codex', '/synthetic/codex', '0.174.0', '/synthetic/codex-home', 0)`)
	f.srv = dingtalktest.New(t, clientA, secretA)
	f.ch, err = dingtalk.New(dingtalk.Config{DB: f.db, Secrets: f.kc, BaseURL: f.srv.URL, OAPIURL: f.srv.URL,
		Latest: func(ctx context.Context, id string) (im.Card, error) { return f.n.Latest(ctx, id) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.ch.Close)
	f.n, err = card.New(card.Config{DB: f.db, Store: task.New(f.db, time.Now), Location: time.UTC,
		Outbound: func(id im.ID) im.Outbound {
			if id == dingtalk.ID {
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
	cfg := Config{Channel: f.ch, DB: f.db, Secrets: f.kc, Cards: f.n, StateFile: f.state, Location: time.UTC, Now: f.clock.Now}
	if !f.noReveal {
		cfg.RevealAssets = func(_ context.Context, paths []string) error {
			f.mu.Lock()
			f.revealed = append(f.revealed, paths)
			f.mu.Unlock()
			return nil
		}
	}
	p, err := New(cfg)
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
	f.t.Fatalf("no step %s", id)
	return setup.ChannelStep{}
}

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
func (f *fx) codeText() string {
	f.t.Helper()
	d, _ := f.step(stepCode).Data.(map[string]any)
	s, _ := d["code"].(string)
	if len(s) != 7 || strings.Contains(s, codeWord) || strings.Contains(s, " ") {
		f.t.Fatalf("no code: %v", f.step(stepCode).Data)
	}
	return s
}

func (f *fx) push(m dingtalktest.Message) {
	f.t.Helper()
	code, err := f.srv.Push(clientA, m.JSON())
	if err != nil || code != 200 {
		f.t.Fatalf("push: %d %v", code, err)
	}
}

func (f *fx) admitted() []im.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]im.Event(nil), f.events...)
}

// ownerMsg is a private text message of the owner to clientA's robot.
func ownerMsg(id, text string) dingtalktest.Message {
	return dingtalktest.Message{ConversationID: convA, ConversationType: "1", ChatbotCorpID: corpA, ChatbotUserID: botA,
		MsgID: id, SenderNick: "合成昵称", SenderStaffID: staffA, SenderCorpID: corpA, SenderID: "$:LWCP_v1:$senderSynthetic",
		RobotCode: clientA, SessionWebhook: "https://oapi.dingtalk.com/robot/sendBySession?session=synthetic-webhook-9c1e",
		CreateAt: 1765098000000, Text: text}
}

// configure takes the steps up to accepted credentials and an online
// connection.
func (f *fx) configure() {
	f.t.Helper()
	if err := f.p.Act(f.ctx, stepPerm, "perm_yes"); err != nil {
		f.t.Fatal(err)
	}
	f.kc.Set(dingtalk.KeychainService, pendingAccount, secretA)
	r, err := f.p.Submit(f.ctx, stepCred, map[string]string{"client_id": clientA}, map[string]string{"client_secret": "••••0001"})
	if err != nil || !r.Passed() {
		f.t.Fatalf("submit: %v %s", err, show(r))
	}
}

// bind stores the candidate as setup does on 「是我」 (a binding row and a
// draft line) and calls Bound.
func (f *fx) bind() int64 {
	f.t.Helper()
	c, err := f.p.Candidate(f.ctx)
	if err != nil || c == nil {
		f.t.Fatalf("candidate %v %v", c, err)
	}
	b := c.Binding
	id := f.exec(`INSERT INTO binding (channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, card_template_id, created_at)
		VALUES ('dingtalk', ?, ?, ?, ?, ?, ?, ?, 0)`, b.Platform, b.AppID, b.KeychainRef, b.TenantID, b.OwnerUserID, b.OwnerChatID, b.CardTemplateID)
	f.exec(`INSERT INTO setup_profile (binding_id, executor_profile_id, effective, line_state, updated_at) VALUES (?, 1, 0, 'draft', 0)`, id)
	if err := f.p.Bound(f.ctx, id); err != nil {
		f.t.Fatal(err)
	}
	return id
}
