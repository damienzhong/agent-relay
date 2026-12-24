package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// 成员表现和分工提议 (v7 第 8 步, 需求 27、29、33, 13g-members, 手机 ㉛～㉝):
// how each member did lately, from the dispatch records only (team_run,
// team_step), and a proposal to move a member to another tool when the
// same kind of work went clearly better with that tool elsewhere. Only
// proposed: the owner taps to change; the member's old session is never
// deleted, and the change can be taken back. No model is called.

// Kinds of work compared.
var workKinds = map[string]string{StepDesign: "方案和设计稿", StepDevelop: "开发", StepFix: "修复"}

// MinCompare is how many needs each side of a comparison takes.
const MinCompare = 3

// MemberStat is one member's numbers in the window.
type MemberStat struct {
	ID       int64    `json:"id"`
	TeamID   int64    `json:"team"`
	Team     string   `json:"team_name"`
	Name     string   `json:"name"`
	Role     string   `json:"role"`
	Tool     string   `json:"tool"`
	Model    string   `json:"model"`
	Steps    int      `json:"steps"`
	Kind     string   `json:"kind"`   // the kind of most of its steps
	Rework   *float64 `json:"rework"` // in that kind (nil: none to show)
	Failures int      `json:"failures"`
	Minutes  float64  `json:"minutes"` // per step
	Credits  *float64 `json:"credits"` // per step (Kiro only)
	Worse    bool     `json:"worse"`   // a proposal is about it
}

// KindTool is one kind of work done with one tool in one team.
type KindTool struct {
	Kind   string  `json:"kind"`
	Tool   string  `json:"tool"`
	TeamID int64   `json:"team"`
	Team   string  `json:"team_name"`
	Needs  int     `json:"needs"`
	Steps  int     `json:"steps"`
	Rework float64 `json:"rework"`
	Best   bool    `json:"best"`
}

// MemberProposal is a proposal to move a member to another tool.
type MemberProposal struct {
	ID       int64   `json:"id"`
	TeamID   int64   `json:"team"`
	Team     string  `json:"team_name"`
	MemberID int64   `json:"member"`
	Member   string  `json:"member_name"`
	Kind     string  `json:"kind"`
	From     string  `json:"from_tool"`
	To       string  `json:"to_tool"`
	FromN    int     `json:"from_n"`
	FromV    float64 `json:"from_v"`
	ToN      int     `json:"to_n"`
	ToV      float64 `json:"to_v"`
	ToTeam   string  `json:"to_team"`
	State    string  `json:"state"`
	At       int64   `json:"at"`
	Decided  int64   `json:"decided_at"`
}

// MembersView is the tab's data.
type MembersView struct {
	Members   []MemberStat     `json:"members"`
	Kinds     []KindTool       `json:"kinds"`
	Proposals []MemberProposal `json:"proposals"` // open and recently applied
	Days      int              `json:"days"`
	Min       int              `json:"min"`
}

var memberHook atomic.Value

// OnMemberProposal sets the function told of each new proposal (the app
// posts the phone card).
func OnMemberProposal(fn func(context.Context, MemberProposal)) { memberHook.Store(fn) }

type stepRow struct {
	id, task, team, member int64
	kind, tool, model      string
	at                     int64
	millis                 int64
	credits                float64
	fails                  int
}

