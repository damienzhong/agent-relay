package scheduler

import (
	"testing"

	"agentrelay/internal/task"
)

// On a Kiro chat, "/codex 内容" opens a task Codex runs while a Kiro task
// still runs (both at once), in Codex's workspace of the same folder; its
// card says Codex; what the owner says next goes on with Codex; a plain
// "/new 内容" is Kiro again. A tool with no workspace for the folder is
// refused with the reason.
func TestExecutorPrefix(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	release := make(chan struct{})
	defer close(release)
	f.exec[task.Kiro].then(hold(release))
	f.send(f.text(chatA, "Kiro 做这件"))
	f.started(task.Kiro)
	kiroRound := f.lastRound(chatA)

	f.exec[task.Codex].then(done("Codex 做好了"))
	f.send(f.text(chatA, "/codex 另一件"))
	l := f.started(task.Codex)
	r := f.lastRound(chatA)
	tc := f.taskOf(r)
	checkf(t, tc.Executor == task.Codex && tc.WorkspaceID == 3 && l.req.Prompt == "另一件" && l.req.Workspace == f.repo,
		"codex task %+v req %+v", tc, l.req)
	checkf(t, f.roundState(kiroRound) == task.RoundRunning, "the Kiro round %s", f.roundState(kiroRound))
	cards := f.rec.taskCards(r)
	checkf(t, len(cards) > 0 && cards[0].Executor == task.Codex && !cards[0].FollowUp, "codex card %+v", cards)
	f.waitRound(r, task.RoundDone)

	f.exec[task.Codex].then(done("又改好了"))
	f.send(f.text(chatA, "再改一下"))
	l2 := f.started(task.Codex)
	r2 := f.lastRound(chatA)
	checkf(t, f.taskOf(r2).ID == tc.ID && l2.req.Prompt == "再改一下", "follow-up %+v %+v", f.taskOf(r2), l2.req)
	f.waitRound(r2, task.RoundDone)

	f.exec[task.Kiro].then(done("Kiro 也好了"))
	f.send(f.text(chatA, "/new 第三件"))
	f.started(task.Kiro)
	checkf(t, f.taskOf(f.lastRound(chatA)).Executor == task.Kiro, "plain /new %+v", f.taskOf(f.lastRound(chatA)))

	// Claude has no workspace here.
	before := f.tasks()
	f.send(f.text(chatA, "/claude 第四件"))
	rep := f.lastReply()
	checkf(t, rep.Kind == ReplyNoWorkspaceFor && rep.Executor == task.Claude && rep.Text == "repo" && f.tasks() == before,
		"claude reply %+v, tasks %d", rep, f.tasks())
}
