package scheduler

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/task"
)

// TestFourCombinations runs the whole flow once per combination with the
// channel and executor fixtures: a new task, follow-ups and queueing, /new,
// /ws, an ask-first action approved and the round grant, a decline, a
// timeout, a stop, a restart with replay, and a push by PushProxy. It
// replaces internal/core's dispatch tests: every combination runs on the
// line's executor only and every card goes to the source chat.
func TestFourCombinations(t *testing.T) {
	for _, c := range combos {
		t.Run(c.String(), func(t *testing.T) {
			f := newFixture(t, c.ch, c.ex)
			t1 := flowNewTask(t, f, c)
			flowFollowUpsQueue(t, f, c, t1)
			t2 := flowNewAndWorkspace(t, f, c)
			flowApproveAndGrant(t, f, c, t2)
			flowDecline(t, f, c, t2)
			flowTimeout(t, f, c, t2)
			flowStop(t, f, c, t2)
			flowRestartReplay(t, f, c, t2)
			flowProxyPush(t, f, c, t2)
			if n := len(f.exec[otherExec(c.ex)].requests()); n != 0 {
				t.Errorf("the other executor ran %d times", n)
			}
			for _, n := range f.rec.intents() {
				var ch Chat
				switch x := n.(type) {
				case TaskCard:
					ch = x.Chat
				case ApprovalCard:
					ch = x.Chat
				case Reply:
					ch = x.Chat
				case Reminder:
					ch = x.Chat
				default:
					continue
				}
				if ch.Channel != c.ch || ch.ChatID != "chat-a" {
					t.Errorf("%T went to %+v", n, ch)
				}
			}
		})
	}
}

// flowNewTask: a message opens task #1 on the git workspace, run in the
// workspace itself; the card answers the message, shows the steps and
// ends done.
func flowNewTask(t *testing.T, f *fixture, c combo) task.TaskInfo {
	ev := f.send(f.text(chatA, "fix login page"))
	l := f.started(c.ex)
	round := f.lastRound(chatA)
	t1 := f.taskOf(round)
	checkf(t, t1.Number == 1 && t1.Executor == c.ex && t1.Branch == "" && t1.WorkspaceID == 1, "task %+v", t1)
	checkf(t, l.req.Prompt == "fix login page" && l.req.SessionID == "" && l.req.Kind == executor.WorkspaceGit && l.req.Workspace == f.repo, "request %+v", l.req)
	end := f.endCard(round)
	checkf(t, end.State == CardDone && end.Reply == "做完了", "end card %+v", end)
	cards := f.rec.taskCards(round)
	checkf(t, len(cards) > 0 && cards[0].ReplyTo == ev.MessageID && cards[0].State == CardRunning, "first card %+v", cards)
	return t1
}

// flowFollowUpsQueue: follow-ups continue task #1 in the same session and
// workspace; while a round runs, two more queue (cards 排队中, no "还在做"
// reply) and then run in order.
func flowFollowUpsQueue(t *testing.T, f *fixture, c combo, t1 task.TaskInfo) {
	release := make(chan struct{})
	f.exec[c.ex].then(hold(release))
	r2 := f.followUp(t1, "第二轮：再改一下", false)
	l2 := f.started(c.ex)
	checkf(t, l2.req.SessionID == fmt.Sprintf("%s-session-1", c.ex) && l2.req.Prompt == "第二轮：再改一下", "follow-up request %+v", l2.req)
	replies := len(f.rec.replies())
	r3 := f.followUp(t1, "第三轮", true)
	r4 := f.followUp(t1, "第四轮", c.ch == "dingtalk")
	checkf(t, f.roundState(r3) == task.RoundQueued && f.roundState(r4) == task.RoundQueued, "rounds %s %s", f.roundState(r3), f.roundState(r4))
	checkf(t, len(f.rec.replies()) == replies, "queued follow-ups got a reply: %v", f.rec.replies()[replies:])
	for _, r := range []int64{r3, r4} {
		cards := f.rec.taskCards(r)
		checkf(t, len(cards) == 1 && cards[0].State == CardQueued && cards[0].FollowUp, "queued card %+v", cards)
	}
	close(release)
	l3 := f.started(c.ex)
	l4 := f.started(c.ex)
	checkf(t, l3.req.Prompt == "第三轮" && l4.req.Prompt == "第四轮" && l3.req.Workspace == l2.req.Workspace, "queued runs %q %q", l3.req.Prompt, l4.req.Prompt)
	for _, r := range []int64{r2, r3, r4} {
		f.waitRound(r, task.RoundDone)
	}
	checkf(t, f.tasks() == 1, "tasks = %d", f.tasks())
}