func stepRows(ctx context.Context, q querier, since int64) ([]stepRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.id,s.task_id,t.team_id,s.member_id,s.kind,MAX(r.tool),s.member,MIN(r.created_at),
 SUM(CASE WHEN r.started_at>0 AND r.ended_at>r.started_at THEN r.ended_at-r.started_at ELSE 0 END),SUM(r.credits),
 SUM(CASE WHEN r.outcome IN ('failed','not_sent') OR r.state='unclear' THEN 1 ELSE 0 END)
 FROM team_step s JOIN team_task t ON t.id=s.task_id JOIN team_attempt a ON a.step_id=s.id JOIN team_run r ON r.attempt_id=a.id
 GROUP BY s.id HAVING MIN(r.created_at)>=? ORDER BY s.id`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stepRow
	for rows.Next() {
		var s stepRow
		var snap string
		if err := rows.Scan(&s.id, &s.task, &s.team, &s.member, &s.kind, &s.tool, &snap, &s.at, &s.millis, &s.credits, &s.fails); err != nil {
			return nil, err
		}
		var m Member
		if json.Unmarshal([]byte(snap), &m) == nil {
			s.model = m.Model
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// rework of a kind over steps: design, versions per need; develop, fix
// rounds per need developed; fix, the member's fix rounds per need.
func memberRework(kind string, steps []stepRow, fixesOf map[int64]int) (needs int, v float64) {
	per := map[int64]int{}
	for _, s := range steps {
		per[s.task]++
	}
	if len(per) == 0 {
		return 0, 0
	}
	sum := 0
	for task, n := range per {
		switch kind {
		case StepDesign:
			sum += n
		case StepDevelop:
			sum += fixesOf[task]
		case StepFix:
			sum += n
		}
	}
	return len(per), float64(sum) / float64(len(per))
}

// MembersOf is the tab's data over the past days (team 0: all).
func MembersOf(ctx context.Context, db *sql.DB, teamID int64, days int, now time.Time) (MembersView, error) {
	if days != 7 && days != 90 {
		days = 30
	}
	v := MembersView{Members: []MemberStat{}, Kinds: []KindTool{}, Proposals: []MemberProposal{}, Days: days, Min: MinCompare}
	rows, err := stepRows(ctx, db, now.AddDate(0, 0, -days).UnixMilli())
	if err != nil {
		return v, err
	}
	fixesOf := map[int64]int{}
	for _, s := range rows {
		if s.kind == StepFix {
			fixesOf[s.task]++
		}
	}
	ts, err := List(ctx, db)
	if err != nil {
		return v, err
	}
	names := map[int64]string{}
	for _, t := range ts {
		names[t.ID] = t.Name
	}
	// By kind, tool and team (all teams: the comparison looks across).
	type key struct {
		kind, tool string
		team       int64
	}
	groups := map[key][]stepRow{}
	for _, s := range rows {
		if workKinds[s.kind] != "" {
			k := key{s.kind, s.tool, s.team}
			groups[k] = append(groups[k], s)
		}
	}
	for k, ss := range groups {
		n, r := memberRework(k.kind, ss, fixesOf)
		v.Kinds = append(v.Kinds, KindTool{Kind: k.kind, Tool: k.tool, TeamID: k.team, Team: names[k.team], Needs: n, Steps: len(ss), Rework: round1(r)})
	}
	sort.Slice(v.Kinds, func(i, j int) bool {
		a, b := v.Kinds[i], v.Kinds[j]
		if a.Kind != b.Kind {
			return map[string]int{StepDesign: 0, StepDevelop: 1, StepFix: 2}[a.Kind] < map[string]int{StepDesign: 0, StepDevelop: 1, StepFix: 2}[b.Kind]
		}
		return a.Rework < b.Rework
	})
	best := map[string]int{}
	for i, k := range v.Kinds {
		if k.Needs < MinCompare {
			continue
		}
		if j, ok := best[k.Kind]; !ok || k.Rework < v.Kinds[j].Rework {
			best[k.Kind] = i
		}
	}
	for kind, i := range best {
		others := 0
		for _, k := range v.Kinds {
			if k.Kind == kind && k.Needs >= MinCompare {
				others++
			}
		}
		if others > 1 {
			v.Kinds[i].Best = true
		}
	}
	if teamID != 0 {
		var kept []KindTool
		for _, k := range v.Kinds {
			if k.TeamID == teamID {
				kept = append(kept, k)
			}
		}
		// Still show the others of a kind the team does, to compare.
		for _, k := range v.Kinds {
			if k.TeamID == teamID {
				continue
			}
			for _, m := range kept {
				if m.Kind == k.Kind {
					kept = append(kept, k)
					break
				}
			}
		}
		v.Kinds = kept
		if v.Kinds == nil {
			v.Kinds = []KindTool{}
		}
	}
	open, err := proposalsWhere(ctx, db, "p.state IN ('proposed','accepted') OR (p.state IN ('applied','reverted') AND p.decided_at>=?)", now.AddDate(0, 0, -30).UnixMilli())
	if err != nil {
		return v, err
	}
	about := map[int64]bool{}
	for _, p := range open {
		if teamID == 0 || p.TeamID == teamID {
			v.Proposals = append(v.Proposals, p)
		}
		if p.State == "proposed" || p.State == "accepted" {
			about[p.MemberID] = true
		}
	}
	for _, t := range ts {
		if teamID != 0 && t.ID != teamID {
			continue
		}
		for _, md := range t.Modules {
			for _, m := range md.Members {
				st := MemberStat{ID: m.ID, TeamID: t.ID, Team: t.Name, Name: m.Name, Role: m.Role, Tool: m.Tool, Model: m.Model, Worse: about[m.ID]}
				byKind := map[string][]stepRow{}
				var millis int64
				var credits float64
				for _, s := range rows {
					if s.member != m.ID {
						continue
					}
					st.Steps++
					st.Failures += s.fails
					millis += s.millis
					credits += s.credits
					byKind[s.kind] = append(byKind[s.kind], s)
				}
				if st.Steps > 0 {
					st.Minutes = round1(float64(millis) / 60000 / float64(st.Steps))
					if m.Tool == "kiro" && credits > 0 {
						c := math.Round(credits/float64(st.Steps)*100) / 100
						st.Credits = &c
					}
					most := 0
					for k, ss := range byKind {
						if len(ss) > most || (len(ss) == most && k < st.Kind) {
							most, st.Kind = len(ss), k
						}
					}
					if workKinds[st.Kind] != "" {
						if _, r := memberRework(st.Kind, byKind[st.Kind], fixesOf); true {
							r = round1(r)
							st.Rework = &r
						}
					}
				}
				v.Members = append(v.Members, st)
			}
		}
	}
	return v, nil
}

// ProposeMembers looks for a better tool for each member's main kind of
// work over the past 30 days and records the proposals not made before;
// the new ones are told (OnMemberProposal). Accepted ones whose member is
// free now are applied.
func ProposeMembers(ctx context.Context, db *sql.DB, now time.Time) error {
	if err := applyAccepted(ctx, db, now); err != nil {
		return err
	}
	v, err := MembersOf(ctx, db, 0, 30, now)
	if err != nil {
		return err
	}
	rows, err := stepRows(ctx, db, now.AddDate(0, 0, -30).UnixMilli())
	if err != nil {
		return err
	}
	fixesOf := map[int64]int{}
	for _, s := range rows {
		if s.kind == StepFix {
			fixesOf[s.task]++
		}
	}
	for _, m := range v.Members {
		if workKinds[m.Kind] == "" {
			continue
		}
		var mine []stepRow
		for _, s := range rows {
			if s.member == m.ID && s.kind == m.Kind && s.tool == m.Tool {
				mine = append(mine, s)
			}
		}
		n, r := memberRework(m.Kind, mine, fixesOf)
		if n < MinCompare {
			continue
		}
		var pick *KindTool
		for i := range v.Kinds {
			k := &v.Kinds[i]
			if k.Kind != m.Kind || k.Tool == m.Tool || k.Needs < MinCompare {
				continue
			}
			if r-k.Rework >= 1 && k.Rework*2 <= r && (pick == nil || k.Rework < pick.Rework) {
				pick = k
			}
		}
		if pick == nil {
			continue
		}
		var seen int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_proposal WHERE member_id=? AND (state IN ('proposed','accepted') OR (to_tool=? AND decided_at>=?))`,
			m.ID, pick.Tool, now.AddDate(0, 0, -30).UnixMilli()).Scan(&seen); err != nil || seen > 0 {
			if err != nil {
				return err
			}
			continue
		}
		res, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO member_proposal(team_id,member_id,kind,from_tool,to_tool,from_n,from_v,to_n,to_v,to_team,state,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,'proposed',?)`,
			m.TeamID, m.ID, m.Kind, m.Tool, pick.Tool, n, round1(r), pick.Needs, pick.Rework, pick.Team, now.UnixMilli())
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 1 {
			id, _ := res.LastInsertId()
			ps, err := proposalsWhere(ctx, db, "p.id=?", id)
			if err == nil && len(ps) == 1 {
				if _, err := db.ExecContext(ctx, "UPDATE member_proposal SET sent=1 WHERE id=?", id); err != nil {
					return err
				}
				if fn, _ := memberHook.Load().(func(context.Context, MemberProposal)); fn != nil {
					fn(ctx, ps[0])
				}
			}
		}
	}
	return nil
}

func proposalsWhere(ctx context.Context, q querier, where string, args ...any) ([]MemberProposal, error) {
	rows, err := q.QueryContext(ctx, `SELECT p.id,p.team_id,COALESCE(t.name,''),p.member_id,COALESCE(m.name,''),p.kind,p.from_tool,p.to_tool,p.from_n,p.from_v,p.to_n,p.to_v,p.to_team,p.state,p.created_at,p.decided_at
 FROM member_proposal p LEFT JOIN ai_team t ON t.id=p.team_id LEFT JOIN team_member m ON m.id=p.member_id WHERE `+where+` ORDER BY p.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MemberProposal{}
	for rows.Next() {
		var p MemberProposal
		if err := rows.Scan(&p.ID, &p.TeamID, &p.Team, &p.MemberID, &p.Member, &p.Kind, &p.From, &p.To, &p.FromN, &p.FromV, &p.ToN, &p.ToV, &p.ToTeam, &p.State, &p.At, &p.Decided); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ProposalOf is proposal id.
func ProposalOf(ctx context.Context, db *sql.DB, id int64) (MemberProposal, error) {
	ps, err := proposalsWhere(ctx, db, "p.id=?", id)
	if err != nil {
		return MemberProposal{}, err
	}
	if len(ps) == 0 {
		return MemberProposal{}, sql.ErrNoRows
	}
	return ps[0], nil
}

// ToolNames are the tools as the owner reads them.
var ToolNames = map[string]string{"kiro": "Kiro", "codex": "Codex", "claude": "Claude Code"}

type oldMember struct {
	Tool       string `json:"tool"`
	Model      string `json:"model"`
	Effort     string `json:"effort"`
	Session    string `json:"session"`
	OwnSession string `json:"own_session"`
	PerTask    int    `json:"per_task"`
	Daily      int    `json:"daily"`
}

// DecideMember is the owner's 换 (accept), 不换 (decline) or 换回去
// (revert) on proposal id.
func DecideMember(ctx context.Context, db *sql.DB, id int64, action, channel string, now time.Time) (string, error) {
	p, err := ProposalOf(ctx, db, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "找不到这条提议了。", nil
	}
	if err != nil {
		return "", err
	}
	at := now.UnixMilli()
	who := "「" + p.Member + "」"
	switch action {
	case "decline":
		r, err := db.ExecContext(ctx, "UPDATE member_proposal SET state='declined',channel=?,decided_at=? WHERE id=? AND state='proposed'", channel, at, id)
		if err != nil {
			return "", err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return memberStateWords(p), nil
		}
		return who + "照旧用 " + ToolNames[p.From] + "。这一条 30 天内不再提，差距更大时会再问你。", nil
	case "accept":
		r, err := db.ExecContext(ctx, "UPDATE member_proposal SET state='accepted',channel=?,decided_at=? WHERE id=? AND state='proposed'", channel, at, id)
		if err != nil {
			return "", err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return memberStateWords(p), nil
		}
		done, busy, err := applyOne(ctx, db, id, now)
		if err != nil {
			return "", err
		}
		if !done {
			return who + "手上还有 " + busy + " 在做，做完这件就换成 " + ToolNames[p.To] + "，不打断它。", nil
		}
		return appliedWords(p), nil
	case "revert":
		return revertOne(ctx, db, p, now)
	}
	return "", Invalid("无法识别这项操作。")
}

func appliedWords(p MemberProposal) string {
	return "换好了：「" + p.Member + "」现在用 " + ToolNames[p.To] + "，下一次派活起在新会话里做。原来 " + ToolNames[p.From] + " 的会话留着没删，要改回来在「技能与记忆 → 成员表现」里点「换回去」。"
}

func memberStateWords(p MemberProposal) string {
	return map[string]string{"proposed": "这条提议还在等你定。", "accepted": "这条你已经点了换，「" + p.Member + "」手上的活做完就换。", "applied": "已经换好了。", "declined": "这条你选了不换。", "reverted": "已经换回去了。"}[p.State]
}

func applyAccepted(ctx context.Context, db *sql.DB, now time.Time) error {
	rows, err := db.QueryContext(ctx, "SELECT id FROM member_proposal WHERE state='accepted'")
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if _, _, err := applyOne(ctx, db, id, now); err != nil {
			return err
		}
	}
	return nil
}

