package devchat

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/setup"
	"agentrelay/internal/store"
	"agentrelay/internal/task"
)

func newRig(t *testing.T) (*Server, func(q string, args ...any) int64) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "agentrelay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	srv, err := New(Config{DB: db, StateFile: filepath.Join(t.TempDir(), "devchat.json")})
	if err != nil {
		t.Fatal(err)
	}
	n, err := card.New(card.Config{DB: db, Store: task.New(db, time.Now), Outbound: func(id im.ID) im.Outbound {
		if a := srv.Adapter(id); a != nil {
			return a
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetCards(n)
	ctx, cancel := context.WithCancel(context.Background())
	go n.Run(ctx)
	go srv.Run(ctx)
	t.Cleanup(cancel)
	exec := func(q string, args ...any) int64 {
		t.Helper()
		res, err := db.Exec(q, args...)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	return srv, exec
}

func post(t *testing.T, srv *Server, path string, body any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := http.Post(srv.URL()+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s: %s %v", path, resp.Status, out)
	}
	return out
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestBindAndVerifyOnTheFormalPath: the setup page's channel steps work on
// this Mac alone. The one-time code from the simulated owner becomes the
// candidate (someone else's does not), 「是我」 sends the welcome text, the
// verification message goes through the gate's identity check, the card
// is sent and updated, and on the Lark style the button turns it 已验通;
// the DingTalk style passes without a button.
func TestBindAndVerifyOnTheFormalPath(t *testing.T) {
	for _, style := range []im.ID{Lark, DingTalk} {
		t.Run(string(style), func(t *testing.T) {
			srv, exec := newRig(t)
			ctx := context.Background()
			p := srv.Provider(style)
			id := Identities[style]
			steps, err := p.Steps(ctx)
			if err != nil || len(steps) != 2 || steps[1].Widget != setup.WidgetBind {
				t.Fatalf("steps %+v, %v", steps, err)
			}
			code := steps[1].Data.(map[string]string)["code"]

			if r := post(t, srv, "/api/send", map[string]any{"channel": style, "text": code, "sender": "intruder"}); r["result"] != ResultSetup {
				t.Fatalf("someone else's code: %v", r)
			}
			if c, _ := p.Candidate(ctx); c != nil {
				t.Fatalf("someone else became the candidate")
			}
			if r, _ := p.Check(ctx, StepCode); r.Passed() || r.Failure() == nil || r.Failure().Code != CodeOtherSender {
				t.Fatalf("check after someone else's code: %+v", r)
			}
			// A fresh code (the page shows a new one after a failure is fixed).
			p.mu.Lock()
			p.code, p.tried = nil, ""
			p.mu.Unlock()
			steps, _ = p.Steps(ctx)
			code = steps[1].Data.(map[string]string)["code"]
			post(t, srv, "/api/send", map[string]any{"channel": style, "text": code})
			c, err := p.Candidate(ctx)
			if err != nil || c == nil || c.Binding.OwnerUserID != id.OwnerID || c.Binding.OwnerChatID != id.ChatID || c.Binding.Platform != Platform {
				t.Fatalf("candidate %+v, %v", c, err)
			}
			bid := exec(`INSERT INTO binding (channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, 0)`, string(style), c.Binding.Platform, c.Binding.AppID, c.Binding.KeychainRef,
				c.Binding.TenantID, c.Binding.OwnerUserID, c.Binding.OwnerChatID)
			exec(`INSERT INTO setup_profile (binding_id, effective, line_state, updated_at) VALUES (?, 0, 'draft', 0)`, bid)
			if err := p.Bound(ctx, bid); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the welcome text", func() bool {
				for _, m := range srv.Messages(style, 0) {
					if m.From == "bot" && m.Kind == "text" && m.ChatID == id.ChatID {
						return true
					}
				}
				return false
			})

			ch, err := p.StartVerify(ctx, bid)
			if err != nil || len(ch.Text) != 4 || strings.Contains(ch.Text, "验通") {
				t.Fatalf("challenge %+v, %v", ch, err)
			}
			post(t, srv, "/api/send", map[string]any{"channel": style, "text": ch.Text})
			const want = 3 // received, sent, updated; on Lark the button waits
			eventually(t, "the card sent and updated", func() bool {
				r, _ := p.VerifyStatus(ctx, bid)
				passed := 0
				for _, it := range r.Items {
					if it.Status == setup.Pass {
						passed++
					}
				}
				return passed == want
			})
			if style == Lark {
				var verify Message
				for _, m := range srv.Messages(style, 0) {
					if m.Kind == "card" && strings.HasPrefix(m.Card.Title, "验通") {
						verify = m
					}
				}
				if r := post(t, srv, "/api/click", map[string]any{"channel": style, "message_id": verify.ID, "button": "收到了"}); r["result"] != ResultSetup {
					t.Fatalf("verification button: %v", r)
				}
				eventually(t, "已验通", func() bool { m, _ := srv.Message(verify.ID); return m.Card.Title == "已验通" })
			}
			r, _ := p.VerifyStatus(ctx, bid)
			if !r.Passed() {
				t.Fatalf("verification %+v", r)
			}
		})
	}
}

// TestAPIRefusesBrowsers: a page in a browser cannot drive the simulated
// owner: requests with an Origin, another Host or a non-JSON body are
// refused.
func TestAPIRefusesBrowsers(t *testing.T) {
	srv, _ := newRig(t)
	for _, c := range []struct {
		name   string
		mod    func(*http.Request)
		status int
	}{
		{"origin", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, http.StatusForbidden},
		{"host", func(r *http.Request) { r.Host = "evil.example:80" }, http.StatusMisdirectedRequest},
		{"form", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, http.StatusUnsupportedMediaType},
	} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL()+"/api/send", strings.NewReader(`{"text":"写 x 1"}`))
		req.Header.Set("Content-Type", "application/json")
		c.mod(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.status {
			t.Errorf("%s: %s, want %d", c.name, resp.Status, c.status)
		}
	}
	if len(srv.Messages("", 0)) != 0 {
		t.Errorf("a refused request made a message")
	}
}

// TestGUIAnswers: the folder panel takes an answer posted while it waits,
// or one given before it opened; cancel is setup.ErrCancelled.
func TestGUIAnswers(t *testing.T) {
	srv, _ := newRig(t)
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	g := srv.GUI()
	post(t, srv, "/api/gui", map[string]any{"path": dir})
	if got, err := g.PickFolder(context.Background()); err != nil || got != dir {
		t.Fatalf("answer given first: %q, %v", got, err)
	}
	done := make(chan string, 1)
	go func() {
		got, _ := g.PickFolder(context.Background())
		done <- got
	}()
	eventually(t, "the waiting panel", func() bool { return len(g.snapshot().Waiting) == 1 })
	post(t, srv, "/api/gui", map[string]any{"path": dir})
	if got := <-done; got != dir {
		t.Fatalf("answer posted while waiting: %q", got)
	}
	post(t, srv, "/api/gui", map[string]any{"cancel": true})
	if _, err := g.PickFolder(context.Background()); err != setup.ErrCancelled {
		t.Fatalf("cancel: %v", err)
	}
}
