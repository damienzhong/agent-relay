package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// 复盘（v7 第 8 步，需求 22）: once a need is done (closed, or released),
// the numbers come from the records on this Mac (no model): how long it
// took, the dispatches and the rework, how many times it waited for the
// owner, the credits, the failures. Then the team's product member writes
// a few lines in its own session, read-only: where it got stuck, what went
// well, and proposals — which only ever wait in 技能与记忆 for the owner.

// RetroBase offsets retros in executor requests, above the checks.
const RetroBase int64 = CheckBase + 1<<34

// RetroStats are a retro's numbers, from the records.
type RetroStats struct {
	Hours      float64       `json:"hours"`      // created to done, wall clock
	WorkHours  float64       `json:"work_hours"` // members' turns
	Dispatches int           `json:"dispatches"`
	Rework     int           `json:"rework"` // design versions after the first, fixes
	Asked      int           `json:"asked"`  // the owner's decisions
	Credits    float64       `json:"credits"`
	Failures   int           `json:"failures"`
	Stages     []RetroStage  `json:"stages"`
	Avg        *RetroAverage `json:"avg,omitempty"` // the team's earlier retros
	Outcome    string        `json:"outcome"`       // 已上线 / 已合进 main / 已结束
}

// RetroStage is the members' time in one kind of step.
type RetroStage struct {
	Name  string  `json:"name"`
	Hours float64 `json:"hours"`
	Turns int     `json:"turns"`
}

// RetroAverage are the team's earlier retros, on average.
type RetroAverage struct {
	N       int     `json:"n"`
	Hours   float64 `json:"hours"`
	Rework  float64 `json:"rework"`
	Asked   float64 `json:"asked"`
	Credits float64 `json:"credits"`
}

// Retro is a retro as the console and the phone show it.
type Retro struct {
	ID       int64      `json:"id"`
	Task     int64      `json:"task"`
	Code     string     `json:"code"`
	Title    string     `json:"title"`
	TeamID   int64      `json:"team"`
	Team     string     `json:"team_name"`
	State    string     `json:"state"`
	Stats    RetroStats `json:"stats"`
	Stuck    string     `json:"stuck"`
	Good     []string   `json:"good"`
	Error    string     `json:"error"`
	Doc      string     `json:"doc"`
	Proposed []Rule     `json:"proposed"`
	At       int64      `json:"at"`
}

// ownerKinds are the events that are the owner's decisions.
var ownerKinds = map[string]bool{"approved": true, "feedback": true, "revise": true, "answer": true, "passed": true, "redesign": true, "to_dev": true,
	"supplement": true, "rule": true, "release_approved": true, "release_items": true, "change": true, "urgent": true, "aside": true, "close": true}

var stageNames = map[string]string{StepDesign: "方案和设计稿", StepDevelop: "开发", StepTest: "测试", StepFix: "修复", StepRecheck: "修复"}

