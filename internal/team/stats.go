package team

import (
	"context"
	"database/sql"
	"time"
)

// 团队工作台的四个数 (v24 14b-bench): what the team finished in the past
// two weeks, how much of it passed first time, the AI time per task and
// what it spent this month, with a bar per day. Read from the records;
// nothing is asked of a model.

// StatDays is how many days the workbench looks back.
const StatDays = 14

// Stats is the workbench's numbers for one team.
type Stats struct {
	// Done: tasks closed in the past StatDays days; DonePrev the StatDays
	// before them.
	Done     int `json:"done"`
	DonePrev int `json:"done_prev"`
	// Reworked: of Done, the tasks that went back for a fix at least once.
	Reworked int `json:"reworked"`
	// Avg, AvgPrev: the AI's working time per done task, in milliseconds
	// (0 with no done task).
	Avg     int64 `json:"avg"`
	AvgPrev int64 `json:"avg_prev"`
	// Month: credits the team spent since the 1st of this month: its
	// tasks' runs, its regular checks and its retros.
	Month float64 `json:"month"`
	// Days are the past StatDays days, the oldest first, today last.
	Days []StatDay `json:"days"`
}

// StatDay is one bar of 这两周.
type StatDay struct {
	At     int64 `json:"at"` // local midnight
	Done   int   `json:"done"`
	Rework int   `json:"rework"` // fix rounds started that day
}

// StatsOf reads the numbers of team at now (its local time zone).
func StatsOf(ctx context.Context, db *sql.DB, teamID int64, now time.Time) (Stats, error) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	start := today.AddDate(0, 0, -(StatDays - 1))
	prev := start.AddDate(0, 0, -StatDays)
	v := Stats{Days: make([]StatDay, StatDays)}
	for i := range v.Days {
		v.Days[i].At = start.AddDate(0, 0, i).UnixMilli()
	}
	day := func(ms int64) int {
		t := time.UnixMilli(ms).In(now.Location())
		d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, now.Location())
		return int(d.Sub(start).Hours()/24 + 0.5)
	}
	rows, err := db.QueryContext(ctx, `SELECT t.updated_at,
 (SELECT COUNT(*) FROM team_step s WHERE s.task_id=t.id AND s.kind=?),
 (SELECT COALESCE(SUM(CASE WHEN r.started_at>0 AND r.ended_at>r.started_at THEN r.ended_at-r.started_at ELSE 0 END),0) FROM team_run r WHERE r.task_id=t.id)
 FROM team_task t WHERE t.team_id=? AND t.state='closed' AND t.updated_at>=?`, StepFix, teamID, prev.UnixMilli())
	if err != nil {
		return v, err
	}
	var sum, sumPrev int64
	for rows.Next() {
		var at, millis int64
		var fixes int
		if err := rows.Scan(&at, &fixes, &millis); err != nil {
			rows.Close()
			return v, err
		}
		if at < start.UnixMilli() {
			v.DonePrev++
			sumPrev += millis
			continue
		}
		v.Done++
		sum += millis
		if fixes > 0 {
			v.Reworked++
		}
		if i := day(at); i >= 0 && i < StatDays {
			v.Days[i].Done++
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return v, err
	}
	if v.Done > 0 {
		v.Avg = sum / int64(v.Done)
	}
	if v.DonePrev > 0 {
		v.AvgPrev = sumPrev / int64(v.DonePrev)
	}
	// A fix round counts on the day its first run was made.
	rows, err = db.QueryContext(ctx, `SELECT MIN(r.created_at) FROM team_step s JOIN team_task t ON t.id=s.task_id
 JOIN team_attempt a ON a.step_id=s.id JOIN team_run r ON r.attempt_id=a.id
 WHERE t.team_id=? AND s.kind=? GROUP BY s.id HAVING MIN(r.created_at)>=?`, teamID, StepFix, start.UnixMilli())
	if err != nil {
		return v, err
	}
	for rows.Next() {
		var at int64
		if err := rows.Scan(&at); err != nil {
			rows.Close()
			return v, err
		}
		if i := day(at); i >= 0 && i < StatDays {
			v.Days[i].Rework++
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return v, err
	}
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	m := month.UnixMilli()
	err = db.QueryRowContext(ctx, `SELECT
 (SELECT COALESCE(SUM(r.credits),0) FROM team_run r JOIN team_task t ON t.id=r.task_id WHERE t.team_id=? AND r.created_at>=?)
 + (SELECT COALESCE(SUM(credits),0) FROM team_check WHERE team_id=? AND started_at>=?)
 + (SELECT COALESCE(SUM(credits),0) FROM team_retro WHERE team_id=? AND started_at>=?)`, teamID, m, teamID, m, teamID, m).Scan(&v.Month)
	return v, err
}
