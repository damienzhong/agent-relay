package scheduler

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/task"
	"agentrelay/internal/worktree"
)

// TestDailyCleanupRemovesOnlyIdleCleanCopies: the daily cleanup removes,
// with their inboxes, only the copies idle for more than 7 days without a
// round in progress or queued and without changes (git: uncommitted;
// plain: not put back); the task branches stay. The kept ones are listed
// for doctor with the reason; a copy idle for 6 days is not looked at. A
// removed copy is rebuilt by the task's next round.
func TestDailyCleanupRemovesOnlyIdleCleanCopies(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	kiro := f.exec[task.Kiro]
	newTask := func(text string, p play) task.TaskInfo {
		t.Helper()
		kiro.then(p)
		f.send(f.text(chatA, "/new "+text))
		f.started(task.Kiro)
		return f.taskOf(f.lastRound(chatA))
	}
	ended := func(tk task.TaskInfo) {
		t.Helper()
		f.eventually(fmt.Sprintf("#%d ended", tk.Number), func() bool {
			return f.str(`SELECT state FROM round WHERE id=?`, f.lastRoundOf(tk.ID)) != task.RoundRunning
		})
	}
	clean := newTask("clean git task", done("做完了"))
	dirty := newTask("dirty git task", writeFile("wip.txt", "半成品\n", func(*live) executor.Result {
		return executor.Result{Outcome: executor.Failed, ErrorCode: "synthetic"}
	}))
	release := make(chan struct{})
	busy := newTask("busy git task", hold(release))
	f.send(f.text(chatA, "/ws 2"))
	changed := newTask("plain with changes", writeFile("新.md", "AI 写的\n", done("写好了")))
	plainClean := newTask("plain clean", done("看过了"))
	f.send(f.text(chatA, "/ws 1"))
	recent := newTask("recent git task", done("做完了"))
	for _, tk := range []task.TaskInfo{clean, dirty, changed, plainClean, recent} {
		ended(tk)
	}
	f.waitRound(f.lastRoundOf(busy.ID), task.RoundRunning)
	f.eventually("only the busy run executing", func() bool {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		return len(f.s.runs) == 1
	})
	tasks := []task.TaskInfo{clean, dirty, busy, changed, plainClean, recent}
	for _, tk := range tasks {
		f.writeTo(filepath.Join(f.inbox(tk), "1-1-附件.txt"), "附件\n")
	}
	f.clock.Advance(8 * 24 * time.Hour)
	f.sql(`UPDATE task SET last_activity_at=? WHERE id=?`, f.clock.Now().Add(-6*24*time.Hour).UnixMilli(), recent.ID)

	f.s.Daily(f.ctx)

	gone := func(p string) bool { _, err := os.Lstat(p); return os.IsNotExist(err) }
	wt := func(tk task.TaskInfo) string { return worktree.Path(filepath.Join(f.app, "worktrees"), int(tk.Number)) }
	if !gone(wt(clean)) || !gone(f.inbox(clean)) || !gone(filepath.Join(f.app, "objects", fmt.Sprint(clean.Number))) ||
		!gone(filepath.Join(f.repo, ".git", "worktrees", fmt.Sprint(clean.Number))) {
		t.Errorf("the clean git copy, its inbox, objects or worktree record are still there")
	}
	if !gone(f.s.plainDir(plainClean.Number)) || !gone(f.inbox(plainClean)) {
		t.Errorf("the clean plain copy or its inbox is still there")
	}
	for _, tk := range []task.TaskInfo{dirty, busy, recent} {
		if gone(wt(tk)) || gone(f.inbox(tk)) {
			t.Errorf("#%d lost its copy or inbox", tk.Number)
		}
	}
	if gone(f.s.plainDir(changed.Number)) || gone(f.inbox(changed)) {
		t.Errorf("the plain copy with changes was removed")
	}
	for _, tk := range []task.TaskInfo{clean, dirty, busy} {
		if f.git(f.repo, "rev-parse", "--verify", "refs/heads/"+tk.Branch) == "" {
			t.Errorf("branch of #%d gone", tk.Number)
		}
	}
	for tk, want := range map[task.TaskInfo]string{clean: "cleaned", plainClean: "cleaned", dirty: "ready", busy: "ready",
		changed: "ready", recent: "ready"} {
		if got := f.str(`SELECT copy_state FROM task WHERE id=?`, tk.ID); got != want {
			t.Errorf("#%d copy_state %s, want %s", tk.Number, got, want)
		}
	}
	kept := map[int64]string{}
	for _, k := range f.s.KeptCopies() {
		kept[k.Number] = k.Reason
		if k.Path == "" || k.LastActivity.IsZero() {
			t.Errorf("kept %+v", k)
		}
	}
	want := map[int64]string{dirty.Number: KeptChanges, busy.Number: KeptBusy, changed.Number: KeptChanges}
	if fmt.Sprint(kept) != fmt.Sprint(want) {
		t.Errorf("kept %v, want %v", kept, want)
	}

	// The next round of a cleaned task rebuilds its copy.
	close(release)
	f.waitRound(f.lastRoundOf(busy.ID), task.RoundDone)
	r := f.followUp(clean, "接着做", true)
	l := f.started(task.Kiro)
	if l.req.CopyPath != wt(clean) {
		t.Errorf("copy %s", l.req.CopyPath)
	}
	f.waitRound(r, task.RoundDone)
	if gone(filepath.Join(wt(clean), "a.txt")) {
		t.Error("the rebuilt worktree lacks the branch's files")
	}
	f.send(f.text(chatA, fmt.Sprintf("#%d 再看看", plainClean.Number)))
	f.started(task.Kiro)
	r = f.lastRoundOf(plainClean.ID)
	f.waitRound(r, task.RoundDone)
	end := f.endCard(r)
	if len(end.Notes) == 0 || end.Notes[0] != NoteCopyRebuilt {
		t.Errorf("rebuilt plain copy notes %v", end.Notes)
	}
}
