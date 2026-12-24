package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// 变聪明了吗 (v7 第 8 步, 需求 32, 13e-smarter): whether the teams got
// better, from what is on record only — each finished need's retro
// numbers (team_retro.stats), the memories, their receipts and the
// decisions made for the owner. Nothing here calls a model.

// MinNeeds is how many finished needs a week (or a side of a comparison)
// takes to be shown.
const MinNeeds = 3

// SmartWeek is one week's average per finished need; N below MinNeeds
// leaves the averages out.
type SmartWeek struct {
	Start   int64    `json:"start"` // Monday 00:00, ms
	N       int      `json:"n"`
	Rework  *float64 `json:"rework,omitempty"`
	Asked   *float64 `json:"asked,omitempty"`
	Hours   *float64 `json:"hours,omitempty"`
	Credits *float64 `json:"credits,omitempty"`
}

// SmartSide is the averages of a run of weeks.
type SmartSide struct {
	N       int     `json:"n"`
	Rework  float64 `json:"rework"`
	Asked   float64 `json:"asked"`
	Hours   float64 `json:"hours"`
	Credits float64 `json:"credits"`
}

// SmartMemory is what was learned in the recent half.
type SmartMemory struct {
	New       int `json:"new"`
	Accepted  int `json:"accepted"`
	Rejected  int `json:"rejected"`
	Forgotten int `json:"forgotten"`
	Decided   int `json:"decided"`   // made for the owner (交给它定的事)
	Rechosen  int `json:"rechosen"`  // of those, changed by the owner
	Carried   int `json:"carried"`   // receipts: a dispatch, check or round carried memories
	Needs     int `json:"needs_all"` // finished needs with numbers, all time (the scope)
}

// SmartRule is a rule carried most, with the team's rework before and
// after it was first carried (both sides MinNeeds needs or more).
type SmartRule struct {
	ID     int64    `json:"id"`
	Text   string   `json:"text"`
	Team   string   `json:"team_name"`
	Origin string   `json:"origin"`
	Source string   `json:"source"`
	Uses   int      `json:"uses"`
	Before *float64 `json:"rework_before,omitempty"`
	After  *float64 `json:"rework_after,omitempty"`
}

// Smarter is the tab's data.
type Smarter struct {
	Weeks  []SmartWeek `json:"weeks"`
	Recent *SmartSide  `json:"recent,omitempty"` // the later half of the weeks
	Before *SmartSide  `json:"before,omitempty"` // the earlier half
	Memory SmartMemory `json:"memory"`
	Rules  []SmartRule `json:"rules"`
	Teams  []SmartTeam `json:"teams"`
	Half   int         `json:"half"` // weeks in a half
	Min    int         `json:"min"`
}

// SmartTeam is a team the tab can filter by.
type SmartTeam struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type retroPoint struct {
	team int64
	at   int64
	st   RetroStats
}