// flowNewAndWorkspace: /new makes the next message a new task (#2, git);
// /ws 2 switches the chat to the plain folder, where the next message
// opens #3, while the other workspace's tasks stay where they are.
func flowNewAndWorkspace(t *testing.T, f *fixture, c combo) task.TaskInfo {
	f.send(f.text(chatA, "/new"))
	checkf(t, f.lastReply().Kind == ReplyNewNext, "/new reply %+v", f.lastReply())
	f.send(f.text(chatA, "add tests"))
	f.started(c.ex)
	r := f.lastRound(chatA)
	t2 := f.taskOf(r)
	checkf(t, t2.Number == 2 && t2.WorkspaceID == 1, "task after /new %+v", t2)
	f.waitRound(r, task.RoundDone)

	f.send(f.text(chatA, "/ws"))
	list := f.lastReply()
	checkf(t, list.Kind == ReplyWorkspaces && len(list.Workspaces) == 2 && list.Current == 1, "/ws %+v", list)
	f.send(f.text(chatA, "/ws 2"))
	checkf(t, f.lastReply().Kind == ReplyWorkspaceSwitched, "/ws 2 %+v", f.lastReply())
	f.exec[c.ex].then(writeFile("周报/12月.md", "本周进展\n", done("周报写好了")))
	f.send(f.text(chatA, "整理周报"))
	l := f.started(c.ex)
	r3 := f.lastRound(chatA)
	t3 := f.taskOf(r3)
	checkf(t, t3.Number == 3 && t3.WorkspaceID == 2 && t3.Branch == "" && l.req.Kind == executor.WorkspacePlain && l.req.Workspace == f.plain, "plain task %+v %+v", t3, l.req)
	end := f.endCard(r3)
	checkf(t, end.State == CardDone, "plain end card %+v", end)
	_, err := os.Stat(filepath.Join(f.plain, "周报", "12月.md"))
	checkf(t, err == nil, "the AI's file is not in the workspace: %v", err)
	f.send(f.text(chatA, "/ws 1"))
	return t2
}

// flowApproveAndGrant: an ask-first action gets an approval card; after
// the owner approves, the round's next ask-first action goes through.
func flowApproveAndGrant(t *testing.T, f *fixture, c combo, t2 task.TaskInfo) {
	if c.ex == task.Kiro {
		f.exec[c.ex].then(ask(askInstall), ask(askUpload))
	} else {
		f.exec[c.ex].then(ask(askInstall, askUpload))
	}
	r := f.followUp(t2, "装依赖再上传", c.ch == "dingtalk")
	l := f.started(c.ex)
	a := f.pendingApproval(t2.ID)
	last := f.approvalCardOf(a.ID)
	checkf(t, last.ApprovalID == a.ID && last.State == "pending" && last.RuleID == "ask.dependency" && last.Push == nil, "approval card %+v", last)
	f.settled(c, l)
	f.decide(c, a, true, false)
	cont := f.continued(c, l)
	f.waitRound(r, task.RoundDone)
	if c.ex == task.Kiro {
		checkf(t, cont.req.Prompt == kiro.ApprovedPrompt(a.Summary), "continuation prompt %q", cont.req.Prompt)
	}
	got := fmt.Sprint(verdicts(cont.judgements()))
	want := map[task.Executor]string{task.Kiro: "[accept]", task.Codex: "[accept accept]"}[c.ex]
	checkf(t, got == want, "verdicts %s, want %s", got, want)
	checkf(t, f.count(`SELECT COUNT(*) FROM approval WHERE round_id=?`, r) == 1, "approvals in the round")
	decided, _ := f.store.Approval(f.ctx, a.ID)
	wantSource := map[string]task.Source{"lark": task.SourceButton, "dingtalk": task.SourceReply}[string(c.ch)]
	checkf(t, decided.State == task.Approved && decided.Source == wantSource, "approval %+v", decided)
}
