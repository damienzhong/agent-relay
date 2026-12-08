package larksetup

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/im/lark"
	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/setup"
	"agentrelay/internal/task"
)

// 「重新配置应用」 (R3.5) on the real Lark channel and the setup service.

const (
	appB     = "cli_synthetic_other_b"
	secretB  = "synthetic-app-secret-b-0002"
	rotatedA = "synthetic-app-secret-a-rotated-0003"
)

// svcFx is fx with the setup service on the provider and an effective
// line of appA (binding, line, chat state). The secret is not stored.
type svcFx struct {
	*fx
	svc     *setup.Service
	binding int64
	line    int64
	logs    *strings.Builder
	lmu     *sync.Mutex
}

func newSvcFx(t *testing.T) *svcFx {
	t.Helper()
	f := &svcFx{fx: newFx(t), logs: &strings.Builder{}, lmu: &sync.Mutex{}}
	f.binding = f.exec(`INSERT INTO binding (channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, created_at)
		VALUES ('lark', ?, ?, ?, ?, ?, ?, 0)`, lark.Platform, appA, lark.SecretRef(appA), tenantA, owner, chatA)
	f.line = f.exec(`INSERT INTO setup_profile (binding_id, executor_profile_id, effective, verify_state, line_state, updated_at)
		VALUES (?, 1, 1, 'verified', 'active', 0)`, f.binding)
	f.exec(`INSERT INTO chat_state (binding_id, new_task_next, list_cache, updated_at) VALUES (?, 1, '{"1":"synthetic"}', 5)`, f.binding)
	dir := t.TempDir()
	logf := func(format string, args ...any) {
		f.lmu.Lock()
		defer f.lmu.Unlock()
		fmt.Fprintf(f.logs, format+"\n", args...)
	}
	svc, err := setup.New(setup.Config{DB: f.db, Tasks: task.New(f.db, time.Now), DataDir: filepath.Join(dir, "data"), Home: filepath.Join(dir, "home"),
		Secrets: f.kc, Channels: []setup.ChannelProvider{f.p}, PollInterval: time.Hour, Logf: logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	f.svc = svc
	return f
}

func (f *svcFx) view() setup.View {
	f.t.Helper()
	v, err := f.svc.View(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *svcFx) do(a setup.ActionRequest) {
	f.t.Helper()
	if err := f.svc.Do(f.ctx, a); err != nil {
		f.t.Fatalf("%+v: %v", a, err)
	}
}

func (f *svcFx) reconfigure() {
	f.t.Helper()
	f.do(setup.ActionRequest{Action: "line", Args: map[string]string{"op": "reconfigure", "id": strconv.FormatInt(f.line, 10)}})
}

func (f *svcFx) enter(app, secret string) {
	f.t.Helper()
	if err := f.svc.Credentials(f.ctx, key(stepCred), map[string]string{"app_id": app, "app_secret": secret}); err != nil {
		f.t.Fatal(err)
	}
}

// history is the line's binding, line and chat state as one string.
func (f *svcFx) history() string {
	f.t.Helper()
	var b strings.Builder
	for _, q := range []string{`SELECT id, channel, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, identity_version FROM binding ORDER BY id`,
		`SELECT id, binding_id, executor_profile_id, effective, verify_state, line_state FROM setup_profile ORDER BY id`,
		`SELECT binding_id, COALESCE(current_task_id, 0), new_task_next, list_cache, updated_at FROM chat_state ORDER BY binding_id`} {
		rows, err := f.db.Query(q)
		if err != nil {
			f.t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			_ = rows.Scan(ptrs...)
			j, _ := json.Marshal(vals)
			b.Write(j)
			b.WriteByte('\n')
		}
		rows.Close()
	}
	return b.String()
}

// ownerSays pushes a message from the owner's private chat with app and
// waits for the gate to admit it on the line's binding.
func (f *svcFx) ownerSays(app, text string) {
	f.t.Helper()
	f.push(app, larktest.MessageEvent(larktest.Msg{AppID: app, Tenant: tenantA, OpenID: owner, ChatID: chatA, Text: text}))
	f.waitFor("the owner's message admitted: "+text, func() bool {
		for _, ev := range f.admitted() {
			if ev.Kind == im.EventMessage && ev.Text == text && ev.BindingID == f.binding {
				return true
			}
		}
		return false
	})
}

func (f *svcFx) noSecretAnywhere(secrets ...string) {
	f.t.Helper()
	page, _ := json.Marshal(f.view())
	f.lmu.Lock()
	logs := f.logs.String()
	f.lmu.Unlock()
	for _, s := range secrets {
		if strings.Contains(string(page), s) || strings.Contains(logs, s) {
			f.t.Fatalf("secret %q on the page or in the logs", s[:8])
		}
	}
}

// TestReconfigureSameAppRestoresConnection: a line whose secret is missing
// (the keychain item could not be moved) shows 「重新配置应用」 at once; the
// same App ID with its secret updates the secret file entry and the
// channel connects, back at 「已配置」, the binding and the chat state
// unchanged, and the owner's messages reach the line again. A secret
// rotated in the console (the platform refuses the old one) goes the same
// way.
func TestReconfigureSameAppRestoresConnection(t *testing.T) {
	f := newSvcFx(t)
	before := f.history()
	f.ch.Sync()
	f.waitFor("secret_missing", func() bool { return f.ch.Status(appA).Code == lark.ConnNoSecret })
	v := f.view()
	if v.Mode != "configured" || len(v.Configured.Lines) != 1 {
		t.Fatalf("view %+v", v)
	}
	if l := v.Configured.Lines[0]; l.Offline != "secret_missing" || !strings.Contains(l.ReconfigureText, "重新配置应用") || !l.CanReconfigure {
		t.Fatalf("line with no secret: %+v", l)
	}

	f.reconfigure()
	v = f.view()
	if v.Mode != "wizard" || len(v.Stages) != 1 || len(v.Stages[0].Steps) != 1 || v.Stages[0].Steps[0].Key != key(stepCred) {
		t.Fatalf("reconfigure shows %+v", v.Stages)
	}
	f.enter(appA, secretA)
	if got := f.kc.get(lark.SecretRef(appA)); got != secretA {
		t.Fatalf("secret file entry %q", got)
	}
	if !f.ch.Status(appA).Online() {
		t.Fatalf("not online: %+v", f.ch.Status(appA))
	}
	v = f.view()
	if v.Mode != "configured" {
		t.Fatalf("not back at 已配置: %+v", v.Flow)
	}
	if l := v.Configured.Lines[0]; l.ReconfigureText != "" || l.ReconfigureResult == nil || !l.ReconfigureResult.Passed() {
		t.Fatalf("line after: %+v", l)
	}
	if got := f.history(); got != before {
		t.Fatalf("history changed:\n%s\nwant\n%s", got, before)
	}
	f.ownerSays(appA, "synthetic task after reconfigure")

	// Rotated in the console: the platform refuses the connection.
	f.srv.With(func(s *larktest.Server) { s.Apps[appA] = rotatedA })
	f.srv.Drop(appA)
	f.waitFor("the line shows the entry", func() bool {
		l := f.view().Configured.Lines[0]
		return l.Offline == lark.ConnBadCredentials && l.ReconfigureText != ""
	})
	f.reconfigure()
	f.enter(appA, rotatedA)
	f.waitFor("online with the rotated secret", func() bool { return f.ch.Status(appA).Online() && f.view().Mode == "configured" })
	if got := f.kc.get(lark.SecretRef(appA)); got != rotatedA {
		t.Fatalf("secret file entry %q", got)
	}
	if got := f.history(); got != before {
		t.Fatalf("history changed:\n%s\nwant\n%s", got, before)
	}
	f.ownerSays(appA, "synthetic task after the rotation")
	f.noSecretAnywhere(secretA, rotatedA)
}

// TestReconfigureOtherAppAbandoned: another App ID goes on to the event
// subscription, publishing and the code; meanwhile and after going back
// the old line takes the owner's messages, with its binding unchanged.
func TestReconfigureOtherAppAbandoned(t *testing.T) {
	f := newSvcFx(t)
	f.kc.Set(lark.KeychainService, appA, secretA)
	f.srv.With(func(s *larktest.Server) { s.Apps[appB] = secretB })
	f.ch.Sync()
	f.waitFor("the line online", func() bool { return f.ch.Status(appA).Online() })
	before := f.history()

	f.reconfigure()
	f.enter(appB, secretB)
	v := f.view()
	var keys []string
	for _, s := range v.Stages[0].Steps {
		keys = append(keys, s.Key)
	}
	if v.Mode != "wizard" || strings.Join(keys, " ") != "lark/lm-cred lark/lm-event lark/lm-pub lark/lm-code lark/menu" {
		t.Fatalf("other app: %s %v", v.Mode, keys)
	}
	if !f.ch.Status(appB).Online() {
		t.Fatal("the new app is not connected")
	}
	f.ownerSays(appA, "synthetic task while reconfiguring")

	f.do(setup.ActionRequest{Action: "flow", Value: "back"})
	if v := f.view(); v.Mode != "configured" || v.Configured.Lines[0].ID != f.line || v.Configured.Lines[0].ReconfigureText != "" {
		t.Fatalf("after going back: %+v", v)
	}
	if got := f.history(); got != before {
		t.Fatalf("history changed:\n%s\nwant\n%s", got, before)
	}
	if got := f.kc.get(lark.SecretRef(appA)); got != secretA {
		t.Fatalf("the old app's secret %q", got)
	}
	f.ownerSays(appA, "synthetic task after going back")
	f.noSecretAnywhere(secretA, secretB)
}
