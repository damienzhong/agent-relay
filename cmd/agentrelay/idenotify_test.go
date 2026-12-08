package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

type notifierFunc func(context.Context, scheduler.Intent)

func (f notifierFunc) Notify(ctx context.Context, n scheduler.Intent) { f(ctx, n) }

// `agentrelay ide-notify` as the IDE's Stop hook runs it, against the
// background with internal/idesessions behind control.sock: the hook
// process exits while the push is still on its way (the notifier holds
// it until the hook is gone), and the push carries the session's title
// and last reply.
func TestIDENotifyThroughIDESessions(t *testing.T) {
	h := newHarness(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(root, "notes")
	sessions := filepath.Join(root, "kiro", "sessions")
	const id = "sess_00000000-0000-4000-8000-0000000000e1"
	dir := filepath.Join(sessions, idesessions.HashDir(ws), id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{"title": "修登录页", "workspacePaths": []string{ws}})
	os.WriteFile(filepath.Join(dir, "session.json"), meta, 0o600)
	os.WriteFile(filepath.Join(dir, "messages.jsonl"),
		[]byte(`{"payload":{"type":"assistant","operationType":"Say","content":"按钮改好了"}}`+"\n"), 0o600)

	release := make(chan struct{})
	var once sync.Once
	letGo := func() { once.Do(func() { close(release) }) }
	t.Cleanup(letGo)
	got := make(chan scheduler.IDENotice, 4)
	notifier := notifierFunc(func(_ context.Context, n scheduler.Intent) {
		if in, ok := n.(scheduler.IDENotice); ok {
			<-release
			got <- in
		}
	})
	ready := make(chan struct{})
	h.daemon(t, app.Options{Ready: func() { close(ready) }, Build: func(d app.Deps) (app.Components, error) {
		if _, err := d.DB.Exec(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
			VALUES (1, 'lark', 'synthetic', 'app-a', 'kc-a', 'owner-a', 'chat-a', 0)`); err != nil {
			return app.Components{}, err
		}
		if _, err := d.DB.Exec(`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
			VALUES (1, 'kiro', 'notes', '', 'plain', 'plain', '', 0)`); err != nil {
			return app.Components{}, err
		}
		if _, err := d.DB.Exec(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, added_at)
			VALUES (1, 0, ?, 'plain', 0)`, ws); err != nil {
			return app.Components{}, err
		}
		svc, err := idesessions.New(idesessions.Config{DB: d.DB, Store: task.New(d.DB, time.Now), Notifier: notifier,
			Settings: func() idesessions.Settings { return idesessions.Settings{NotifyBinding: 1, IDEPush: true} },
			AppData:  root, KiroSessions: sessions})
		if err != nil {
			return app.Components{}, err
		}
		return app.Components{IDENotify: svc.IDENotify}, nil
	}})
	<-ready

	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "ide-notify")
	cmd.Env = []string{mainEnv + "=1", "PATH=/usr/bin:/bin", app.EnvDataDir + "=" + h.dir}
	cmd.Stdin = strings.NewReader(`{"hook_event_name":"Stop","session_id":"` + id + `","cwd":"` + ws + `"}`)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil || stderr.Len() != 0 {
		t.Fatalf("ide-notify: %v %q", err, stderr.String())
	}
	select {
	case n := <-got:
		t.Fatalf("the push was delivered before the hook exited: %+v", n)
	default:
	}
	letGo()
	select {
	case n := <-got:
		if n.Title != "修登录页" || n.Conclusion != "按钮改好了" || n.Chat.ChatID != "chat-a" || n.CardID == 0 {
			t.Fatalf("push %+v", n)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no push")
	}
}
