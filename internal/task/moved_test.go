package task

import "testing"

// TestWorkspaceMovedOnce: removing a chat's current workspace marks the
// chat; the next message (whatever it becomes) reports it once and opens a
// new task in the first remaining workspace; a redelivery does not report
// it again; /ws clears the mark (the owner chose a workspace).
func TestWorkspaceMovedOnce(t *testing.T) {
	e := newEnv(t)
	first := e.submit(t, MessageInput{BindingID: larkKiro})
	if first.WorkspaceMoved || first.WorkspaceID != wsGit {
		t.Fatalf("first %+v", first)
	}
	if err := e.s.RemoveWorkspace(e.ctx, wsGit); err != nil {
		t.Fatal(err)
	}
	if row := e.str(t, `SELECT current_workspace_id || '/' || new_task_next || '/' || workspace_moved FROM chat_state WHERE binding_id=?`,
		larkKiro); row != "2/1/1" {
		t.Fatalf("chat after removal: %s", row)
	}
	key := newKey()
	moved := e.submit(t, MessageInput{DedupKey: key, BindingID: larkKiro})
	if !moved.WorkspaceMoved || !moved.NewTask || moved.WorkspaceID != wsPlain {
		t.Fatalf("next message %+v", moved)
	}
	if again, err := e.s.Submit(e.ctx, MessageInput{DedupKey: key, BindingID: larkKiro, Prompt: "p"}); err != nil ||
		!again.Duplicate || again.WorkspaceMoved {
		t.Fatalf("redelivery %+v %v", again, err)
	}
	if next := e.submit(t, MessageInput{BindingID: larkKiro}); next.WorkspaceMoved || next.TaskID != moved.TaskID {
		t.Fatalf("the message after %+v", next)
	}

	// A refused message reports it as well (the owner learns both).
	if err := e.s.RemoveWorkspace(e.ctx, wsPlain); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE intake_state SET state='paused'`)
	refused, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, Prompt: "p"})
	if err == nil || !refused.WorkspaceMoved {
		t.Fatalf("refused %+v %v", refused, err)
	}
	e.exec(t, `UPDATE intake_state SET state='open'`)

	// /ws clears the mark.
	if err := e.s.RemoveWorkspace(e.ctx, wsGit2); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
		VALUES (6, 'kiro', 'notes2', '', 'plain', 'plain', '', 0)`)
	e.exec(t, `INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, added_at) VALUES (6, 0, '/synthetic/notes2', 'plain', 0)`)
	e.exec(t, `UPDATE chat_state SET workspace_moved=1 WHERE binding_id=?`, larkKiro)
	if _, err := e.s.SwitchWorkspace(e.ctx, CommandInput{DedupKey: newKey(), BindingID: larkKiro}, 6); err != nil {
		t.Fatal(err)
	}
	if after := e.submit(t, MessageInput{BindingID: larkKiro}); after.WorkspaceMoved || after.WorkspaceID != 6 {
		t.Fatalf("after /ws %+v", after)
	}
}
