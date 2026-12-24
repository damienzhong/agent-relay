package team

import (
	"context"
	"database/sql"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// 长期团队（v7 第 7 步，需求 94、95）：a team with a long-term goal (Long)
// is a long-term team, such as 运维. It never "finishes": the goal stays,
// and its member checks the key results (KR) at the times set here, woken
// by AgentRelay's local timer. Nothing here calls a model.

// Long is a team's long-term goal and its regular checks.
type Long struct {
	Goal string `json:"goal"`
	KRs  []KR   `json:"krs"`
	// Daily is the minute of the day the daily check runs; -1 is none.
	// Quiet: the daily report is sent only when a reading is over the line.
	Daily int  `json:"daily"`
	Quiet bool `json:"quiet"`
	// WeekDay (time.Weekday; -1 is none) and WeekAt: the weekly summary.
	WeekDay int `json:"week_day"`
	WeekAt  int `json:"week_at"`
	// Night: a reading over the line is told at once, at night too.
	Night bool `json:"night"`
	// Paused: the timer wakes nobody.
	Paused bool `json:"paused"`
	// Next and NextKind (daily, weekly) are the next check, filled in by
	// the console; zero when none is set or the team is paused.
	Next     int64  `json:"next,omitempty"`
	NextKind string `json:"next_kind,omitempty"`
	// Reports are the last checks, newest first.
	Reports []Report `json:"reports"`
}

// KR is one key result: Name Op Target, such as 闪退率 < 0.2 %. Value is
// the member's last reading (nil: not read yet).
type KR struct {
	ID     int64    `json:"id"`
	Name   string   `json:"name"`
	Op     string   `json:"op"`
	Target float64  `json:"target"`
	Unit   string   `json:"unit"`
	Value  *float64 `json:"value"`
	ReadAt int64    `json:"read_at"`
	Note   string   `json:"note"`
}

// MaxKRs is how many key results one goal may have.
const MaxKRs = 8

// DefaultLong is a new goal's checks: every day 09:00, the weekly summary
// on Monday 09:05, over the line told at night too.
func DefaultLong(goal string) Long {
	return Long{Goal: goal, KRs: []KR{}, Reports: []Report{}, Daily: 9 * 60, WeekDay: int(time.Monday), WeekAt: 9*60 + 5, Night: true}
}

// Over reports whether the reading misses the target. A key result not
// read yet is not over.
func (k KR) Over() bool {
	if k.Value == nil {
		return false
	}
	v := *k.Value
	switch k.Op {
	case "<":
		return !(v < k.Target)
	case "<=":
		return !(v <= k.Target)
	case ">":
		return !(v > k.Target)
	case ">=":
		return !(v >= k.Target)
	}
	return false
}

// NextCheck is the first check after now: the daily check or the weekly
// summary, whichever comes first ("daily" wins a tie: the summary goes
// with it). Zero when none is set or the goal is paused.
func (l Long) NextCheck(now time.Time) (time.Time, string) {
	if l.Paused {
		return time.Time{}, ""
	}
	var at time.Time
	kind := ""
	if l.Daily >= 0 {
		at, kind = after(now, l.Daily, -1), "daily"
	}
	if l.WeekDay >= 0 {
		if w := after(now, l.WeekAt, l.WeekDay); kind == "" || w.Before(at) {
			at, kind = w, "weekly"
		}
	}
	return at, kind
}

// after is the first minute-of-day minute (on weekday, -1 any day) after
// now, in now's location.
func after(now time.Time, minute, weekday int) time.Time {
	y, m, d := now.Date()
	for i := 0; i <= 7; i++ {
		t := time.Date(y, m, d+i, minute/60, minute%60, 0, 0, now.Location())
		if t.After(now) && (weekday < 0 || int(t.Weekday()) == weekday) {
			return t
		}
	}
	return time.Time{} // not reached
}

// clean checks a goal from the console and trims it.
func (l *Long) clean() error {
	l.Goal = strings.TrimSpace(l.Goal)
	if utf8.RuneCountInString(l.Goal) > 200 || strings.IndexFunc(l.Goal, unicode.IsControl) >= 0 {
		return Invalid("长期目标最多 200 个字，不能换行。")
	}
	if l.Goal == "" && len(l.KRs) > 0 {
		return Invalid("请先写下长期目标，再加关键结果。")
	}
	if len(l.KRs) > MaxKRs {
		return Invalid("关键结果最多 8 项。")
	}
	if l.Daily < -1 || l.Daily > 1439 || l.WeekAt < 0 || l.WeekAt > 1439 || l.WeekDay < -1 || l.WeekDay > 6 {
		return Invalid("请重新选择检查时间。")
	}
	seen := map[string]bool{}
	for i := range l.KRs {
		k := &l.KRs[i]
		k.Name, k.Unit = strings.TrimSpace(k.Name), strings.TrimSpace(k.Unit)
		if k.Name == "" || utf8.RuneCountInString(k.Name) > 32 || strings.IndexFunc(k.Name, unicode.IsControl) >= 0 {
			return Invalid("关键结果的名称请填 1 到 32 个字。")
		}
		if seen[strings.ToLower(k.Name)] {
			return Invalid("关键结果「" + k.Name + "」重复了。")
		}
		seen[strings.ToLower(k.Name)] = true
		if k.Op != "<" && k.Op != "<=" && k.Op != ">" && k.Op != ">=" {
			return Invalid("关键结果「" + k.Name + "」请选择比较方式。")
		}
		if math.IsNaN(k.Target) || math.IsInf(k.Target, 0) || math.Abs(k.Target) > 1e12 {
			return Invalid("关键结果「" + k.Name + "」的目标值请填一个数。")
		}
		if utf8.RuneCountInString(k.Unit) > 8 || strings.IndexFunc(k.Unit, unicode.IsControl) >= 0 {
			return Invalid("关键结果「" + k.Name + "」的单位最多 8 个字。")
		}
	}
	return nil
}

// longs reads every team's goal, by team.
func longs(ctx context.Context, q querier) (map[int64]*Long, error) {
	out := map[int64]*Long{}
	rows, err := q.QueryContext(ctx, "SELECT team_id,text,daily_at,daily_quiet,week_day,week_at,night,paused FROM team_goal")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		l := &Long{KRs: []KR{}, Reports: []Report{}}
		if err := rows.Scan(&id, &l.Goal, &l.Daily, &l.Quiet, &l.WeekDay, &l.WeekAt, &l.Night, &l.Paused); err != nil {
			rows.Close()
			return nil, err
		}
		out[id] = l
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = q.QueryContext(ctx, "SELECT team_id,id,name,op,target,unit,value,read_at,note FROM team_kr ORDER BY team_id,pos,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var k KR
		var v sql.NullFloat64
		if err := rows.Scan(&id, &k.ID, &k.Name, &k.Op, &k.Target, &k.Unit, &v, &k.ReadAt, &k.Note); err != nil {
			return nil, err
		}
		if v.Valid {
			k.Value = &v.Float64
		}
		if l := out[id]; l != nil {
			l.KRs = append(l.KRs, k)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for id, l := range out {
		if l.Reports, err = reportsOf(ctx, q, id, 0, 5); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// setLong saves team's goal as l; an empty goal removes it (the team is
// no longer a long-term team). A key result kept (same ID) keeps its last
// reading unless its target changed; new ones start unread.
func setLong(ctx context.Context, tx *sql.Tx, teamID int64, l Long, now int64) error {
	if err := l.clean(); err != nil {
		return err
	}
	if l.Goal == "" {
		_, err := tx.ExecContext(ctx, "DELETE FROM team_goal WHERE team_id=?", teamID)
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO team_goal(team_id,text,daily_at,daily_quiet,week_day,week_at,night,paused,updated_at) VALUES(?,?,?,?,?,?,?,?,?)
 ON CONFLICT(team_id) DO UPDATE SET text=excluded.text,daily_at=excluded.daily_at,daily_quiet=excluded.daily_quiet,week_day=excluded.week_day,
 week_at=excluded.week_at,night=excluded.night,paused=excluded.paused,updated_at=excluded.updated_at`,
		teamID, l.Goal, l.Daily, l.Quiet, l.WeekDay, l.WeekAt, l.Night, l.Paused, now); err != nil {
		return err
	}
	keep := []any{teamID}
	marks := []string{}
	for i, k := range l.KRs {
		if k.ID > 0 {
			r, err := tx.ExecContext(ctx, `UPDATE team_kr SET name=?,op=?,unit=?,pos=?,
 value=CASE WHEN target=? AND op=? THEN value ELSE NULL END,read_at=CASE WHEN target=? AND op=? THEN read_at ELSE 0 END,
 note=CASE WHEN target=? AND op=? THEN note ELSE '' END,target=? WHERE id=? AND team_id=?`,
				k.Name, k.Op, k.Unit, i, k.Target, k.Op, k.Target, k.Op, k.Target, k.Op, k.Target, k.ID, teamID)
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n != 1 {
				return Conflict
			}
		} else {
			r, err := tx.ExecContext(ctx, "INSERT INTO team_kr(team_id,name,op,target,unit,pos) VALUES(?,?,?,?,?,?)", teamID, k.Name, k.Op, k.Target, k.Unit, i)
			if err != nil {
				return err
			}
			if k.ID, err = r.LastInsertId(); err != nil {
				return err
			}
		}
		keep = append(keep, k.ID)
		marks = append(marks, "?")
	}
	q := "DELETE FROM team_kr WHERE team_id=?"
	if len(marks) > 0 {
		q += " AND id NOT IN (" + strings.Join(marks, ",") + ")"
	}
	_, err := tx.ExecContext(ctx, q, keep...)
	return err
}