func retroPoints(ctx context.Context, q querier, teamID int64) ([]retroPoint, error) {
	rows, err := q.QueryContext(ctx, "SELECT team_id,started_at,stats FROM team_retro WHERE stats<>'{}' AND (?=0 OR team_id=?) ORDER BY started_at", teamID, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []retroPoint
	for rows.Next() {
		var p retroPoint
		var js string
		if err := rows.Scan(&p.team, &p.at, &js); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(js), &p.st) == nil {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

func side(ps []retroPoint) SmartSide {
	s := SmartSide{N: len(ps)}
	if s.N == 0 {
		return s
	}
	for _, p := range ps {
		s.Rework += float64(p.st.Rework)
		s.Asked += float64(p.st.Asked)
		s.Hours += p.st.Hours
		s.Credits += p.st.Credits
	}
	n := float64(s.N)
	s.Rework, s.Asked, s.Hours, s.Credits = s.Rework/n, s.Asked/n, s.Hours/n, s.Credits/n
	return s
}

// monday is the Monday 00:00 of t's week, in t's location.
func monday(t time.Time) time.Time {
	d := (int(t.Weekday()) + 6) % 7
	y, m, day := t.Date()
	return time.Date(y, m, day-d, 0, 0, 0, 0, t.Location())
}

// SmarterOf is the tab's data: weeks (4, 8 or 12) up to now's, for team
// (0: all).
func SmarterOf(ctx context.Context, db *sql.DB, teamID int64, weeks int, now time.Time) (Smarter, error) {
	if weeks != 4 && weeks != 12 {
		weeks = 8
	}
	out := Smarter{Weeks: []SmartWeek{}, Rules: []SmartRule{}, Teams: []SmartTeam{}, Half: weeks / 2, Min: MinNeeds}
	ps, err := retroPoints(ctx, db, teamID)
	if err != nil {
		return out, err
	}
	first := monday(now).AddDate(0, 0, -7*(weeks-1))
	mid := first.AddDate(0, 0, 7*(weeks/2))
	var early, late []retroPoint
	for i := 0; i < weeks; i++ {
		from := first.AddDate(0, 0, 7*i)
		to := from.AddDate(0, 0, 7)
		var in []retroPoint
		for _, p := range ps {
			if p.at >= from.UnixMilli() && p.at < to.UnixMilli() {
				in = append(in, p)
			}
		}
		w := SmartWeek{Start: from.UnixMilli(), N: len(in)}
		if len(in) >= MinNeeds {
			s := side(in)
			w.Rework, w.Asked, w.Hours, w.Credits = &s.Rework, &s.Asked, &s.Hours, &s.Credits
		}
		out.Weeks = append(out.Weeks, w)
		if from.Before(mid) {
			early = append(early, in...)
		} else {
			late = append(late, in...)
		}
	}
	if len(late) >= MinNeeds {
		s := side(late)
		out.Recent = &s
	}
	if len(early) >= MinNeeds {
		s := side(early)
		out.Before = &s
	}
	all, err := retroPoints(ctx, db, teamID)
	if err != nil {
		return out, err
	}
	out.Memory.Needs = len(all)
	from := mid.UnixMilli()
	scope := "(?=0 OR team_id=?)"
	cnt := func(dst *int, query string, args ...any) error {
		return db.QueryRowContext(ctx, query, args...).Scan(dst)
	}
	if err := cnt(&out.Memory.New, "SELECT COUNT(*) FROM memory WHERE created_at>=? AND state<>'proposed' AND origin IN ('owner','confirmed') AND (team_id=0 OR "+scope+")", from, teamID, teamID); err != nil {
		return out, err
	}
	if err := cnt(&out.Memory.Accepted, "SELECT COUNT(*) FROM memory WHERE updated_at>=? AND origin='confirmed' AND state='active' AND created_at<updated_at AND (team_id=0 OR "+scope+")", from, teamID, teamID); err != nil {
		return out, err
	}
	if err := cnt(&out.Memory.Rejected, "SELECT COUNT(*) FROM memory WHERE updated_at>=? AND origin='inferred' AND state='forgotten' AND (team_id=0 OR "+scope+")", from, teamID, teamID); err != nil {
		return out, err
	}
	if err := cnt(&out.Memory.Forgotten, "SELECT COUNT(*) FROM memory WHERE updated_at>=? AND origin<>'inferred' AND state='forgotten' AND (team_id=0 OR "+scope+")", from, teamID, teamID); err != nil {
		return out, err
	}
	if err := cnt(&out.Memory.Decided, "SELECT COUNT(*) FROM delegation_use WHERE at>=? AND "+scope, from, teamID, teamID); err != nil {
		return out, err
	}
	if err := cnt(&out.Memory.Rechosen, "SELECT COUNT(*) FROM delegation_use WHERE at>=? AND rechoice_state<>'' AND "+scope, from, teamID, teamID); err != nil {
		return out, err
	}
	if err := cnt(&out.Memory.Carried, "SELECT COUNT(DISTINCT what||':'||ref) FROM memory_receipt r JOIN memory m ON m.id=r.memory_id WHERE r.at>=? AND (m.team_id=0 OR (?=0 OR m.team_id=?))", from, teamID, teamID); err != nil {
		return out, err
	}
	rows, err := db.QueryContext(ctx, `SELECT m.id,m.text,m.team_id,COALESCE(t.name,''),m.origin,m.source,m.uses,COALESCE((SELECT MIN(at) FROM memory_receipt r WHERE r.memory_id=m.id),0)
 FROM memory m LEFT JOIN ai_team t ON t.id=m.team_id WHERE m.kind='rule' AND m.state='active' AND m.uses>0 AND (m.team_id=0 OR (?=0 OR m.team_id=?))
 ORDER BY m.uses DESC, m.id LIMIT 5`, teamID, teamID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var r SmartRule
		var tid, firstAt int64
		if err := rows.Scan(&r.ID, &r.Text, &tid, &r.Team, &r.Origin, &r.Source, &r.Uses, &firstAt); err != nil {
			return out, err
		}
		if tid == 0 {
			r.Team = "全局"
		} else if firstAt > 0 {
			var before, after []retroPoint
			for _, p := range all {
				if p.team != tid {
					continue
				}
				if p.at < firstAt {
					before = append(before, p)
				} else {
					after = append(after, p)
				}
			}
			if len(before) >= MinNeeds && len(after) >= MinNeeds {
				b, a := side(before).Rework, side(after).Rework
				r.Before, r.After = &b, &a
			}
		}
		out.Rules = append(out.Rules, r)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	ts, err := List(ctx, db)
	if err != nil {
		return out, err
	}
	for _, t := range ts {
		out.Teams = append(out.Teams, SmartTeam{ID: t.ID, Name: t.Name})
	}
	return out, nil
}