// applyOne moves an accepted proposal's member to the new tool when it has
// no active work: a new session (the old one is kept and recorded), no
// model or effort (the tool's default), budgets unset when the unit
// changes (Kiro credits or tokens).
func applyOne(ctx context.Context, db *sql.DB, id int64, now time.Time) (bool, string, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, "", err
	}
	defer tx.Rollback()
	var member int64
	var to string
	if err := tx.QueryRowContext(ctx, "SELECT member_id,to_tool FROM member_proposal WHERE id=? AND state='accepted'", id).Scan(&member, &to); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, "", nil
		}
		return false, "", err
	}
	if code, err := activeWork(ctx, tx, "s.member_id=?", member); err != nil || code != "" {
		return false, code, err
	}
	var o oldMember
	if err := tx.QueryRowContext(ctx, "SELECT tool,model,effort,session_id,own_session,per_task,daily FROM team_member WHERE id=?", member).Scan(&o.Tool, &o.Model, &o.Effort, &o.Session, &o.OwnSession, &o.PerTask, &o.Daily); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.ExecContext(ctx, "UPDATE member_proposal SET state='declined' WHERE id=?", id)
			return false, "", tx.Commit()
		}
		return false, "", err
	}
	js, _ := json.Marshal(o)
	per, daily := o.PerTask, o.Daily
	if (o.Tool == "kiro") != (to == "kiro") {
		per, daily = 0, 0
	}
	if _, err := tx.ExecContext(ctx, "UPDATE team_member SET tool=?,model='',effort='',session_id='',own_session='',per_task=?,daily=? WHERE id=?", to, per, daily, member); err != nil {
		return false, "", err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE member_proposal SET state='applied',old=?,applied_at=? WHERE id=?", string(js), now.UnixMilli(), id); err != nil {
		return false, "", err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE ai_team SET revision=revision+1 WHERE id=(SELECT team_id FROM member_proposal WHERE id=?)", id); err != nil {
		return false, "", err
	}
	return true, "", tx.Commit()
}

