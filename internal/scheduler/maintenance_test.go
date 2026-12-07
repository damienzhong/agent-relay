package scheduler

import (
	"os/exec"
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
