package attachments

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/store"
	"agentrelay/internal/task"
)

// fakeFiles is a channel's im.Files: downloads come from content by
// resource key, sends are recorded.
type fakeFiles struct {
	mu        sync.Mutex
	content   map[string][]byte
	errs      map[string]error
	downloads []im.FileRequest
	sent      []im.FileMessage
	sendErr   error
}

func newFakeFiles() *fakeFiles {
	return &fakeFiles{content: map[string][]byte{}, errs: map[string]error{}}
}

func (f *fakeFiles) Download(_ context.Context, req im.FileRequest) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.downloads = append(f.downloads, req)
	if err := f.errs[req.Attachment.ResourceKey]; err != nil {
		return nil, err
	}
	b, ok := f.content[req.Attachment.ResourceKey]
	if !ok {
		return nil, im.ErrFileUnavailable
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (f *fakeFiles) SendFile(_ context.Context, m im.FileMessage) (im.MessageRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return im.MessageRef{}, f.sendErr
	}
	f.sent = append(f.sent, m)
	return im.MessageRef{Channel: "lark", ID: fmt.Sprintf("file-msg-%d", len(f.sent))}, nil
}

func (f *fakeFiles) snapshot() ([]im.FileRequest, []im.FileMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]im.FileRequest(nil), f.downloads...), append([]im.FileMessage(nil), f.sent...)
}

// testScreen stands in for internal/redact: private key blocks and ghp_
// tokens.
func testScreen(s string) bool {
	return strings.Contains(s, "PRIVATE KEY-----") || strings.Contains(s, "ghp_")
}

// tenv is task #4 (round 9) of a Lark chat with its workspace and its inbox in a
// synthetic application data directory.
type tenv struct {
	t       *testing.T
	ctx     context.Context
	root    string
	app     string
	ws      string
	inbox   string
	outside string
	db      *sql.DB
	store   *task.Store
	files   *fakeFiles
	svc     *Service
}

const (
	testTask   int64 = 1
	testNumber int64 = 4
	testRound  int64 = 9
)

func newTenv(t *testing.T) *tenv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &tenv{t: t, ctx: context.Background(), root: root, app: filepath.Join(root, "app"), files: newFakeFiles()}
	e.ws = filepath.Join(root, "ws")
	e.inbox = filepath.Join(e.app, "inbox", "4")
	e.outside = filepath.Join(root, "outside")
	for _, d := range []string{e.ws, e.inbox, e.outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e.db, err = store.Open(filepath.Join(root, "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.db.Close() })
	for _, q := range []string{
		`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
			VALUES (1, 'lark', 'synthetic', 'app-a', 'kc-a', 'owner-a', 'chat-a', 0)`,
		`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
			VALUES (1, 'codex', 'repo', '', 'plain', 'plain', '', 0)`,
		`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, added_at)
			VALUES (1, 0, '/synthetic/repo', 'git', 'main', 0)`,
		`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source,
			branch, last_activity_at, created_at) VALUES (1, 4, 'lark', 1, 1, 'codex', 1, 1, 'message', 'ar/4/task', 0, 0)`,
		`INSERT INTO round (id, task_id, kind, prompt, state, created_at) VALUES (9, 1, 'initial', 'p', 'accepted', 0)`,
	} {
		if _, err := e.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	e.store = task.New(e.db, func() time.Time { return time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC) })
	e.svc, err = New(Config{Store: e.store, AppData: e.app, Screen: testScreen,
		Files: func(ch im.ID) im.Files {
			if ch == "lark" {
				return e.files
			}
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *tenv) write(path, content string) string {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return path
}

// rows lists the attachment rows as "direction/kind/state/reason/rel_path".
func (e *tenv) rows() []string {
	e.t.Helper()
	rows, err := e.db.Query(`SELECT direction || '/' || kind || '/' || state || '/' || reason || '/' || rel_path FROM attachment ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

// audits lists the file audit rows as "type/target/decision/rule".
func (e *tenv) audits() []string {
	e.t.Helper()
	rows, err := e.db.Query(`SELECT event_type || '/' || COALESCE(target, '') || '/' || COALESCE(decision, '') || '/' ||
		COALESCE(rule_id, '') FROM audit_event WHERE event_type IN ('file_received', 'file_sent') ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

// allAudit is every audit row joined, for "no file name" checks.
func (e *tenv) allAudit() string {
	e.t.Helper()
	rows, err := e.db.Query(`SELECT event_type || '|' || COALESCE(target, '') || '|' || COALESCE(decision, '') || '|' ||
		COALESCE(rule_id, '') || '|' || COALESCE(decision_source, '') FROM audit_event`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var s string
		rows.Scan(&s)
		b.WriteString(s + "\n")
	}
	return b.String()
}
