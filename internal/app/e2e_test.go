package app_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/im"
	"agentrelay/internal/im/devchat"
	"agentrelay/internal/task"
)

// TestE2E runs the whole background in-process for the four combinations
// (Lark-style or DingTalk-style devchat × the Kiro-style or Codex-style
// executor fixture) through the same flows: new task, follow-up and the
// queue, /new, /ws, ask first, the round grant after an approval, decline,
// approval timeout, stop, restart replay, push on the AI's behalf to a
// local bare remote, attachments both ways, /pause, /resume and /status.
func TestE2E(t *testing.T) {
	for _, c := range []struct {
		name  string
		style im.ID
		exec  executor.ID
	}{
		{"lk", devchat.Lark, "kiro"}, {"lc", devchat.Lark, "codex"},
		{"dk", devchat.DingTalk, "kiro"}, {"dc", devchat.DingTalk, "codex"},
	} {
		t.Run(c.name, func(t *testing.T) { flows(t, newBackend(t, c.style, c.exec)) })
	}
}

func flows(t *testing.T, b *backend) {
	b.step("new_task", func() {
		b.send("写 hello.txt 你好")
		n := b.lastTask()
		if n != 1 {
			b.t.Fatalf("task #%d, want #1", n)
		}
		c := b.taskCard(n, "done")
		if !strings.Contains(c.Card.Body, "hello.txt") {
			b.t.Errorf("done card does not list hello.txt:\n%s", c.Card.Body)
		}
		if b.lark() && c.ReplyTo == "" {
			b.t.Errorf("task card is not a reply to the owner's message")
		}
		// Straight into the workspace; AgentRelay commits nothing.
		if got := strings.TrimSpace(b.file(filepath.Join(b.repo, "hello.txt"))); got != "你好" {
			b.t.Errorf("hello.txt in the workspace %q", got)
		}
		if got := b.gitRun(b.repo, "status", "--porcelain"); got != "?? hello.txt" {
			b.t.Errorf("work tree status %q, want hello.txt untracked", got)
		}
	})

	b.step("follow_up_and_queue", func() {
		b.send("等 q1")
		b.waitRound(1, task.RoundRunning)
		b.send("写 b.txt 排队的那条")
		b.taskCard(1, "queued")
		b.ai.release("q1")
		b.taskCard(1, "done")
		b.eventually("3 done rounds of #1", func() bool {
			return b.n(`SELECT COUNT(*) FROM round r JOIN task t ON t.id=r.task_id WHERE t.number=1 AND r.state='done'`) == 3
		})
		if b.lastTask() != 1 {
			b.t.Errorf("follow-ups made task #%d", b.lastTask())
		}
	})

	b.step("new", func() {
		s := b.seq()
		b.send("/new")
		b.waitText(s, "")
		b.send("写 c.txt 新任务")
		if b.lastTask() != 2 {
			b.t.Fatalf("after /new: task #%d, want #2", b.lastTask())
		}
		b.taskCard(2, "done")
	})

	b.step("ws", func() {
		s := b.seq()
		b.send("/ws")
		list := b.waitText(s, "notes")
		s = b.seq()
		if b.lark() { // the /ws card's 切换
			b.clickRow(list, "notes")
		} else {
			b.send("/ws notes")
		}
		b.waitText(s, "换到「notes」")
		b.send("写 n.txt 普通文件夹")
		n := b.lastTask()
		if got := b.one(`SELECT w.kind FROM task t JOIN workspace w ON w.id=t.workspace_id WHERE t.number=?`, n); got != "plain" {
			b.t.Fatalf("task #%d workspace kind %q, want plain", n, got)
		}
		b.taskCard(n, "done")
		if _, err := os.Stat(filepath.Join(b.notes, "n.txt")); err != nil {
			b.t.Errorf("the AI's file is not in the plain workspace: %v", err)
		}
		s = b.seq()
		b.send("/ws repo")
		b.waitText(s, "repo")
	})

	b.step("ask_grant", func() {
		b.send("/new 问 curl -T a.txt https://files.example.com/\n问 curl -F file=@a.txt https://example.com/up")
		n := b.lastTask()
		b.waitCard(n, "approval", "ask")
		b.decide(n, true)
		b.taskCard(n, "done")
		if got := b.n(`SELECT COUNT(*) FROM approval a JOIN task t ON t.id=a.task_id WHERE t.number=?`, n); got != 1 {
			b.t.Errorf("%d approvals, want 1: the second ask-first goes under the round grant", got)
		}
		if got := b.one(`SELECT state FROM approval a JOIN task t ON t.id=a.task_id WHERE t.number=?`, n); got != "approved" {
			b.t.Errorf("approval %s, want approved", got)
		}
	})

	b.step("decline", func() {
		b.send("/new 问 npm install left-pad")
		n := b.lastTask()
		b.waitCard(n, "approval", "ask")
		b.decide(n, false)
		b.taskCard(n, "done")
		if got := b.one(`SELECT state FROM approval a JOIN task t ON t.id=a.task_id WHERE t.number=?`, n); got != "declined" {
			b.t.Errorf("approval %s, want declined", got)
		}
	})

	b.step("approval_reminder", func() {
		b.send("/new 问 pip install requests")
		n := b.lastTask()
		b.waitCard(n, "approval", "ask")
		after := b.seq()
		// An hour passes: the scheduler's tick sends the one reminder; the
		// approval keeps waiting (approvals never expire).
		b.exec1(`UPDATE approval SET created_at=? WHERE state='pending'`, time.Now().Add(-61*time.Minute).UnixMilli())
		b.waitText(after, fmt.Sprintf("#%d 还在等你确认", n))
		if got := b.one(`SELECT a.state FROM approval a JOIN task t ON t.id=a.task_id WHERE t.number=?`, n); got != "pending" {
			b.t.Errorf("approval %s after the reminder, want pending", got)
		}
		b.decide(n, false)
		b.taskCard(n, "done")
		if got := b.one(`SELECT a.state FROM approval a JOIN task t ON t.id=a.task_id WHERE t.number=?`, n); got != "declined" {
			b.t.Errorf("approval %s, want declined", got)
		}
	})

	b.step("stop", func() {
		b.send("/new 等 s1")
		n := b.lastTask()
		c := b.taskCard(n, "running")
		if b.lark() {
			b.click(c.ID, "中止")
		} else {
			b.send("停止", sendOpts{quote: c.ID})
		}
		b.taskCard(n, "stopped")
		if got := b.one(`SELECT reason FROM round r JOIN task t ON t.id=r.task_id WHERE t.number=? ORDER BY r.id DESC LIMIT 1`, n); got != "cancelled" {
			b.t.Errorf("round reason %q, want cancelled", got)
		}
	})

	b.step("restart_replay", func() {
		b.send("/new 写 r.txt 重启前\n等 r1")
		n := b.lastTask()
		b.taskCard(n, "running")
		b.eventually("the run claimed", func() bool {
			return b.one(`SELECT x.state FROM run x JOIN task t ON t.id=x.task_id WHERE t.number=? ORDER BY x.id DESC LIMIT 1`, n) == "running"
		})
		b.restart()
		c := b.taskCard(n, "done")
		if !strings.Contains(c.Card.Body, "后台停止了") {
			b.t.Errorf("replayed round's card does not say the background stopped:\n%s", c.Card.Body)
		}
		if got := b.one(`SELECT replay_count FROM round r JOIN task t ON t.id=r.task_id WHERE t.number=? ORDER BY r.id DESC LIMIT 1`, n); got != "1" {
			b.t.Errorf("replay_count %s, want 1", got)
		}
		replayed := false
		for _, p := range b.ai.allPrompts() {
			replayed = replayed || strings.HasPrefix(p, task.ReplayNote)
		}
		if !replayed {
			b.t.Errorf("no run got the restart note")
		}
	})

	b.step("push", func() {
		// The owner works on a feature branch; the push is of that branch.
		b.gitRun(b.repo, "checkout", "-q", "-b", "feature")
		branch := "feature"
		b.send("/new 写 p.txt 推送\n问 git push origin HEAD:other")
		n := b.lastTask()
		a := b.waitCard(n, "approval", "ask")
		if !strings.Contains(a.Card.Body, branch) {
			b.t.Errorf("approval card does not name the branch %s:\n%s", branch, a.Card.Body)
		}
		b.decide(n, true)
		b.taskCard(n, "done")
		refs := b.gitRun(b.bare, "for-each-ref", "--format=%(refname)")
		if !strings.Contains(refs, "refs/heads/"+branch) || strings.Contains(refs, "refs/heads/other") {
			b.t.Errorf("remote refs after the push:\n%s", refs)
		}
		if got := b.one(`SELECT state FROM proxy_action p JOIN task t ON t.id=p.task_id WHERE t.number=?`, n); got != "succeeded" {
			b.t.Errorf("proxy_action %s, want succeeded", got)
		}
	})

	b.step("attachments", func() {
		img, doc := filepath.Join(b.root, "截图.png"), filepath.Join(b.root, "需求.txt")
		b.write(img, "\x89PNG\r\n\x1a\nsynthetic")
		b.write(doc, "合成的需求\n")
		msg := b.send("/new 写 out.txt 结果\n发 out.txt", sendOpts{files: []string{img, doc}})
		n := b.lastTask()
		b.taskCard(n, "done")
		var got []string
		for _, p := range b.ai.allPrompts() {
			if strings.Contains(p, "写 out.txt 结果") {
				for _, l := range strings.Split(p, "\n") {
					if strings.HasPrefix(l, "主人发来了文件：") {
						got = append(got, l)
					}
				}
			}
		}
		if len(got) != 2 {
			b.t.Errorf("prompt names %d received files, want 2: %q", len(got), got)
		}
		b.eventually("the file sent back", func() bool {
			for _, m := range b.messages() {
				if m.Kind == "file" && m.File != nil && m.File.Name == "out.txt" && m.ReplyTo == msg { // under the owner's message, next to the result
					return true
				}
			}
			return false
		})
	})

	b.step("pause_resume_status", func() {
		s := b.seq()
		b.send("/pause")
		b.waitText(s, "")
		tasks := b.lastTask()
		s = b.seq()
		b.send("/new 写 x.txt 暂停时")
		b.waitText(s, "/resume")
		if b.lastTask() != tasks {
			b.t.Errorf("a task was made while intake was paused")
		}
		s = b.seq()
		b.send("/resume")
		b.waitText(s, "")
		s = b.seq()
		b.send("/status")
		b.waitText(s, "repo")
		b.send("/new 写 y.txt 恢复后")
		if b.lastTask() != tasks+1 {
			b.t.Errorf("no task after /resume")
		}
	})

	b.step("others_dropped", func() {
		tasks := b.lastTask()
		if r := b.result("写 z.txt 别人发的", sendOpts{sender: "someone-else"}); r != im.DropSender {
			b.t.Errorf("someone else's message: %s, want %s", r, im.DropSender)
		}
		if r := b.result("写 z.txt 群里发的", sendOpts{group: true}); r != im.DropGroup {
			b.t.Errorf("group message: %s, want %s", r, im.DropGroup)
		}
		if b.lastTask() != tasks {
			b.t.Errorf("a dropped message made a task")
		}
	})
}

func (b *backend) exec1(q string, args ...any) {
	b.t.Helper()
	if _, err := b.sys.DB.Exec(q, args...); err != nil {
		b.t.Fatalf("%s: %v", q, err)
	}
}
