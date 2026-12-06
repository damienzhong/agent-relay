package scheduler

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

// TestLinePauseOnlyBlocksNewWork: a paused line (R4.3) refuses new tasks
// and follow-ups with one reply, while the approval decision, put-back,
// undo and stop go on; a round queued before the pause waits and runs once
// the line resumes.
func TestLinePauseOnlyBlocksNewWork(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	codex := f.exec[task.Codex]
	release := make(chan struct{})
	codex.then(
		ask(command("npm install left-pad")),        // #1 waits for the owner
		writeFile("周报/草稿.md", "第二版\n", done("改好了")), // #2 (plain)
		hold(release), // #3
	)
	f.send(f.text(chatA, "给 a.txt 加一行"))
	f.started(task.Codex)
	first := f.lastRound(chatA)
	t1 := f.taskOf(first)
	approval := f.pendingApproval(t1.ID)
	f.send(f.text(chatA, "再加一行"))
	queued := f.lastRound(chatA)
	if got := f.roundState(queued); got != task.RoundQueued {
		t.Fatalf("follow-up %s", got)
	}

	f.send(f.text(chatA, "/ws 2"))
	f.send(f.text(chatA, "改一下周报"))
	f.started(task.Codex)
	plainRound := f.lastRound(chatA)
	t2 := f.taskOf(plainRound)
	f.waitRound(plainRound, task.RoundDone)
	f.send(f.text(chatA, "/ws 1"))
	f.send(f.text(chatA, "跑一下测试"))
	f.started(task.Codex)
	t3 := f.taskOf(f.lastRound(chatA))

	if ok, err := f.store.PauseLine(f.ctx, 1, task.PauseLoginExpired); err != nil || !ok {
		t.Fatalf("pause: %v, %v", ok, err)
	}
	tasks, rounds := f.tasks(), f.rounds()
	f.send(f.text(chatA, "/new 新任务"))
	if r := f.lastReply(); r.Kind != ReplyLinePaused || r.Reason != task.PauseLoginExpired {
		t.Errorf("new task on a paused line: %+v", r)
	}
	f.send(f.text(chatA, fmt.Sprintf("#%d 接着改", t1.Number)))
	if r := f.lastReply(); r.Kind != ReplyLinePaused {
		t.Errorf("follow-up on a paused line: %+v", r)
	}
	if f.tasks() != tasks || f.rounds() != rounds {
		t.Errorf("paused line took work: tasks %d -> %d, rounds %d -> %d", tasks, f.tasks(), rounds, f.rounds())
	}

	// The decision still applies; the round ends; its queued follow-up waits.
	f.send(f.button(chatA, im.Callback{Object: im.CallbackApproval, ID: fmt.Sprint(approval.ID), Option: im.OptionApprove}))
	f.waitRound(first, task.RoundDone)
	f.idleRuns(t3)
	if got := f.roundState(queued); got != task.RoundQueued {
		t.Errorf("queued round on a paused line: %s", got)
	}

	// Put-back and undo still work.
	f.send(f.button(chatA, im.Callback{Object: im.CallbackTask, ID: fmt.Sprint(t2.ID), Round: fmt.Sprint(plainRound), Option: im.OptionPutBack}))
	if b, _ := os.ReadFile(filepath.Join(f.plain, "周报", "草稿.md")); string(b) != "第二版\n" {
		t.Errorf("put back on a paused line: %q", b)
	}
	f.send(f.text(chatA, fmt.Sprintf("#%d 撤回", t2.Number)))
	if b, _ := os.ReadFile(filepath.Join(f.plain, "周报", "草稿.md")); string(b) != "第一版\n" {
		t.Errorf("undo on a paused line: %q (reply %+v)", b, f.lastReply())
	}

	// Stop still works.
	f.send(f.text(chatA, fmt.Sprintf("停止 #%d", t3.Number)))
	if r := f.lastReply(); r.Kind != ReplyStopped || r.Number != t3.Number {
		t.Errorf("stop on a paused line: %+v", r)
	}
	f.waitRound(t3.LatestRoundID, task.RoundNotDone+"/"+task.ReasonCancelled)

	if ok, err := f.s.ResumeLine(f.ctx, 1); err != nil || !ok {
		t.Fatalf("resume: %v, %v", ok, err)
	}
	f.started(task.Codex)
	f.waitRound(queued, task.RoundDone)
}

// idleRuns waits until no run of the chat is executing except t's.
func (f *fixture) idleRuns(t task.TaskInfo) {
	f.t.Helper()
	f.eventually("other runs ended", func() bool {
		f.s.mu.Lock()
		defer f.s.mu.Unlock()
		for _, rs := range f.s.runs {
			if rs.info.Task.ID != t.ID {
				return false
			}
		}
		return true
	})
}

