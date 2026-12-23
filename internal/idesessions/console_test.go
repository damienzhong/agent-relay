package idesessions

import (
	"testing"
	"time"

	"agentrelay/internal/task"
)

// 对话 lists the IDE sessions no task has yet, reads one without touching
// it, and takes it over once: the second time it is the same task.
func TestConsoleSessions(t *testing.T) {
	f := newFixture(t, task.Kiro)
	f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now().Add(-time.Hour),
		say("user", "把登录页的按钮改成蓝色"), toolUse("fs_read login.html"), toolResult("<html>…"), say("assistant", "改好了"))
	ss, err := f.svc.ConsoleSessions(f.ctx)
	if err != nil || len(ss) != 1 || ss[0].ID != sessA || ss[0].Title != "修登录页" || ss[0].Workspace != "notes" {
		t.Fatalf("sessions %+v %v", ss, err)
	}
	_, turns, err := f.svc.ConsoleTurns(f.ctx, sessA)
	if err != nil || len(turns) != 1 || turns[0].User != "把登录页的按钮改成蓝色" || turns[0].Last != "改好了" {
		t.Fatalf("turns %+v %v", turns, err)
	}
	id, why, err := f.svc.ConsoleUse(f.ctx, 1, sessA, "console-use:a")
	if err != nil || id == 0 || why != "" {
		t.Fatalf("use: %d %q %v", id, why, err)
	}
	again, _, err := f.svc.ConsoleUse(f.ctx, 1, sessA, "console-use:b")
	if err != nil || again != id {
		t.Fatalf("second use: %d (first %d) %v", again, id, err)
	}
	if ss, _ := f.svc.ConsoleSessions(f.ctx); len(ss) != 0 {
		t.Fatalf("a session taken over is still listed: %+v", ss)
	}
	if id, why, _ := f.svc.ConsoleUse(f.ctx, 1, "sess_00000000-0000-4000-8000-0000000000ff", "console-use:c"); id != 0 || why == "" {
		t.Fatalf("a gone session: %d %q", id, why)
	}
}
