package task

import (
	"errors"
	"testing"
)

// Guard (R5.11, R2.6): /ws lists and switches only among the workspaces of
// the chat's line's executor; Kiro's and Codex's lists are separate even
// for the same folder.
func TestWorkspacesPerExecutor(t *testing.T) {
	e := newEnv(t)
	ids := func(exec Executor) []int64 {
		ws, err := e.s.Workspaces(e.ctx, exec)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, w := range ws {
			if w.Executor != exec && exec != "" {
				t.Fatalf("workspace %d of %s listed for %s", w.ID, w.Executor, exec)
			}
			out = append(out, w.ID)
		}
		return out
	}
	if got := ids(Kiro); len(got) != 3 || got[0] != wsGit || got[2] != wsGit2 {
		t.Fatalf("kiro %v", got)
	}
	if got := ids(Codex); len(got) != 2 || got[0] != cwsGit || got[1] != cwsPlain {
		t.Fatalf("codex %v", got)
	}
	if got := ids(""); len(got) != 5 {
		t.Fatalf("all %v", got)
	}
	// The Kiro chat cannot switch to a Codex workspace, not even the one on
	// the same folder.
	out, err := e.s.SwitchWorkspace(e.ctx, CommandInput{DedupKey: newKey(), BindingID: larkKiro}, cwsGit)
	if !errors.Is(err, ErrNotFound) || out.Result != ResultRejected {
		t.Fatalf("kiro chat to a codex workspace: %+v %v", out, err)
	}
	// A new chat starts in the first workspace of its line's executor.
	if c, err := e.s.Chat(e.ctx, dingCodex); err != nil || c.CurrentWorkspaceID != cwsGit {
		t.Fatalf("codex chat %+v %v", c, err)
	}
	if in := e.submit(t, MessageInput{BindingID: dingCodex}); in.WorkspaceID != cwsGit {
		t.Fatalf("codex task in %d", in.WorkspaceID)
	}
}

// A chat whose current workspace belongs to another executor than its
// line's (the line was switched) or that has none moves to the first
// workspace of the line's executor and opens a new task there.
func TestChatFollowsLineExecutor(t *testing.T) {
	e := newEnv(t)
	first := e.submit(t, MessageInput{BindingID: larkKiro})
	e.exec(t, `UPDATE setup_profile SET executor_profile_id=2 WHERE id=?`, lineKiro) // now on Codex
	next := e.submit(t, MessageInput{BindingID: larkKiro})
	if !next.NewTask || next.WorkspaceID != cwsGit || next.TaskID == first.TaskID {
		t.Fatalf("after the switch %+v", next)
	}
	e.exec(t, `UPDATE chat_state SET current_workspace_id=NULL WHERE binding_id=?`, larkKiro)
	if again := e.submit(t, MessageInput{BindingID: larkKiro}); !again.NewTask || again.WorkspaceID != cwsGit {
		t.Fatalf("no current workspace %+v", again)
	}
	// Without any workspace of the executor there is nothing to start in.
	e.exec(t, `UPDATE workspace SET removed_at=1 WHERE executor='codex'`)
	e.exec(t, `UPDATE chat_state SET current_workspace_id=NULL WHERE binding_id=?`, larkKiro)
	if _, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, ForceNew: true, Prompt: "p"}); !errors.Is(err, ErrNoWorkspace) {
		t.Fatalf("no codex workspace: %v", err)
	}
}

// A Kiro workspace with several folders: the live folders in the order
// they were added, the first live one primary; Folder finds the folder of
// a path.
func TestWorkspaceFolders(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, added_at, removed_at)
		VALUES (1, 1, '/synthetic/gone', 'plain', 0, 5)`)
	e.exec(t, `INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, added_at)
		VALUES (1, 2, '/synthetic/web', 'git', 'trunk', 0)`)
	w, err := e.s.Workspace(e.ctx, wsGit)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Folders) != 2 || w.RealPath != "/synthetic/repo" || w.Folders[1].RealPath != "/synthetic/web" || w.Kind != KindGit {
		t.Fatalf("folders %+v", w)
	}
	if f := w.Folder("/synthetic/web/src/a.go"); f.DefaultBranch != "trunk" {
		t.Fatalf("folder of a file in the second folder: %+v", f)
	}
	if f := w.Folder("/synthetic/webx"); f.RealPath != "/synthetic/repo" {
		t.Fatalf("a path outside every folder gets the primary: %+v", f)
	}
	e.exec(t, `UPDATE workspace_root SET removed_at=6 WHERE workspace_id=1 AND ordinal=0`)
	if w, err = e.s.Workspace(e.ctx, wsGit); err != nil || len(w.Folders) != 1 || w.RealPath != "/synthetic/web" || w.DefaultBranch != "trunk" {
		t.Fatalf("after removing the primary folder %+v %v", w, err)
	}
	if ti := e.newTask(t, Kiro); ti.WorkspaceID != wsGit {
		t.Fatalf("task in %d", ti.WorkspaceID)
	}
}

// Guard (design「数据模型」迁移 0004): a task of a workspace from before
// 0004 (no executor, no folder rows, removed) is still readable with its
// old folder, for history cards, and cannot continue.
func TestOldWorkspaceTaskReadable(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `INSERT INTO workspace (id, name, real_path, detected_kind, kind, default_branch, copy_root, login_path, added_at, removed_at)
		VALUES (9, 'old', '/synthetic/old', 'git', 'git', 'main', '/synthetic/data', '/usr/bin', 0, 1)`)
	e.exec(t, `INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version,
		workspace_id, source, last_activity_at, created_at) VALUES (90, 90, 'lark', 1, 1, 'kiro', 1, 9, 'message', 0, 0)`)
	ti, err := e.s.Task(e.ctx, 90)
	if err != nil || ti.Kind != KindGit || !ti.WorkspaceRemoved || ti.WorkspaceID != 9 {
		t.Fatalf("old task %+v %v", ti, err)
	}
	w, err := e.s.Workspace(e.ctx, 9)
	if err != nil || !w.Removed || w.Executor != "" || len(w.Folders) != 1 || w.RealPath != "/synthetic/old" ||
		w.DefaultBranch != "main" || w.LoginPath != "/usr/bin" {
		t.Fatalf("old workspace %+v %v", w, err)
	}
	if ws, err := e.s.Workspaces(e.ctx, ""); err != nil || len(ws) != 5 {
		t.Fatalf("an old workspace is not listed: %d %v", len(ws), err)
	}
	out, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, TaskID: 90, Prompt: "p"})
	if !errors.Is(err, ErrWorkspaceRemoved) || out.Result != ResultRejected {
		t.Fatalf("continue an old task: %+v %v", out, err)
	}
}
