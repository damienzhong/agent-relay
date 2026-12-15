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

// /list lists the newest sessions wherever they were started: in the IDE,
// from Lark (also those of 严格模式 in AgentRelay's own KIRO_HOME), with
// their marks: 当前 (the chat's current task's), IDE 开着 (a panel in a
// Kiro IDE window of an added folder) and Lark. Workflow steps and
// sessions outside the workspaces are not listed. 接着用 on a session a
// task of this chat started makes that task current again, nothing is
// taken over.
func TestListMarks(t *testing.T) {
	f := newFixture(t, task.Kiro)
	ide := filepath.Join(f.root, "Kiro", "User", "workspaceStorage")
	f.svc.cfg.KiroIDE = ide
	now := f.clock.Now()
	const (
		sessC    = "sess_00000000-0000-4000-8000-00000000000c"
		sessStep = "sess_00000000-0000-4000-8000-0000000000d1"
		sessFar  = "sess_00000000-0000-4000-8000-0000000000e1"
	)
	f.session(sessA, "修登录页", []string{f.notes}, now.Add(-30*time.Minute), say("user", "x"))
	f.session(sessB, "列出文件夹文件清单", []string{f.notes}, now.Add(-5*time.Minute), say("user", "x"))
	// 严格模式: a Lark task's session in AgentRelay's KIRO_HOME.
	own := filepath.Join(f.app, "kiro-home", "sessions", HashDir(f.draft), sessC)
	write(t, filepath.Join(own, sessionFile), `{"title": "生成文件夹清单及说明", "workspacePaths": ["`+f.draft+`"]}`)
	write(t, filepath.Join(own, messagesFile), say("user", "x")+"\n")
	for _, p := range []string{sessionFile, messagesFile} {
		os.Chtimes(filepath.Join(own, p), now.Add(-10*time.Minute), now.Add(-10*time.Minute))
	}
	step := f.session(sessStep, "评审", []string{f.notes}, now.Add(-time.Minute), say("user", "x"))
	setMeta(t, step, map[string]any{"_meta": map[string]any{"kiro": map[string]any{"workflow": map[string]any{"workflowId": "wf_1", "type": "step"}}}})
	f.session(sessFar, "别处的", []string{f.other}, now.Add(-time.Minute), say("user", "x"))
	ms := now.UnixMilli()
	f.sql(`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source,
		session_id, last_activity_at, created_at) VALUES
		(1, 1, 'lark', 1, 1, 'kiro', 1, 1, 'message', ?1, ?3, ?3), (2, 2, 'lark', 1, 1, 'kiro', 1, 2, 'message', ?2, ?3, ?3)`, sessB, sessC, ms)
	f.sql(`INSERT INTO chat_state (binding_id, current_task_id, updated_at) VALUES (1, 2, ?)`, ms)
	f.sql(`UPDATE task_counter SET next_number = 3 WHERE id=1`)

	ideWindowState(t, ide, "w1", f.notes, []map[string]string{
		{"id": sessA, "title": "修登录页", "location": "sidebar", "source": "local"},
		{"id": sessB, "title": "列出文件夹文件清单", "location": "editor", "source": "local"},
	})
	ideWindowState(t, ide, "w3", f.other, []map[string]string{{"id": sessFar, "title": "别处的", "location": "sidebar", "source": "local"}})

	f.send("/list")
	got := f.lastReply()
	want := "最近的 Kiro 会话：\n1. notes · 列出文件夹文件清单 · 今天 14:55 · IDE 开着 · Lark\n" +
		"2. draft · 生成文件夹清单及说明 · 今天 14:50 · 当前 · Lark\n3. notes · 修登录页 · 今天 14:30 · IDE 开着\n发 /use"
	if !strings.HasPrefix(got, want) {
		t.Fatalf("/list reply:\n%s", got)
	}
	rs := f.rec.replies()
	if l := rs[len(rs)-1].Sessions; l == nil || len(l.Items) != 3 || !l.Items[1].Current || l.Items[1].From != "Lark" || !l.Items[2].IDEOpen {
		t.Fatalf("list %+v", l)
	}

	// 接着用 on #1's session: #1 is current again; on it once more: said so.
	f.send("/use 1")
	if got := f.lastReply(); !strings.HasPrefix(got, "已换回 #1「列出文件夹文件清单」。") || !strings.HasSuffix(got, "发消息接着做。") {
		t.Fatalf("/use 1: %q", got)
	}
	if n := f.count(`SELECT COUNT(*) FROM chat_state WHERE binding_id=1 AND current_task_id=1`); n != 1 {
		t.Fatal("#1 is not the current task")
	}
	if n := f.count(`SELECT COUNT(*) FROM task`); n != 2 {
		t.Fatalf("%d tasks: a session was taken over", n)
	}
	f.send("/use 1")
	if got := f.lastReply(); !strings.HasPrefix(got, "现在用的就是「列出文件夹文件清单」，#1。") {
		t.Fatalf("/use 1 again: %q", got)
	}
	// An IDE session is taken over as before.
	f.send("/use 3")
	if tk, err := f.store.Task(f.ctx, 3); err != nil || tk.Source != sourceSessionImport || tk.SessionID != sessA {
		t.Fatalf("/use 3: %+v %v (%q)", tk, err, f.lastReply())
	}
}
