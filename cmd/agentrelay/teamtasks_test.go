package main

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
)

// busyRun writes one AI team dispatch under way into the background's
// database (synthetic rows, foreign keys off) and returns a func that ends
// it.
func busyRun(t *testing.T, dir string) func() {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+app.DatabasePath(dir)+"?_pragma=busy_timeout(30000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Now().Add(-90 * time.Second).UnixMilli()
	for _, q := range []string{
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, created_at, updated_at)
		 VALUES (7, 1, 1, '账本 · 查询与筛选', 'PR #1', 'v.md', 'x', 'v', 'digest', 'pending', 'b', 1, 1, '[]', 'd7', 'review', 0, 0)`,
		`INSERT INTO team_run (id, task_id, attempt_id, member_id, tool, session_id, session_key, write_dir, auto, state, pid, created_at, started_at)
		 VALUES (1, 7, 1, 1, 'kiro', 'sess_x', 'k', '/x', 1, 'sent', 1, ?, ?)`,
	} {
		if _, err := db.Exec("PRAGMA foreign_keys=OFF"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(q, now, now); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return func() {
		if _, err := db.Exec("UPDATE team_run SET state='ended' WHERE id=1"); err != nil {
			t.Error(err)
		}
	}
}

// status and doctor list the AI team's dispatches under way; stop waits
// for them (and for phone tasks being done), saying which, and --now does
// not wait.
func TestTeamTasksStatusAndStop(t *testing.T) {
	h := newHarness(t)
	ready := make(chan struct{})
	h.daemon(t, app.Options{Ready: func() { close(ready) }})
	<-ready
	end := busyRun(t, h.dir)
	if code := h.c.run("status", nil); code != 0 {
		t.Fatalf("status = %d: %s", code, h.err)
	}
	if out := h.out.String(); !strings.Contains(out, "协作任务（AI 团队）：") || !strings.Contains(out, "T-7 账本 · 查询与筛选") ||
		!strings.Contains(out, "会话 sess_x") || !strings.Contains(out, "已执行 1m3") {
		t.Fatalf("status:\n%s", out)
	}
	h.out.Reset()
	done := make(chan int, 1)
	go func() { done <- h.c.run("stop", nil) }()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(h.out.String(), "还有 1 件任务在做") {
		if time.Now().After(deadline) {
			t.Fatalf("stop did not say it waits:\n%s", h.out)
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	// It says which task and how long it has run, how to give up or stop
	// now; while the list does not change it does not print it again.
	if out := h.out.String(); !strings.Contains(out, "T-7 账本 · 查询与筛选") || !strings.Contains(out, "已执行 1m3") ||
		!strings.Contains(out, "Ctrl-C 取消，或用 agentrelay stop --now 立即停") || strings.Count(out, "还有 1 件任务在做") != 1 {
		t.Fatalf("stop while waiting:\n%s", out)
	}
	if _, err := h.ping(t); err != nil {
		t.Fatalf("the background stopped while a team task ran: %v", err)
	}
	select {
	case code := <-done:
		t.Fatalf("stop returned %d while a team task ran", code)
	default:
	}
	end()
	if code := <-done; code != 0 || !strings.Contains(h.out.String(), "任务都做完了") || !strings.Contains(h.out.String(), "后台已停止") {
		t.Fatalf("stop = %d:\n%s", code, h.out)
	}
}

// While the tasks do not change, a waiting stop lists them again every
// stopRefresh, so how long they have run stays current.
func TestStopListsAgain(t *testing.T) {
	h := newHarness(t)
	h.c.stopRefresh = 50 * time.Millisecond
	ready := make(chan struct{})
	h.daemon(t, app.Options{Ready: func() { close(ready) }})
	<-ready
	end := busyRun(t, h.dir)
	done := make(chan int, 1)
	go func() { done <- h.c.run("stop", nil) }()
	deadline := time.Now().Add(10 * time.Second)
	for strings.Count(h.out.String(), "还有 1 件任务在做") < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("stop did not list the task again:\n%s", h.out)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := strings.Count(h.out.String(), "Ctrl-C 取消"); n < 2 {
		t.Fatalf("hint printed %d times:\n%s", n, h.out)
	}
	end()
	if code := <-done; code != 0 {
		t.Fatalf("stop = %d:\n%s", code, h.out)
	}
}

func TestStopNowDoesNotWait(t *testing.T) {
	h := newHarness(t)
	ready := make(chan struct{})
	h.daemon(t, app.Options{Ready: func() { close(ready) }})
	<-ready
	busyRun(t, h.dir)
	if code := h.c.run("stop", []string{"--now"}); code != 0 || strings.Contains(h.out.String(), "还有") || !strings.Contains(h.out.String(), "后台已停止") {
		t.Fatalf("stop --now = %d:\n%s", code, h.out)
	}
}

// The lines a stop waits for: phone tasks being done and team tasks; not
// the ones waiting for the owner or queued.
func TestBusyLines(t *testing.T) {
	st := &control.Status{Tasks: []control.Task{{Number: 3, State: "running", Since: time.Now()}, {Number: 4, State: "waiting_approval"}, {Number: 5, State: "queued"}},
		TeamTasks: []control.TeamTask{{Code: "T-2", Title: "x", Member: "独立验收", Tool: "kiro", Since: time.Now()}}}
	got := busyTasks(st)
	if len(got) != 2 || got[0].key != "#3" || !strings.Contains(got[0].line, "#3") || !strings.Contains(got[0].line, "正在做（") ||
		got[1].key != "T-2 独立验收" || !strings.Contains(got[1].line, "T-2 x · 独立验收（Kiro）· 会话 新的专属会话 · 已执行 ") {
		t.Fatalf("%q", got)
	}
}