func revertOne(ctx context.Context, db *sql.DB, p MemberProposal, now time.Time) (string, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var js string
	if err := tx.QueryRowContext(ctx, "SELECT old FROM member_proposal WHERE id=? AND state='applied'", p.ID).Scan(&js); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return memberStateWords(p), nil
		}
		return "", err
	}
	if code, err := activeWork(ctx, tx, "s.member_id=?", p.MemberID); err != nil || code != "" {
		if err != nil {
			return "", err
		}
		return "「" + p.Member + "」手上还有 " + code + " 在做，等它做完再换回去。", nil
	}
	var o oldMember
	if json.Unmarshal([]byte(js), &o) != nil || ToolNames[o.Tool] == "" {
		return "读不到换之前的设置了，请在团队的「成员与会话」里改。", nil
	}
	var cur string
	if err := tx.QueryRowContext(ctx, "SELECT tool FROM team_member WHERE id=?", p.MemberID).Scan(&cur); err != nil {
		return "", err
	}
	if cur != p.To {
		return "「" + p.Member + "」后来在「成员与会话」里改过工具，这里不再换回去。", nil
	}
	if _, err := tx.ExecContext(ctx, "UPDATE team_member SET tool=?,model=?,effort=?,session_id=?,own_session=?,per_task=?,daily=? WHERE id=?",
		o.Tool, o.Model, o.Effort, o.Session, o.OwnSession, o.PerTask, o.Daily, p.MemberID); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE member_proposal SET state='reverted',decided_at=? WHERE id=?", now.UnixMilli(), p.ID); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE ai_team SET revision=revision+1 WHERE id=?", p.TeamID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return "换回去了：「" + p.Member + "」又用 " + ToolNames[o.Tool] + "，接着用原来的会话。", nil
}

// ProposalText is a proposal's body for the phone card.
func ProposalText(p MemberProposal) string {
	what := workKinds[p.Kind]
	unit := "轮"
	if p.Kind == StepDesign {
		unit = "版"
	}
	where := p.ToTeam
	if where == p.Team {
		where = "同一团队"
	}
	return strings.Join([]string{
		p.Team + " · 近 30 天",
		fmt.Sprintf("**「%s」做%s，换成 %s？**", p.Member, what, ToolNames[p.To]),
		fmt.Sprintf("**现在**：%s · 平均 %.1f %s（%d 个需求）", ToolNames[p.From], p.FromV, unit, p.FromN),
		fmt.Sprintf("**对比**：%s %s · %.1f %s（%d 个需求）", where, ToolNames[p.To], p.ToV, unit, p.ToN),
		"换了以后在 " + ToolNames[p.To] + " 里开新会话，交接包照旧带上记忆和规矩；原来的会话留着不删。手上的活做完才换。",
	}, "\n")
}
