package task

import (
	"errors"
	"testing"
)

// "/codex 内容" on a Kiro chat opens a new task run by Codex, on Codex's
// workspace of the same folder (the chat's current workspace stays Kiro's);
// the messages after it go on with Codex; a plain message opens tasks with
// the line's Kiro as before; "/kiro 内容" on the Kiro line is just /new.
func TestSubmitWithOtherExecutor(t *testing.T) {
	e := newEnv(t)
	first := e.newTask(t, Kiro) // the chat's current workspace is 1 (Kiro's /synthetic/repo)
	out := e.submit(t, MessageInput{BindingID: larkKiro, Executor: Codex, Prompt: "用 Codex 做"})
	if !out.NewTask || out.Executor != Codex || out.WorkspaceID != cwsGit || out.RoundState != RoundAccepted || out.RunID == 0 {
		t.Fatalf("codex task %+v", out)
	}
	if got := e.str(t, `SELECT executor FROM task WHERE id=?`, out.TaskID); got != "codex" {
		t.Fatalf("task executor %q", got)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM chat_state WHERE binding_id=? AND current_workspace_id=? AND current_task_id=?`,
		larkKiro, wsGit, out.TaskID); n != 1 {
		t.Fatal("the chat's workspace should stay Kiro's and the Codex task become current")
	}
	// A message after it is a follow-up of the Codex task.
	next := e.submit(t, MessageInput{BindingID: larkKiro, Prompt: "接着改"})
	if next.NewTask || next.TaskID != out.TaskID {
		t.Fatalf("follow-up %+v, want task %d", next, out.TaskID)
	}
	// Without a prefix a new task is the line's Kiro.
	plain := e.newTask(t, Kiro)
	if plain.Executor != Kiro || e.str(t, `SELECT executor FROM task WHERE id=?`, plain.TaskID) != "kiro" || plain.WorkspaceID != wsGit {
		t.Fatalf("plain new task %+v", plain)
	}
	// /kiro on the Kiro line is /new.
	own := e.submit(t, MessageInput{BindingID: larkKiro, Executor: Kiro})
	if !own.NewTask || own.Executor != Kiro || own.TaskID == first.TaskID {
		t.Fatalf("/kiro %+v", own)
	}
}

// The executor asked for must have the chat's folder, a verified profile
// and its login: otherwise the message is refused with the reason, and no
// task is opened.
func TestSubmitWithOtherExecutorRefusals(t *testing.T) {
	e := newEnv(t)
	e.newTask(t, Kiro)
	before := e.count(t, `SELECT COUNT(*) FROM task`)
	// Kiro's repo2 (workspace 3) has no Codex workspace.
	e.exec(t, `UPDATE chat_state SET current_workspace_id=? WHERE binding_id=?`, wsGit2, larkKiro)
	out, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, Executor: Codex, Prompt: "x"})
	if !errors.Is(err, ErrNoWorkspaceFor) || out.Executor != Codex || out.Folder != "repo2" {
		t.Fatalf("no workspace: %v %+v", err, out)
	}
	e.exec(t, `UPDATE chat_state SET current_workspace_id=? WHERE binding_id=?`, wsGit, larkKiro)
	// Claude has no profile at all.
	if _, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, Executor: Claude, Prompt: "x"}); !errors.Is(err, ErrNoWorkspaceFor) {
		t.Fatalf("claude without a workspace: %v", err)
	}
	e.exec(t, `INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
		VALUES (6, 'claude', 'repo', '', 'plain', 'plain', '', 0)`)
	e.exec(t, `INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, added_at)
		VALUES (6, 0, '/synthetic/repo', 'git', 'main', 0)`)
	if out, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, Executor: Claude, Prompt: "x"}); !errors.Is(err, ErrKindUnverified) || out.Executor != Claude {
		t.Fatalf("claude unverified: %v %+v", err, out)
	}
	// Codex logged out.
	e.exec(t, `UPDATE executor_profile SET login_state='failed' WHERE executor='codex'`)
	if out, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, Executor: Codex, Prompt: "x"}); !errors.Is(err, ErrExecutorLogin) || out.Executor != Codex {
		t.Fatalf("codex logged out: %v %+v", err, out)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM task`); n != before {
		t.Fatalf("refused messages opened tasks: %d -> %d", before, n)
	}
}

// A line paused for its own executor (Kiro's login expired) still takes a
// new task of another executor; a plain message is refused as before.
func TestSubmitWithOtherExecutorWhileLinePaused(t *testing.T) {
	e := newEnv(t)
	e.newTask(t, Kiro)
	e.exec(t, `UPDATE setup_profile SET line_state='paused', pause_reason=?, paused_at=1 WHERE id=?`, PauseLoginExpired, lineKiro)
	if _, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, ForceNew: true, Prompt: "x"}); !errors.Is(err, ErrLinePaused) {
		t.Fatalf("plain message on a paused line: %v", err)
	}
	if out := e.submit(t, MessageInput{BindingID: larkKiro, Executor: Codex}); !out.NewTask || out.Executor != Codex {
		t.Fatalf("codex task on a paused Kiro line: %+v", out)
	}
	// A pause of the whole line (the guard self-check) holds back every executor.
	e.exec(t, `UPDATE setup_profile SET pause_reason=? WHERE id=?`, PauseGuardSelfcheckFailed, lineKiro)
	if _, err := e.s.Submit(e.ctx, MessageInput{DedupKey: newKey(), BindingID: larkKiro, Executor: Codex, Prompt: "x"}); !errors.Is(err, ErrLinePaused) {
		t.Fatalf("codex task while the guard check failed: %v", err)
	}
}
