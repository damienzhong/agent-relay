package scheduler

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/task"
)

// tree lists every path under dir with its contents, for "unchanged".
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			out = append(out, rel+"/")
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out = append(out, rel+"="+string(b))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// TestDailyCleanupRemovesIdleInboxes (design「数据模型」: 收件目录按
// task.last_activity_at 7 天清理): of two tasks whose last round was 8 and
// 6 days ago, only the first loses its inbox inbox/<n>/ and its dedicated
// Kiro agent configuration; a task with a queued round keeps both; the
// workspace is not touched. The cleaned task's next round makes its inbox
// again.
func TestDailyCleanupRemovesIdleInboxes(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	kiroEx := f.exec[task.Kiro]
	newTask := func(text string, p play) task.TaskInfo {
		t.Helper()
		kiroEx.then(p)
		f.send(f.text(chatA, "/new "+text))
		f.started(task.Kiro)
		return f.taskOf(f.lastRound(chatA))
	}
	old := newTask("old task", writeFile("old.txt", "AI 写的\n", done("做完了")))
	f.waitRound(old.LatestRoundID, task.RoundDone)
	recent := newTask("recent task", done("做完了"))
	f.waitRound(recent.LatestRoundID, task.RoundDone)
	release := make(chan struct{})
	busy := newTask("busy task", hold(release))
	queued := f.followUp(busy, "排队的一轮", true)
	if got := f.roundState(queued); got != task.RoundQueued {
		t.Fatalf("follow-up %s", got)
	}
	kiroHome := f.s.cfg.KiroHome
	for _, tk := range []task.TaskInfo{old, recent, busy} {
		f.writeTo(filepath.Join(f.inbox(tk), "1-1-附件.txt"), "附件\n")
		f.writeTo(kiro.AgentFile(kiroHome, tk.Number), "{}")
	}
	before := tree(t, f.repo)
	f.clock.Advance(8 * 24 * time.Hour)
	f.sql(`UPDATE task SET last_activity_at=? WHERE id=?`, f.clock.Now().Add(-6*24*time.Hour).UnixMilli(), recent.ID)

	f.s.Daily(f.ctx)

	gone := func(p string) bool { _, err := os.Lstat(p); return os.IsNotExist(err) }
	if !gone(f.inbox(old)) || !gone(kiro.AgentFile(kiroHome, old.Number)) {
		t.Errorf("#%d idle for 8 days kept its inbox or agent configuration", old.Number)
	}
	for _, tk := range []task.TaskInfo{recent, busy} {
		if gone(f.inbox(tk)) || gone(kiro.AgentFile(kiroHome, tk.Number)) {
			t.Errorf("#%d lost its inbox or agent configuration", tk.Number)
		}
	}
	if after := tree(t, f.repo); after != before {
		t.Errorf("the workspace changed:\n%s\nwant\n%s", after, before)
	}
	f.readIs(filepath.Join(f.repo, "old.txt"), "AI 写的\n")

	close(release)
	f.started(task.Kiro) // the queued round of the busy task
	f.waitRound(queued, task.RoundDone)
	r := f.followUp(old, "接着做", true)
	l := f.started(task.Kiro)
	if l.req.Workspace != f.repo || l.req.Inbox != f.inbox(old) {
		t.Errorf("request %+v", l.req)
	}
	f.waitRound(r, task.RoundDone)
	if gone(f.inbox(old)) {
		t.Errorf("inbox of #%d not made again", old.Number)
	}
	if n := fmt.Sprint(old.Number); filepath.Base(f.inbox(old)) != n {
		t.Errorf("inbox %s", f.inbox(old))
	}
}
