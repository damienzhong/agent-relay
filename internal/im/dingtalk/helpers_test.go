package dingtalk

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/im/dingtalk/dingtalktest"
	"agentrelay/internal/secret"
	"agentrelay/internal/store"
)

// Synthetic identities. The chatbotUserId has a "/" on purpose: AppID
// splits at the first one.
const (
	clientA = "dingsyntheticclienta"
	secretA = "synthetic-client-secret-a-0001"
	corpA   = "dingcorpsynthetic01"
	staffA  = "staff-owner-7f3a91"
	convA   = "cidOwnerSyntheticA=="
	botA    = "$:LWCP_v1:$botSynthetic/A+x=="
)

// fakeKeychain is a synthetic keychain.
type fakeKeychain struct {
	mu    sync.Mutex
	items map[string]string
}

func newKeychain() *fakeKeychain { return &fakeKeychain{items: map[string]string{}} }

func (k *fakeKeychain) Get(service, account string) (string, error) {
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

// fakeClock is a settable clock.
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

// logs collects what the channel logs.
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) Logf(format string, args ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
	l.mu.Unlock()
}

func (l *logs) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// fixture is a database with the owner's effective DingTalk line (binding
// 7), a fake platform accepting clientA, and a Channel on them.
type fixture struct {
	t     *testing.T
	db    *sql.DB
	srv   *dingtalktest.Server
	kc    *fakeKeychain
	clock *fakeClock
	log   *logs
	ch    *Channel

	mu          sync.Mutex
	events      []im.Event
	reconnects  int
	onReconnect func()
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, kc: newKeychain(), clock: &fakeClock{t: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)}, log: &logs{}}
	var err error
	f.db, err = store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Close() })
	f.exec(`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, updated_at) VALUES (1, 'codex', '/synthetic/codex', '0.174.0', '/synthetic/codex-home', 0)`)
	f.exec(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, created_at)
		VALUES (7, 'dingtalk', 'dingtalk', ?, ?, ?, ?, ?, 0)`, AppID(clientA, botA), SecretRef(clientA), corpA, staffA, convA)
	f.exec(`INSERT INTO setup_profile (binding_id, executor_profile_id, effective, line_state, updated_at) VALUES (7, 1, 1, 'active', 0)`)
	f.kc.items[SecretRef(clientA)] = secretA
	f.srv = dingtalktest.New(t, clientA, secretA)
	f.ch, err = New(Config{DB: f.db, Secrets: f.kc, BaseURL: f.srv.URL, OAPIURL: f.srv.URL, Now: f.clock.Now, Logf: f.log.Logf,
		Reconnected: func() {
			f.mu.Lock()
			f.reconnects++
			h := f.onReconnect
			f.mu.Unlock()
			if h != nil {
				h()
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.ch.Close)
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

// receive runs Receive with a handler that records the events, and waits
// for the connection.
func (f *fixture) receive() {
	f.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- f.ch.Receive(ctx, func(ev im.Event) {
			f.mu.Lock()
			f.events = append(f.events, ev)
			f.mu.Unlock()
		})
	}()
	f.t.Cleanup(func() {
		cancel()
		<-done
	})
	f.waitFor("the connection online", func() bool { return f.ch.Status(clientA).Online() && f.srv.Conns(clientA) == 1 })
}

// waitFor polls cond for up to 20 seconds.
func (f *fixture) waitFor(what string, cond func() bool) {
	f.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *fixture) got() []im.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]im.Event(nil), f.events...)
}

func (f *fixture) reconnected() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reconnects
}

// push delivers a message and fails unless the client acknowledged it.
func (f *fixture) push(m dingtalktest.Message) {
	f.t.Helper()
	code, err := f.srv.Push(clientA, m.JSON())
	if err != nil || code != 200 {
		f.t.Fatalf("push: code %d, %v", code, err)
	}
}

// ownerMsg is a private text message of the owner.
func ownerMsg(id, text string) dingtalktest.Message {
	return dingtalktest.Message{ConversationID: convA, ConversationType: "1", ChatbotCorpID: corpA, ChatbotUserID: botA,
		MsgID: id, SenderNick: "合成昵称", SenderStaffID: staffA, SenderCorpID: corpA, SenderID: "$:LWCP_v1:$senderSynthetic",
		RobotCode: clientA, SessionWebhook: "https://oapi.dingtalk.com/robot/sendBySession?session=synthetic-webhook-9c1e",
		CreateAt: 1765098000000, Text: text}
}

// fastTimers shortens the connection's timing for a test.
func fastTimers(t *testing.T) {
	t.Helper()
	old := [...]time.Duration{retryFirst, retryMax, idleCheck, idleNoPing, idleMin, closeGrace}
	retryFirst, retryMax, idleCheck, idleNoPing, idleMin, closeGrace = 50*time.Millisecond, 200*time.Millisecond,
		10*time.Millisecond, 1500*time.Millisecond, 150*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() {
		retryFirst, retryMax, idleCheck, idleNoPing, idleMin, closeGrace = old[0], old[1], old[2], old[3], old[4], old[5]
	})
}
