package team

import (
	"context"
	"database/sql"
	"strconv"
)

// Scope is the teams a process looks after (自我进化 第三段：先给一个团队试用
// 一天): the zero Scope is every team; the generation on trial looks after
// Only its team, the one in use every team Except it.
type Scope struct {
	Only, Except int64
}

// Has reports whether team is in the scope.
func (s Scope) Has(team int64) bool {
	switch {
	case s.Only > 0:
		return team == s.Only
	case s.Except > 0:
		return team != s.Except
	}
	return true
}

// cond is the scope as SQL on the team id column col (" AND col=…").
func (s Scope) cond(col string) string {
	switch {
	case s.Only > 0:
		return " AND " + col + "=" + strconv.FormatInt(s.Only, 10)
	case s.Except > 0:
		return " AND " + col + "<>" + strconv.FormatInt(s.Except, 10)
	}
	return ""
}

// TeamsOf are the teams of tasks (a task gone is left out).
func TeamsOf(ctx context.Context, db *sql.DB, tasks []int64) (map[int64]int64, error) {
	out := map[int64]int64{}
	for _, id := range tasks {
		var t int64
		err := db.QueryRowContext(ctx, "SELECT team_id FROM team_task WHERE id=?", id).Scan(&t)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, nil
}

// InScope are the tasks whose team is in s.
func InScope(ctx context.Context, db *sql.DB, s Scope, tasks []int64) ([]int64, error) {
	if s == (Scope{}) {
		return tasks, nil
	}
	ts, err := TeamsOf(ctx, db, tasks)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, id := range tasks {
		if t, ok := ts[id]; ok && s.Has(t) {
			out = append(out, id)
		}
	}
	return out, nil
}