// DoneNeeds are the needs done and not retro'd yet, oldest first, with
// how they ended.
func DoneNeeds(ctx context.Context, db *sql.DB) ([]int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.id FROM team_task t WHERE t.source_kind='need' AND t.state<>'cancelled'
 AND (t.state='closed' OR EXISTS(SELECT 1 FROM team_release r WHERE r.task_id=t.id AND r.state='live'))
 AND NOT EXISTS(SELECT 1 FROM team_retro x WHERE x.task_id=t.id) ORDER BY t.updated_at, t.id LIMIT 5`)
	if err != nil {
		return nil, err
	}
	return scanInts(rows)
}

// retroStats reads task's numbers.
func retroStats(ctx context.Context, q querier, w *Work) (RetroStats, error) {
	st := RetroStats{Stages: []RetroStage{}}
	var done int64
	if err := q.QueryRowContext(ctx, "SELECT MAX(at) FROM team_event WHERE task_id=?", w.ID).Scan(&done); err != nil {
		return st, err
	}
	if done < w.Created {
		done = w.Created
	}
	st.Hours = hours(done - w.Created)
	rows, err := q.QueryContext(ctx, `SELECT s.kind, r.state, r.started_at, r.ended_at, r.credits FROM team_run r JOIN team_attempt a ON a.id=r.attempt_id
 JOIN team_step s ON s.id=a.step_id WHERE r.task_id=? ORDER BY r.id`, w.ID)
	if err != nil {
		return st, err
	}
	by := map[string]*RetroStage{}
	var order []string
	for rows.Next() {
		var kind, state string
		var started, ended int64
		var credits float64
		if err := rows.Scan(&kind, &state, &started, &ended, &credits); err != nil {
			rows.Close()
			return st, err
		}
		st.Dispatches++
		st.Credits += credits
		if state == "not_sent" || state == "unclear" || state == "stopped" {
			st.Failures++
		}
		name := stageNames[kind]
		if name == "" {
			name = kind
		}
		if by[name] == nil {
			by[name] = &RetroStage{Name: name}
			order = append(order, name)
		}
		by[name].Turns++
		if started > 0 && ended > started {
			by[name].Hours += hours(ended - started)
			st.WorkHours += hours(ended - started)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}
	for _, n := range order {
		by[n].Hours = round1(by[n].Hours)
		st.Stages = append(st.Stages, *by[n])
	}
	st.WorkHours, st.Hours, st.Credits = round1(st.WorkHours), round1(st.Hours), round1(st.Credits)
	var designs, fixes int
	if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FILTER (WHERE kind='design'), COUNT(*) FILTER (WHERE kind IN ('fix','recheck')) FROM team_step WHERE task_id=?", w.ID).Scan(&designs, &fixes); err != nil {
		return st, err
	}
	if designs > 1 {
		st.Rework += designs - 1
	}
	st.Rework += fixes
	erows, err := q.QueryContext(ctx, "SELECT kind FROM team_event WHERE task_id=?", w.ID)
	if err != nil {
		return st, err
	}
	for erows.Next() {
		var k string
		if erows.Scan(&k) == nil && (ownerKinds[k] || strings.HasPrefix(k, "change")) {
			st.Asked++
		}
		if k == "run_failed" {
			st.Failures++
		}
	}
	erows.Close()
	st.Outcome = "已结束"
	var live string
	if err := q.QueryRowContext(ctx, "SELECT COALESCE((SELECT state FROM team_release WHERE task_id=? AND kind='release' ORDER BY id DESC LIMIT 1),'')", w.ID).Scan(&live); err == nil && live == "live" {
		st.Outcome = "已上线"
		if w.Label == "已合进 main" {
			st.Outcome = "已合进 main"
		}
	}
	return st, nil
}

func hours(ms int64) float64 { return float64(ms) / 3600000 }

func round1(v float64) float64 { return float64(int64(v*10+0.5)) / 10 }

// average is the team's earlier retros (done or failed: the numbers are
// there either way).
func average(ctx context.Context, q querier, teamID, before int64) (*RetroAverage, error) {
	rows, err := q.QueryContext(ctx, "SELECT stats FROM team_retro WHERE team_id=? AND id<? AND state IN ('done','failed') ORDER BY id DESC LIMIT 10", teamID, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	a := &RetroAverage{}
	for rows.Next() {
		var js string
		var s RetroStats
		if rows.Scan(&js) != nil || json.Unmarshal([]byte(js), &s) != nil {
			continue
		}
		a.N++
		a.Hours += s.Hours
		a.Rework += float64(s.Rework)
		a.Asked += float64(s.Asked)
		a.Credits += s.Credits
	}
	if a.N == 0 {
		return nil, rows.Err()
	}
	n := float64(a.N)
	a.Hours, a.Rework, a.Asked, a.Credits = round1(a.Hours/n), round1(a.Rework/n), round1(a.Asked/n), round1(a.Credits/n)
	return a, rows.Err()
}

// RetroJob is a retro about to be written.
type RetroJob struct {
	ID      int64
	Work    *Work
	Team    Team
	Member  Member
	Session string
	Own     bool
	Prompt  string
	Stats   RetroStats
	Rules   []Rule
	// Problem: no member writes it (the numbers are kept, skipped).
	Problem string
	Busy    bool // the member is on a team task: wait
}

// StartRetro records task's retro (the numbers, and the exam) and says who
// writes the rest; nil when it was recorded before.
func StartRetro(ctx context.Context, db *sql.DB, task int64, now time.Time) (*RetroJob, error) {
	w, err := load(ctx, db, task)
	if err != nil {
		return nil, err
	}
	ts, err := List(ctx, db)
	if err != nil {
		return nil, err
	}
	j := &RetroJob{Work: w}
	for _, t := range ts {
		if t.ID == w.TeamID {
			j.Team = t
		}
	}
	if j.Stats, err = retroStats(ctx, db, w); err != nil {
		return nil, err
	}
	for _, m := range j.Team.Modules {
		for _, a := range m.Members {
			if j.Member.ID == 0 && a.Role == "product" {
				j.Member = a
			}
		}
	}
	if j.Member.ID == 0 {
		if a := checker(j.Team); a != nil {
			j.Member = *a
		}
	}
	switch {
	case j.Team.ID == 0:
		j.Problem = "团队已经删掉了。"
	case j.Member.ID == 0:
		j.Problem = "团队里没有成员来写复盘。"
	case j.Team.IDEVisible:
		j.Problem = "团队设置要求在 IDE 里看得到过程，AgentRelay 不在后台写复盘。"
	}
	if j.Problem == "" {
		var own string
		if err := db.QueryRowContext(ctx, "SELECT own_session FROM team_member WHERE id=?", j.Member.ID).Scan(&own); err != nil {
			return nil, err
		}
		j.Session, j.Own = j.Member.Session, j.Member.Session == ""
		if j.Own {
			j.Session = own
		}
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM team_run WHERE member_id=? AND state IN ('recorded','sent'))", j.Member.ID).Scan(&j.Busy); err != nil {
			return nil, err
		}
		if j.Busy {
			return j, nil // not recorded: the next pass tries again
		}
	}
	state := "running"
	if j.Problem != "" {
		state = "skipped"
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	at := now.UnixMilli()
	r, err := tx.ExecContext(ctx, `INSERT INTO team_retro(task_id,team_id,member_id,state,stats,error,session_id,started_at,ended_at) VALUES(?,?,?,?,?,?,?,?,?)
 ON CONFLICT(task_id) DO NOTHING`, w.ID, w.TeamID, j.Member.ID, state, "{}", j.Problem, j.Session, at, map[bool]int64{true: at}[state == "skipped"])
	if err != nil {
		return nil, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil, nil
	}
	if j.ID, err = r.LastInsertId(); err != nil {
		return nil, err
	}
	if j.Stats.Avg, err = average(ctx, tx, w.TeamID, j.ID); err != nil {
		return nil, err
	}
	js, _ := json.Marshal(j.Stats)
	if _, err := tx.ExecContext(ctx, "UPDATE team_retro SET stats=? WHERE id=?", string(js), j.ID); err != nil {
		return nil, err
	}
	if err := saveExam(ctx, tx, w, j.Stats.Outcome, "retro", at); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if j.Problem == "" {
		if j.Rules, err = CarriedMemories(ctx, db, w.TeamID, MemoryBudget); err != nil {
			return nil, err
		}
		j.Prompt = retroPrompt(j)
	}
	return j, nil
}

// examStep is one of the owner's words on the way, for the replay.
type examStep struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	At   int64  `json:"at"`
}

// saveExam keeps the need's input and the owner's decisions as they were
// (需求 91: the replays of 第 9 步). origin: retro, or backfill (kept from
// the records afterwards).
func saveExam(ctx context.Context, tx *sql.Tx, w *Work, outcome, origin string, at int64) error {
	steps := []examStep{}
	// The task's events from the database (load leaves w.Events empty).
	erows, err := tx.QueryContext(ctx, "SELECT kind,text,at FROM team_event WHERE task_id=? ORDER BY id", w.ID)
	if err != nil {
		return err
	}
	for erows.Next() {
		var e examStep
		if erows.Scan(&e.Kind, &e.Text, &e.At) == nil && (ownerKinds[e.Kind] || strings.HasPrefix(e.Kind, "change")) {
			steps = append(steps, e)
		}
	}
	erows.Close()
	rows, err := tx.QueryContext(ctx, "SELECT kind,text,at FROM team_decision WHERE task_id=? AND text<>'' ORDER BY id", w.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var s examStep
		if rows.Scan(&s.Kind, &s.Text, &s.At) == nil {
			s.Kind = "decision_" + s.Kind
			steps = append(steps, s)
		}
	}
	rows.Close()
	js, _ := json.Marshal(steps)
	_, err = tx.ExecContext(ctx, "INSERT INTO team_exam(task_id,team_id,goal,owner,outcome,origin,at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(task_id) DO NOTHING", w.ID, w.TeamID, w.Goal, string(js), outcome, origin, at)
	return err
}

func retroPrompt(j *RetroJob) string {
	w, s := j.Work, j.Stats
	var b strings.Builder
	fmt.Fprintf(&b, "你是 AI 团队「%s」的成员「%s」。需求 %s「%s」%s了，请写一份简短的复盘。\n\n", j.Team.Name, j.Member.Name, w.Code, w.Title, s.Outcome)
	fmt.Fprintf(&b, "用户的原始需求：\n%s\n\n", cut(w.Goal, 1500))
	fmt.Fprintf(&b, "AgentRelay 从记录里算出的数：从提出到做完 %s 小时，成员干活 %s 小时；派活 %d 次，返工 %d 轮；找用户 %d 次；用了 %s 额度；故障 %d 次。\n",
		num(s.Hours), num(s.WorkHours), s.Dispatches, s.Rework, s.Asked, credits(s.Credits), s.Failures)
	for _, st := range s.Stages {
		fmt.Fprintf(&b, "- %s：%d 次，%s 小时\n", st.Name, st.Turns, num(st.Hours))
	}
	if a := s.Avg; a != nil {
		fmt.Fprintf(&b, "这个团队之前 %d 个需求的平均：%s 小时，返工 %s 轮，找用户 %s 次，%s 额度。\n", a.N, num(a.Hours), num(a.Rework), num(a.Asked), num(a.Credits))
	}
	b.WriteString("\n这个需求的记录（按时间先后，最多 60 条）：\n")
	evs := w.Events
	if len(evs) > 60 {
		evs = evs[len(evs)-60:]
	}
	for _, e := range evs {
		mark := ""
		if ownerKinds[e.Kind] || strings.HasPrefix(e.Kind, "change") {
			mark = "【用户】"
		}
		fmt.Fprintf(&b, "- %s %s%s\n", time.UnixMilli(e.At).Format("01-02 15:04"), mark, cut(oneLine(e.Text), 160))
	}
	if len(j.Rules) > 0 {
		b.WriteString("\n已经有的记忆（不要重复提）：" + rulesPrompt(j.Rules) + "\n")
	}
	fmt.Fprintf(&b, "\n项目在 %s，需要的话可以读代码和 git 记录核对。这次只读不改：不改文件、不提交、不推送、不发消息。\n\n", j.Team.Project)
	b.WriteString(`按下面的格式写在回复最后：

## 卡在哪
一两句：时间主要多花在哪、根本原因是什么。没卡住就写「无」。

## 做得好的
- 每条一行，最多 3 条，写具体的事。

## 提议
- 新规矩：……（以后这个团队照着做，能避免这次的问题）
- 升全局：……（所有团队都该照着做的）
- 踩过的坑：现象 → 解法
- 项目知识：……
每条一行，最多 5 条，只写这次真的学到的；用户在记录里说过的话（标【用户】的）优先。没有就写「无」。提议不会自己生效，用户确认了才用。
`)
	return b.String()
}

var proposeRE = regexp.MustCompile(`^\s*[-*•]\s*(新规矩|升全局|踩过的坑|项目知识|偏好)\s*[:：]\s*(.+)$`)

// RetroProposal is one proposal of a retro.
type RetroProposal struct {
	Kind, Text string
	Global     bool
}

// RetroParsed is what a retro's reply says.
type RetroParsed struct {
	Stuck string
	Good  []string
	Props []RetroProposal
}

// ParseRetro reads a retro's reply.
func ParseRetro(reply string) RetroParsed {
	var p RetroParsed
	sec := ""
	for _, line := range strings.Split(reply, "\n") {
		if m := headRE.FindStringSubmatch(line); m != nil {
			switch t := strings.TrimSpace(m[1]); {
			case strings.HasPrefix(t, "卡在"):
				sec = "stuck"
			case strings.HasPrefix(t, "做得好"):
				sec = "good"
			case strings.HasPrefix(t, "提议"):
				sec = "prop"
			default:
				sec = ""
			}
			continue
		}
		l := strings.TrimSpace(line)
		if l == "" || none(l) == "" {
			continue
		}
		switch sec {
		case "stuck":
			if p.Stuck != "" {
				p.Stuck += "\n"
			}
			p.Stuck += l
		case "good":
			if t := strings.TrimSpace(strings.TrimLeft(l, "-*• ")); t != "" && len(p.Good) < 3 {
				p.Good = append(p.Good, cut(t, 120))
			}
		case "prop":
			m := proposeRE.FindStringSubmatch(l)
			if m == nil || len(p.Props) >= 5 {
				continue
			}
			text := strings.TrimSpace(strings.TrimRight(m[2], "（("))
			if none(text) == "" || utf8.RuneCountInString(text) < 4 {
				continue
			}
			kind := map[string]string{"新规矩": "rule", "升全局": "rule", "踩过的坑": "pit", "项目知识": "fact", "偏好": "pref"}[m[1]]
			p.Props = append(p.Props, RetroProposal{kind, cut(text, MaxMemoryText-1), m[1] == "升全局"})
		}
	}
	p.Stuck = cut(p.Stuck, 600)
	return p
}

// EndRetro records how retro j's turn ended: the lines it wrote, its
// proposals (waiting in 技能与记忆), and the document in the handoff folder.
func EndRetro(ctx context.Context, db *sql.DB, j *RetroJob, e Ended, handoff string, now time.Time) error {
	state, why := "done", ""
	var p RetroParsed
	if e.OK {
		p = ParseRetro(e.Reply)
		if p.Stuck == "" && len(p.Good) == 0 && len(p.Props) == 0 {
			state, why = "failed", "它这一轮没有按格式写复盘。本机算的数照样在。"
		}
	} else {
		state, why = "failed", e.Error+"。本机算的数照样在。"
	}
	for _, x := range p.Props {
		team := j.Work.TeamID
		if x.Global {
			team = 0
		}
		id, err := Propose(ctx, db, team, x.Kind, x.Text, "复盘 "+j.Work.Code+"「"+j.Work.Title+"」提的", "复盘 "+j.Work.Code, now)
		if err != nil {
			var bad Invalid
			if errors.As(err, &bad) {
				continue
			}
			return err
		}
		if id > 0 {
			if _, err := db.ExecContext(ctx, "UPDATE memory SET retro_id=? WHERE id=?", j.ID, id); err != nil {
				return err
			}
		}
	}
	good, _ := json.Marshal(p.Good)
	if _, err := db.ExecContext(ctx, "UPDATE team_retro SET state=?,stuck=?,good=?,error=?,credits=?,ended_at=? WHERE id=? AND state='running'",
		state, p.Stuck, string(good), why, e.Credits, now.UnixMilli(), j.ID); err != nil {
		return err
	}
	if handoff != "" {
		if r, err := GetRetro(ctx, db, j.ID); err == nil {
			if rel, err := writeRetroDoc(handoff, r, now); err == nil {
				_, _ = db.ExecContext(ctx, "UPDATE team_retro SET doc=? WHERE id=?", rel, j.ID)
			}
		}
	}
	return nil
}

// RecoverRetros ends the retros a previous process left running.
func RecoverRetros(ctx context.Context, db *sql.DB, now time.Time) error {
	return RecoverRetrosIn(ctx, db, now, Scope{})
}

// RecoverRetrosIn is RecoverRetros for the teams of s.
func RecoverRetrosIn(ctx context.Context, db *sql.DB, now time.Time, s Scope) error {
	_, err := db.ExecContext(ctx, "UPDATE team_retro SET state='failed',ended_at=?,error='AgentRelay 退出时复盘还没写完。本机算的数照样在。' WHERE state='running'"+s.cond("team_id"), now.UnixMilli())
	return err
}

// RetroSession records the session a retro ran in.
func RetroSession(ctx context.Context, db *sql.DB, j *RetroJob, session string) error {
	if !sessionRE.MatchString(session) {
		return nil
	}
	if _, err := db.ExecContext(ctx, "UPDATE team_retro SET session_id=? WHERE id=?", session, j.ID); err != nil {
		return err
	}
	if j.Own {
		_, err := db.ExecContext(ctx, "UPDATE team_member SET own_session=? WHERE id=? AND tool=? AND session_id='' AND own_session=''", session, j.Member.ID, j.Member.Tool)
		return err
	}
	return nil
}

const retroSelect = `SELECT x.id,x.task_id,x.team_id,COALESCE(t.name,''),COALESCE(k.title,''),x.state,x.stats,x.stuck,x.good,x.error,x.doc,x.started_at FROM team_retro x
 LEFT JOIN ai_team t ON t.id=x.team_id LEFT JOIN team_task k ON k.id=x.task_id`

func scanRetro(row interface{ Scan(...any) error }) (Retro, error) {
	var r Retro
	var stats, good string
	if err := row.Scan(&r.ID, &r.Task, &r.TeamID, &r.Team, &r.Title, &r.State, &stats, &r.Stuck, &good, &r.Error, &r.Doc, &r.At); err != nil {
		return r, err
	}
	r.Code = Code(r.Task)
	_ = json.Unmarshal([]byte(stats), &r.Stats)
	if r.Stats.Stages == nil {
		r.Stats.Stages = []RetroStage{}
	}
	if json.Unmarshal([]byte(good), &r.Good) != nil || r.Good == nil {
		r.Good = []string{}
	}
	r.Proposed = []Rule{}
	return r, nil
}

// GetRetro is retro id with its proposals (all states but forgotten).
func GetRetro(ctx context.Context, db *sql.DB, id int64) (Retro, error) {
	r, err := scanRetro(db.QueryRowContext(ctx, retroSelect+" WHERE x.id=?", id))
	if err != nil {
		return r, err
	}
	rows, err := db.QueryContext(ctx, "SELECT "+memoryCols+" FROM memory WHERE retro_id=? AND state<>'forgotten' ORDER BY id", id)
	if err != nil {
		return r, err
	}
	if r.Proposed, err = scanMemory(rows); err != nil {
		return r, err
	}
	return r, nil
}

// RetroOf is task's retro (sql.ErrNoRows when it has none).
func RetroOf(ctx context.Context, db *sql.DB, task int64) (Retro, error) {
	var id int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM team_retro WHERE task_id=?", task).Scan(&id); err != nil {
		return Retro{}, err
	}
	return GetRetro(ctx, db, id)
}

// RetroDecide is 全部采纳 or 都不要 on retro id's card: the proposals still
// waiting. The answer is the reply's title and text.
func RetroDecide(ctx context.Context, db *sql.DB, id int64, accept bool, now time.Time) (string, string, error) {
	r, err := GetRetro(ctx, db, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "复盘", "找不到这次复盘了。", nil
	}
	if err != nil {
		return "", "", err
	}
	title := "复盘 · " + r.Title
	n := 0
	for _, m := range r.Proposed {
		if m.State != "proposed" {
			continue
		}
		act := "reject"
		if accept {
			act = "accept"
		}
		if _, err := ChangeMemory(ctx, db, MemoryChange{Action: act, ID: m.ID}, now); err == nil {
			n++
		}
	}
	switch {
	case n == 0:
		return title, "这次复盘的提议都处理过了。要改，回电脑「技能与记忆」里改。", nil
	case accept:
		return title, fmt.Sprintf("采纳了 %d 条，下一次派活起就带上。不想要的随时在电脑「技能与记忆」里删。", n), nil
	}
	return title, fmt.Sprintf("这 %d 条都不要了。", n), nil
}

// RetroText is the retro as a message (the phone card's body).
func RetroText(r Retro) string {
	s := r.Stats
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s · %s\n", r.Team, r.Code, s.Outcome)
	cmp := func(now, avg float64, unit string, less bool) string {
		if s.Avg == nil || avg == 0 && now == 0 {
			return ""
		}
		d := now - avg
		switch {
		case d > 0.05:
			return fmt.Sprintf("（比平均多 %s%s）", num(round1(d)), unit)
		case d < -0.05:
			return fmt.Sprintf("（比平均少 %s%s）", num(round1(-d)), unit)
		}
		return "（和平均差不多）"
	}
	fmt.Fprintf(&b, "用时：%s 小时%s，成员干活 %s 小时\n", num(s.Hours), cmp(s.Hours, avgOf(s, "h"), " 小时", true), num(s.WorkHours))
	fmt.Fprintf(&b, "返工：%d 轮%s · 找你：%d 次%s\n", s.Rework, cmp(float64(s.Rework), avgOf(s, "r"), " 轮", true), s.Asked, cmp(float64(s.Asked), avgOf(s, "a"), " 次", true))
	fmt.Fprintf(&b, "额度：%s · 故障：%d 次\n", credits(s.Credits), s.Failures)
	if r.Stuck != "" {
		b.WriteString("卡在：" + r.Stuck + "\n")
	}
	for _, g := range r.Good {
		b.WriteString("做得好：" + g + "\n")
	}
	if r.State == "failed" || r.State == "skipped" {
		b.WriteString(r.Error + "\n")
	}
	waiting := 0
	for _, m := range r.Proposed {
		if m.State == "proposed" {
			waiting++
			scope := "这个团队"
			if m.TeamID == 0 {
				scope = "全局"
			}
			fmt.Fprintf(&b, "提议 %d（%s · %s）：%s\n", waiting, kinds[m.Kind], scope, m.Text)
		}
	}
	if waiting > 0 {
		b.WriteString("提议要你确认才生效。")
	}
	return strings.TrimRight(b.String(), "\n")
}

func avgOf(s RetroStats, k string) float64 {
	if s.Avg == nil {
		return 0
	}
	return map[string]float64{"h": s.Avg.Hours, "r": s.Avg.Rework, "a": s.Avg.Asked}[k]
}

// writeRetroDoc saves the retro in the handoff folder (复盘/), not in the
// project: AgentRelay does not write into the owner's working tree.
func writeRetroDoc(handoff string, r Retro, now time.Time) (string, error) {
	name := now.Format("2006-01-02") + "-" + strings.Map(func(c rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, c) || c < ' ' {
			return '-'
		}
		return c
	}, cut(r.Title, 40)) + ".md"
	rel := filepath.Join("复盘", r.Code+"-"+name)
	dir := filepath.Join(handoff, "复盘")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# 复盘：%s（%s）\n\n", r.Title, r.Code)
	b.WriteString(RetroText(r) + "\n\n## 各阶段\n")
	for _, s := range r.Stats.Stages {
		fmt.Fprintf(&b, "- %s：%d 次，%s 小时\n", s.Name, s.Turns, num(s.Hours))
	}
	path := filepath.Join(handoff, rel)
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	return rel, nil
}
