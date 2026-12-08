package idesessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/task"
)

// R9.1, R9.2 with a Kiro workspace of several folders: a session in its
// second folder is listed under the workspace and /use binds it, with the
// copy under the hash of the primary folder (kiro-cli's working
// directory). A folder only a Codex workspace has is not a Kiro line's.
// The IDE hook goes into every folder of the Kiro workspaces, none of the
// Codex ones.
func TestKiroWorkspaceWithSeveralFolders(t *testing.T) {
	f := newFixture(t, task.Kiro)
	codexOnly := filepath.Join(filepath.Dir(f.notes), "codex-only")
	if err := os.MkdirAll(codexOnly, 0o700); err != nil {
		t.Fatal(err)
	}
	f.sql(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, added_at) VALUES (1, 1, ?, 'plain', 0)`, f.other)
	f.sql(`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
		VALUES (3, 'codex', 'cx', '', 'plain', 'plain', '', 0)`)
	f.sql(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, added_at) VALUES (3, 0, ?, 'plain', 0)`, codexOnly)
	f.session(sessA, "改别处", []string{f.other}, f.clock.Now().Add(-time.Hour), say("user", "改一下"), say("assistant", "好"))
	f.session("sess_00000000-0000-4000-8000-00000000000b", "Codex 的文件夹", []string{codexOnly}, f.clock.Now().Add(-2*time.Hour),
		say("user", "x"), say("assistant", "y"))
	f.send("/list")
	got := f.lastReply()
	if !strings.Contains(got, "1. notes · 改别处") || strings.Contains(got, "Codex 的文件夹") {
		t.Fatalf("/list reply:\n%s", got)
	}
	f.send("/use 1")
	tk, err := f.store.Task(f.ctx, 1)
	if err != nil || tk.WorkspaceID != 1 {
		t.Fatalf("task %+v %v (reply %q)", tk, err, f.lastReply())
	}
	if _, err := os.Stat(filepath.Join(f.app, "kiro-home", "sessions", HashDir(f.notes), sessA)); err != nil {
		t.Fatalf("copy not under the primary folder's hash: %v", err)
	}
	plans, err := Hooks{DB: f.db, Executable: appExe}.Plan(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var folders []string
	for _, p := range plans {
		folders = append(folders, p.Folder)
	}
	if len(plans) != 3 || folders[0] != f.notes || folders[1] != f.other || folders[2] != f.draft || plans[1].WorkspaceID != 1 {
		t.Fatalf("hook plans %v", folders)
	}
}