// TestUnverifiedKindTakesNoTask: a workspace kind the line's executor was
// never verified on takes no task; once verified it does.
func TestUnverifiedKindTakesNoTask(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Kiro)
	f.sql(`UPDATE executor_profile SET plain_run_check='unverified' WHERE id=1`)
	f.send(f.text(chatA, "/ws notes"))
	if r := f.lastReply(); r.Kind != ReplyWorkspaceSwitched || r.Workspace == nil || r.Workspace.ID != 2 {
		t.Fatalf("/ws: %+v", r)
	}
	f.send(f.text(chatA, "改一下周报"))
	r := f.lastReply()
	if r.Kind != ReplyKindUnverified || r.Workspace == nil || r.Workspace.Kind != task.KindPlain || r.Executor != task.Kiro {
		t.Errorf("unverified kind: %+v", r)
	}
	if f.tasks() != 0 {
		t.Fatalf("tasks = %d", f.tasks())
	}
	if err := f.store.SetRunCheck(f.ctx, 1, task.KindPlain, true); err != nil {
		t.Fatal(err)
	}
	f.send(f.text(chatA, "改一下周报"))
	l := f.started(task.Kiro)
	if l.req.Kind != "plain" || filepath.Base(l.req.CopyPath) != "files" {
		t.Errorf("request = %+v", l.req)
	}
	f.waitRound(f.lastRound(chatA), task.RoundDone)
}

// TestIntakePausedRunningRoundFinishes: /pause refuses new tasks and
// follow-ups (and they stay refused when redelivered after /resume), while
// the running round and the round queued before the pause finish.
func TestIntakePausedRunningRoundFinishes(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	release := make(chan struct{})
	f.exec[task.Kiro].then(hold(release))
	f.send(f.text(chatA, "跑一下测试"))
	f.started(task.Kiro)
	running := f.lastRound(chatA)
	f.send(f.text(chatA, "然后提交"))
	queued := f.lastRound(chatA)

	f.send(f.text(chatA, "/pause"))
	if r := f.lastReply(); r.Kind != ReplyPaused || !r.Changed {
		t.Fatalf("/pause: %+v", r)
	}
	refused := f.send(f.text(chatA, "再开一个"))
	if r := f.lastReply(); r.Kind != ReplyIntakePaused {
		t.Errorf("message while paused: %+v", r)
	}
	f.send(f.text(chatA, "/new 新任务"))
	if r := f.lastReply(); r.Kind != ReplyIntakePaused {
		t.Errorf("/new 内容 while paused: %+v", r)
	}
	rounds := f.rounds()

	close(release)
	f.waitRound(running, task.RoundDone)
	f.started(task.Kiro)
	f.waitRound(queued, task.RoundDone)
	if f.rounds() != rounds || f.tasks() != 1 {
		t.Errorf("rounds %d -> %d, tasks %d", rounds, f.rounds(), f.tasks())
	}

	f.send(f.text(chatA, "/resume"))
	if r := f.lastReply(); r.Kind != ReplyResumed || !r.Changed {
		t.Fatalf("/resume: %+v", r)
	}
	if err := f.s.Handle(f.ctx, refused); err != nil {
		t.Fatal(err)
	}
	if f.tasks() != 1 || f.rounds() != rounds {
		t.Errorf("a refused message redelivered after /resume became work: tasks %d, rounds %d", f.tasks(), f.rounds())
	}
	if got := f.str(`SELECT result FROM inbound_event WHERE dedup_key=?`, refused.DedupKey); got != task.ResultRefused {
		t.Errorf("refused event result = %s", got)
	}
}

// TestTenNewTasksRunConcurrently: new tasks start at once, with no limit.
func TestTenNewTasksRunConcurrently(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Codex)
	release := make(chan struct{})
	for i := 0; i < 10; i++ {
		f.exec[task.Codex].then(hold(release))
	}
	for i := 0; i < 10; i++ {
		f.send(f.text(chatA, fmt.Sprintf("/new 任务 %d", i)))
	}
	for i := 0; i < 10; i++ {
		f.started(task.Codex)
	}
	if n := f.count(`SELECT COUNT(*) FROM run WHERE state='running'`); n != 10 {
		t.Errorf("running runs = %d, want 10", n)
	}
	close(release)
	f.eventually("10 rounds done", func() bool { return f.count(`SELECT COUNT(*) FROM round WHERE state='done'`) == 10 })
}
