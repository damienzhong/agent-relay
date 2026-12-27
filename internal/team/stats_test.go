package team

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// 工作台的四个数：两周里做完几件、几件返工过、每件的 AI 用时、本月花的额度；
// 每天一根柱子。别的团队、没做完的、更早的都不算。
func TestStatsOf(t *testing.T) {
	f := newMemFx(t)
	now := time.Date(2026, 12, 25, 15, 0, 0, 0, time.Local)
	closeAt := func(task int64, at time.Time) {
		t.Helper()
		if _, err := f.db.Exec("UPDATE team_task SET updated_at=? WHERE id=?", at.UnixMilli(), task); err != nil {
			t.Fatal(err)
		}
	}
	tid := f.team.ID
	// Today: one done in one develop round; yesterday: one that needed a fix.
	f.at = now.Add(-2 * time.Hour)
	closeAt(f.work(tid, f.dev.ID, StepDevelop, "kiro", 1), now.Add(-time.Hour))
	f.at = now.Add(-26 * time.Hour)
	fixed := f.work(tid, f.dev.ID, StepDevelop, "kiro", 1)
	f.at = now.Add(-25 * time.Hour)
	f.workOn(fixed, f.dev.ID, StepFix)
	closeAt(fixed, now.Add(-24*time.Hour))
	// Three weeks ago: the two weeks before.
	f.at = now.AddDate(0, 0, -20)
	closeAt(f.work(tid, f.dev.ID, StepDevelop, "kiro", 2), now.AddDate(0, 0, -20))
	// Not counted: another team's, an open one.
	f.at = now.Add(-time.Hour)
	closeAt(f.work(f.other.ID, f.dev.ID, StepDevelop, "kiro", 1), now.Add(-time.Hour))
	open := f.work(tid, f.dev.ID, StepDevelop, "kiro", 1)
	if _, err := f.db.Exec("UPDATE team_task SET state='ready', updated_at=? WHERE id=?", now.UnixMilli(), open); err != nil {
		t.Fatal(err)
	}
	v, err := StatsOf(context.Background(), f.db, tid, now)
	if err != nil {
		t.Fatal(err)
	}
	if v.Done != 2 || v.DonePrev != 1 || v.Reworked != 1 {
		t.Fatalf("done %+v", v)
	}
	// 30 minutes a run: one run today, two (develop + fix) yesterday.
	if v.Avg != 45*60000 || v.AvgPrev != 60*60000 {
		t.Fatalf("avg %d prev %d", v.Avg, v.AvgPrev)
	}
	if len(v.Days) != StatDays || v.Days[StatDays-1].Done != 1 || v.Days[StatDays-2].Done != 1 || v.Days[StatDays-2].Rework != 1 {
		t.Fatalf("days %+v", v.Days)
	}
	if want := time.Date(2026, 12, 12, 0, 0, 0, 0, time.Local).UnixMilli(); v.Days[0].At != want {
		t.Fatalf("first day %d want %d", v.Days[0].At, want)
	}
	// 1.5 credits a run this month (since 12-01): today 1, yesterday 2,
	// 12-05 2, the open one 1; not the other team's.
	if v.Month != 9 {
		t.Fatalf("month %v", v.Month)
	}
	empty, err := StatsOf(context.Background(), f.db, 999, now)
	if err != nil || empty.Done != 0 || empty.Avg != 0 || len(empty.Days) != StatDays {
		t.Fatalf("empty %+v %v", empty, err)
	}
}

// workOn adds one more step of kind to task, with one 30-minute run at f.at.
func (f *memFx) workOn(task, member int64, kind string) {
	f.t.Helper()
	f.step++
	r, err := f.db.Exec(`INSERT INTO team_step(task_id,kind,member_id,member,round,input_version,state) VALUES(?,?,?,?,1,?,'reported')`, task, kind, member, `{}`, fmt.Sprint("fix", f.step))
	if err != nil {
		f.t.Fatal(err)
	}
	step, _ := r.LastInsertId()
	r, _ = f.db.Exec("INSERT INTO team_attempt(step_id,n,mode,state,created_at) VALUES(?,1,'auto','reported',0)", step)
	att, _ := r.LastInsertId()
	at := f.at.UnixMilli()
	if _, err := f.db.Exec(`INSERT INTO team_run(task_id,attempt_id,member_id,tool,session_id,session_key,write_dir,auto,state,created_at,started_at,ended_at,credits,outcome) VALUES(?,?,?,'kiro','','k2','/x',1,'ended',?,?,?,1.5,'done')`,
		task, att, member, at, at, at+30*60000); err != nil {
		f.t.Fatal(err)
	}
}
