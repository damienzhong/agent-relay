package scheduler

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/task"
)

// TestWorkspaceMovedNotice: when the chat's current workspace is removed,
// the next message's reply says so once and names the workspace the chat
// is on now; the message opens a new task there.
func TestWorkspaceMovedNotice(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.send(f.text(chatA, "第一个任务"))
	f.started(task.Kiro)
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	if err := f.store.RemoveWorkspace(f.ctx, 1); err != nil {
		t.Fatal(err)
	}
	f.send(f.text(chatA, "下一个任务"))
	f.started(task.Kiro)
	moved := 0
	for _, r := range f.rec.replies() {
		if r.Kind == ReplyWorkspaceMoved {
			moved++
			if r.Workspace == nil || r.Workspace.Name != "notes" {
				t.Errorf("moved reply %+v", r)
			}
		}
	}
	t2 := f.taskOf(f.lastRound(chatA))
	if moved != 1 || t2.WorkspaceID != 2 || t2.Number != 2 {
		t.Fatalf("%d moved replies, new task %+v", moved, t2)
	}
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	f.send(f.text(chatA, "接着做"))
	f.started(task.Kiro)
	n := 0
	for _, r := range f.rec.replies() {
		if r.Kind == ReplyWorkspaceMoved {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d moved replies after the next message; want the one", n)
	}
}

// TestQuotedCardRouting: 同意 on the task card (with spaces and an
// exclamation mark) decides the task's pending approval; other text on
// the approval card continues that task (queued behind the running
// round), not a new task.
func TestQuotedCardRouting(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.exec[task.Codex].then(ask(askInstall))
	f.send(f.text(chatA, "装个依赖"))
	l := f.started(task.Codex)
	r := f.lastRound(chatA)
	t1 := f.taskOf(r)
	a := f.pendingApproval(t1.ID)
	f.send(f.quoting(chatA, f.cardOf(r), "顺便把测试也跑一下"))
	queued := f.lastRound(chatA)
	if f.tasks() != 1 || queued == r || f.roundState(queued) != task.RoundQueued || f.taskOf(queued).ID != t1.ID {
		t.Fatalf("text on the task card: tasks %d, round %d %s", f.tasks(), queued, f.roundState(queued))
	}
	f.send(f.quoting(chatA, a.CardID, "为什么要装这个"))
	if f.tasks() != 1 || f.count(`SELECT COUNT(*) FROM round WHERE task_id=? AND state='queued'`, t1.ID) != 2 {
		t.Fatalf("text on the approval card did not continue #%d", t1.Number)
	}
	f.send(f.quoting(chatA, f.cardOf(r), " 同意！ "))
	got, _ := f.store.Approval(f.ctx, a.ID)
	if got.State != task.Approved || got.Source != task.SourceReply {
		t.Fatalf("approval %+v", got)
	}
	f.eventually("the held judge accepted", func() bool {
		js := l.judgements()
		return len(js) == 1 && js[0].Verdict == executor.Accept
	})
	f.waitRound(r, task.RoundDone)
	f.waitRound(queued, task.RoundDone)
}

// TestConflictChoiceByNumber: DingTalk has no conflict-card buttons and may
// not give the quoted card: "#n 都保留我的" chooses on the put-back's
// conflict, "#n 都保留现在的" on the undo's.
func TestConflictChoiceByNumber(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Kiro)
	f.send(f.text(chatA, "/ws 2"))
	f.exec[task.Kiro].then(writeFile("notes.txt", "AI 改的\n", writeFile("周报/草稿.md", "AI 第二版\n", done("改好了"))))
	f.send(f.text(chatA, "改两个文件"))
	f.started(task.Kiro)
	r := f.lastRound(chatA)
	t1 := f.taskOf(r)
	f.waitRound(r, task.RoundDone)
	f.eventually("put back offered", func() bool {
		return f.str(`SELECT put_back_state FROM task WHERE id=?`, t1.ID) == task.PutBackOffered
	})
	f.writeTo(filepath.Join(f.plain, "notes.txt"), "我改的\n")
	f.send(f.text(chatA, fmt.Sprintf("#%d 放回", t1.Number)))
	if c := f.lastConflict(); c.Undo || c.Choice != "" || len(c.Conflicts) != 1 || c.Conflicts[0].Path != "notes.txt" {
		t.Fatalf("conflict card %+v", c)
	}
	f.send(f.text(chatA, fmt.Sprintf("#%d 都保留我的。", t1.Number)))
	if c := f.lastConflict(); c.Choice != task.ChoiceMine {
		t.Fatalf("after the choice %+v", c)
	}
	if f.lastReply().Kind != ReplyPutBackDone {
		t.Fatalf("reply %+v", f.lastReply())
	}
	f.readIs(filepath.Join(f.plain, "notes.txt"), "我改的\n")
	f.readIs(filepath.Join(f.plain, "周报", "草稿.md"), "AI 第二版\n")

	f.writeTo(filepath.Join(f.plain, "周报", "草稿.md"), "我又改了\n")
	f.send(f.text(chatA, fmt.Sprintf("#%d 撤回", t1.Number)))
	if c := f.lastConflict(); !c.Undo || len(c.Conflicts) != 1 || c.Conflicts[0].Path != "周报/草稿.md" {
		t.Fatalf("undo conflict card %+v", c)
	}
	f.send(f.text(chatA, fmt.Sprintf("＃%d 都保留现在的", t1.Number)))
	if c := f.lastConflict(); c.Choice != task.ChoiceMine || !c.Undo {
		t.Fatalf("after the undo choice %+v", c)
	}
	if f.lastReply().Kind != ReplyUndoDone {
		t.Fatalf("reply %+v", f.lastReply())
	}
	f.readIs(filepath.Join(f.plain, "周报", "草稿.md"), "我又改了\n")
}

func (f *fixture) lastConflict() ConflictCard {
	f.t.Helper()
	var c ConflictCard
	found := false
	for _, n := range f.rec.intents() {
		if cc, ok := n.(ConflictCard); ok {
			c, found = cc, true
		}
	}
	if !found {
		f.t.Fatalf("no conflict card:\n%s", f.rec.dump())
	}
	return c
}

func (f *fixture) readIs(path, want string) {
	f.t.Helper()
	if b, err := os.ReadFile(path); err != nil || string(b) != want {
		f.t.Errorf("%s = %q, %v; want %q", filepath.Base(path), b, err, want)
	}
}
