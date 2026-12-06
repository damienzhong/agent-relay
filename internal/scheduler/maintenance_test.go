package scheduler

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/proc"
	"agentrelay/internal/task"
)

// TestReapLeftoverChecksStartTime: a leftover executor process is stopped
// only when its PID still has the recorded start time; a reused PID is
// left alone.
func TestReapLeftoverChecksStartTime(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	t.Cleanup(func() { cmd.Process.Kill() })
	pid := cmd.Process.Pid
	started, err := proc.StartTime(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := reapLeftover(pid, started.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-waited:
		t.Fatal("a process with another start time was stopped")
	case <-time.After(200 * time.Millisecond):
	}
	if err := reapLeftover(pid, started); err != nil {
		t.Fatal(err)
	}
	select {
	case <-waited:
	case <-time.After(10 * time.Second):
		t.Fatal("the leftover process is still running")
	}
}

// TestDailyPurgesOldAudit: audit rows older than 90 days are deleted whole,
// younger ones stay.
func TestDailyPurgesOldAudit(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	now := f.clock.Now()
	for _, age := range []time.Duration{91 * 24 * time.Hour, 89 * 24 * time.Hour} {
		if err := f.store.AppendAudit(f.ctx, task.AuditEvent{At: now.Add(-age), Type: task.AuditIntakePaused}); err != nil {
			t.Fatal(err)
		}
	}
	f.s.Daily(f.ctx)
	if n := f.count(`SELECT COUNT(*) FROM audit_event`); n != 1 {
		t.Errorf("rows after purge = %d", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM audit_event WHERE at < ?`, now.Add(-90*24*time.Hour).UnixMilli()); n != 0 {
		t.Errorf("old rows left = %d", n)
	}
}

// TestUnjudgedAuditsExecutorAuto: an action Codex ran without asking is
// graded afterwards and audited with decision source executor_auto.
func TestUnjudgedAuditsExecutorAuto(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Codex)
	f.exec[task.Codex].then(hold(nil))
	f.send(f.text(chatA, "跑测试"))
	l := f.started(task.Codex)
	f.s.Unjudged(l.req, executor.ActionRequest{Action: command("go test ./...")})
	f.eventually("the executor_auto row", func() bool {
		return f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type=? AND decision_source=? AND decision='allow'
			AND rule_id='allow.default' AND target='go test'`, AuditActionJudged, JudgedExecutorAuto) == 1
	})
}

// TestCheckCodexDir: the copy's .codex/ must match the task's baseline.
func TestCheckCodexDir(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.send(f.text(chatA, "改 a.txt"))
	git := f.started(task.Codex)
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	f.send(f.text(chatA, "/ws 2"))
	f.send(f.text(chatA, "改周报"))
	plain := f.started(task.Codex)
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	for _, l := range []*live{git, plain} {
		if err := f.s.CheckCodexDir(f.ctx, l.req); err != nil {
			t.Fatalf("#%d untouched: %v", l.req.Task, err)
		}
		dir := filepath.Join(l.req.CopyPath, ".codex")
		f.writeTo(filepath.Join(dir, "config.toml"), "approval_policy = \"never\"\n")
		if err := f.s.CheckCodexDir(f.ctx, l.req); err == nil {
			t.Errorf("#%d: a new .codex/ passed", l.req.Task)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := f.s.CheckCodexDir(f.ctx, l.req); err != nil {
			t.Errorf("#%d after removing .codex/: %v", l.req.Task, err)
		}
	}
	if dir, err := f.s.RepoGitDir(git.req.Task); err != nil || dir != filepath.Join(f.repo, ".git") {
		t.Errorf("RepoGitDir = %q, %v", dir, err)
	}
	if _, err := f.s.RepoGitDir(plain.req.Task); err == nil {
		t.Error("RepoGitDir of a plain task")
	}
}
