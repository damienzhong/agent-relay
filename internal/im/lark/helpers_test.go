package lark

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/secret"
	"agentrelay/internal/store"
)

// fakeKeychain is a synthetic keychain.
type fakeKeychain struct {
	mu    sync.Mutex
	items map[string]string
	gets  int
}

func newKeychain() *fakeKeychain { return &fakeKeychain{items: map[string]string{}} }

func (k *fakeKeychain) Get(service, account string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.gets++
	v, ok := k.items[service+"/"+account]
	if !ok {
		return "", secret.ErrNotFound
	}
	if v == "locked" {
		return "", secret.ErrAccessDenied
	}
	return v, nil
}

func (k *fakeKeychain) Set(service, account, value string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.items[service+"/"+account] = value
	return nil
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

// fixture is a database with the owner's effective Lark line (binding 7),
// a fake platform accepting appA, and a Channel on them.
type fixture struct {
	t     *testing.T
	db    *sql.DB
	srv   *larktest.Server
	kc    *fakeKeychain
	clock *fakeClock
	ch    *Channel

	mu         sync.Mutex
	events     []im.Event
	latest     map[string]im.Card // platform message → what Latest answers
	onEvent    func(im.Event)
	reconnects int
	cancel     context.CancelFunc
	done       chan error
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, kc: newKeychain(), clock: &fakeClock{t: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)}, latest: map[string]im.Card{}}
	var err error
	f.db, err = store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Close() })
	f.exec(`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, updated_at) VALUES (1, 'kiro', '/synthetic/kiro-cli', '3.8.2', '/synthetic/kiro-home', 0)`)
	f.exec(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, created_at)
		VALUES (7, 'lark', 'larksuite', ?, ?, ?, ?, ?, 0)`, appA, SecretRef(appA), tenantA, owner, chatA)
	f.exec(`INSERT INTO setup_profile (binding_id, executor_profile_id, effective, line_state, updated_at) VALUES (7, 1, 1, 'active', 0)`)
	f.kc.items[SecretRef(appA)] = secretA
	f.srv = larktest.New(t, appA, secretA)
	f.ch, err = New(Config{DB: f.db, Secrets: f.kc, BaseURL: f.srv.URL, Now: f.clock.Now,
		Reconnected: func() {
			f.mu.Lock()
			f.reconnects++
			f.mu.Unlock()
		},
		Latest: func(_ context.Context, id string) (im.Card, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			c, ok := f.latest[id]
			if !ok {
				return im.Card{}, errors.New("unknown card")
			}
			return c, nil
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

// receive runs Receive with a handler that records the events.
func (f *fixture) receive() {
	f.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel, f.done = cancel, make(chan error, 1)
	go func() {
		f.done <- f.ch.Receive(ctx, func(ev im.Event) {
			f.mu.Lock()
			f.events = append(f.events, ev)
			h := f.onEvent
			f.mu.Unlock()
			if h != nil {
				h(ev)
			}
		})
	}()
	f.t.Cleanup(func() {
		cancel()
		<-f.done
	})
	if err := f.srv.WaitOnline(appA); err != nil {
		f.t.Fatal(err)
	}
	f.waitFor("the channel online", func() bool { return f.ch.Status(appA).Online() })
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

// push sends an event and fails unless the client answered 200.
func (f *fixture) push(payload []byte) []byte {
	f.t.Helper()
	code, data, err := f.srv.Push(appA, payload)
	if err != nil || code != 200 {
		f.t.Fatalf("push: code %d, %v", code, err)
	}
	return data
}

// answer decodes a callback's answer.
type answerJSON struct {
	Toast *struct {
		Type    string `json:"type"`
		Content string `json:"content"`
	} `json:"toast"`
	Card *struct {
		Type string `json:"type"`
		Data struct {
			Schema string `json:"schema"`
			Config struct {
				UpdateMulti bool `json:"update_multi"`
			} `json:"config"`
			Header struct {
				Title struct {
					Content string `json:"content"`
				} `json:"title"`
			} `json:"header"`
		} `json:"data"`
	} `json:"card"`
}

func decodeAnswer(t *testing.T, data []byte) answerJSON {
	t.Helper()
	var a answerJSON
	if err := json.Unmarshal(data, &a); err != nil {
		t.Fatalf("answer %s: %v", data, err)
	}
	return a
}
