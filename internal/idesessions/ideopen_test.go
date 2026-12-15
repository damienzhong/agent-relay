package idesessions

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/task"
)

// ideWindowState writes a Kiro IDE window's workspace storage: folder and
// its open session panels, as Kiro IDE keeps them.
func ideWindowState(t *testing.T, root, hash, folder string, panels []map[string]string) {
	t.Helper()
	dir := filepath.Join(root, hash)
	write(t, filepath.Join(dir, "workspace.json"), `{"folder": "`+(&url.URL{Scheme: "file", Path: folder}).String()+`"}`)
	db, err := sql.Open("sqlite", filepath.Join(dir, ideStateFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`); err != nil {
		t.Fatal(err)
	}
	v, _ := json.Marshal(map[string]any{"kiro.firstTimeProject": true, "sessionPanels.entries": panels, "sessionPanels.focused": ""})
	if _, err := db.Exec(`INSERT INTO ItemTable (key, value) VALUES (?, ?)`, ideStateKey, v); err != nil {
		t.Fatal(err)
	}
}

// setMeta adds fields to a session's session.json, keeping its time.
func setMeta(t *testing.T, dir string, add map[string]any) {
	t.Helper()
	path := filepath.Join(dir, sessionFile)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for k, v := range add {
		m[k] = v
	}
	data, _ = json.Marshal(m)
	write(t, path, string(data))
	if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
}

// /list shows what Kiro IDE's Active Sessions shows: the sessions open in
// its windows of the added workspaces, newest first by lastModifiedAt,
// with the panel's title; not a newer session that is closed, nor one open
// in a window of a folder that was never added. With none open it lists
// the newest and says so; workflow steps are never listed.
func TestListIsKiroIDEActiveSessions(t *testing.T) {
	f := newFixture(t, task.Kiro)
	ide := filepath.Join(f.root, "Kiro", "User", "workspaceStorage")
	f.svc.cfg.KiroIDE = ide
	now := f.clock.Now()
	const (
		sessC    = "sess_00000000-0000-4000-8000-00000000000c"
		sessStep = "sess_00000000-0000-4000-8000-0000000000d1"
		sessFar  = "sess_00000000-0000-4000-8000-0000000000e1"
	)
	a := f.session(sessA, "修登录页", []string{f.notes}, now.Add(-30*time.Minute), say("user", "x"))
	setMeta(t, a, map[string]any{"lastModifiedAt": now.Add(-10 * time.Minute).Format(time.RFC3339Nano)})
	f.session(sessB, "列出文件夹文件清单", []string{f.notes}, now.Add(-5*time.Minute), say("user", "x"))
	c := f.session(sessC, "写草稿", []string{f.draft}, now.Add(-20*time.Minute), say("user", "x"))
	setMeta(t, c, map[string]any{"lastModifiedAt": now.Add(-20 * time.Minute).Format(time.RFC3339Nano)})
	step := f.session(sessStep, "评审", []string{f.notes}, now.Add(-time.Minute), say("user", "x"))
	setMeta(t, step, map[string]any{"_meta": map[string]any{"kiro": map[string]any{"workflow": map[string]any{"workflowId": "wf_1", "type": "step"}}}})
	f.session(sessFar, "别处的", []string{f.other}, now.Add(-time.Minute), say("user", "x"))

	ideWindowState(t, ide, "w1", f.notes, []map[string]string{
		{"id": sessA, "title": "修登录页", "location": "sidebar", "source": "local"},
		{"id": "sess_00000000-0000-4000-8000-0000000000ff", "title": "云端", "location": "sidebar", "source": "remote"},
	})
	ideWindowState(t, ide, "w2", f.draft, []map[string]string{{"id": sessC, "title": "草稿改名了", "location": "editor", "source": "local"}})
	ideWindowState(t, ide, "w3", f.other, []map[string]string{{"id": sessFar, "title": "别处的", "location": "sidebar", "source": "local"}})

	f.send("/list")
	got := f.lastReply()
	want := "电脑上 Kiro 开着的会话（和 IDE 里的 Active Sessions 一样）：\n1. notes · 修登录页 · 今天 14:50\n2. draft · 草稿改名了 · 今天 14:40\n"
	if !strings.HasPrefix(got, want) {
		t.Fatalf("/list reply:\n%s", got)
	}
	rs := f.rec.replies()
	if l := rs[len(rs)-1].Sessions; l == nil || len(l.Items) != 2 || l.Note != textIDEOpen {
		t.Fatalf("list %+v", l)
	}
	f.send("/use 2")
	if tk, err := f.store.Task(f.ctx, 1); err != nil || tk.SessionID != sessC {
		t.Fatalf("/use 2: %+v %v (%q)", tk, err, f.lastReply())
	}

	// Every panel closed: the newest, said so, without the workflow step.
	ideWindowState(t, ide, "w1", f.notes, nil)
	ideWindowState(t, ide, "w2", f.draft, []map[string]string{})
	f.send("/list")
	got = f.lastReply()
	if !strings.HasPrefix(got, textIDENoneOpen+"。\n最近的 Kiro 会话：\n1. notes · 列出文件夹文件清单") || strings.Contains(got, "评审") {
		t.Fatalf("none open:\n%s", got)
	}
	rs = f.rec.replies()
	if l := rs[len(rs)-1].Sessions; l == nil || l.Note != textIDENoneOpen {
		t.Fatalf("list %+v", l)
	}
}
