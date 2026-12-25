package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"agentrelay/internal/redact"
)

// 长期团队的定期检查（v7 第 7 步）: at the times of a team's Long, the
// team runner wakes the team's member (Checker) to read the key results
// and write a short report. Due finds what is due by the clock alone; no
// model is called before a check starts.

// CheckBase offsets checks in executor requests (Request.Task and Run),
// above the team dispatches' RunBase range.
const CheckBase int64 = RunBase + 1<<36

// CatchUp is how late a check AgentRelay was not running for is still
// made up: once, when it starts again within it.
const CatchUp = 6 * time.Hour

// Due is one check due now.
type Due struct {
	Team int64
	Kind string // daily, weekly
	At   time.Time
}

// Dues are the checks due at now (one per team and kind: the latest time
// passed, not checked yet, set after the goal was last saved, within
// CatchUp), and when the next one falls due after now (zero: none).
func Dues(ctx context.Context, db *sql.DB, now time.Time) ([]Due, time.Time, error) {
	rows, err := db.QueryContext(ctx, "SELECT team_id,daily_at,week_day,week_at,paused,updated_at FROM team_goal ORDER BY team_id")
	if err != nil {
		return nil, time.Time{}, err
	}
	type goal struct {
		id      int64
		l       Long
		updated int64
	}
	var gs []goal
	for rows.Next() {
		var g goal
		if err := rows.Scan(&g.id, &g.l.Daily, &g.l.WeekDay, &g.l.WeekAt, &g.l.Paused, &g.updated); err != nil {
			rows.Close()
			return nil, time.Time{}, err
		}
		gs = append(gs, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	var out []Due
	var next time.Time
	for _, g := range gs {
		if g.l.Paused {
			continue
		}
		if at, kind := g.l.NextCheck(now); kind != "" && (next.IsZero() || at.Before(next)) {
			next = at
		}
		for _, k := range []struct {
			kind         string
			minute, wday int
		}{{"daily", g.l.Daily, -1}, {"weekly", g.l.WeekAt, g.l.WeekDay}} {
			if k.minute < 0 || k.kind == "weekly" && k.wday < 0 {
				continue
			}
			at := before(now, k.minute, k.wday)
			if at.IsZero() || at.UnixMilli() <= g.updated || now.Sub(at) > CatchUp {
				continue
			}
			var seen bool
			if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM team_check WHERE team_id=? AND kind=? AND due_at=?)", g.id, k.kind, at.UnixMilli()).Scan(&seen); err != nil {
				return nil, time.Time{}, err
			}
			if !seen {
				out = append(out, Due{Team: g.id, Kind: k.kind, At: at})
			}
		}
	}
	return out, next, nil
}

// before is the last minute-of-day minute (on weekday, -1 any day) at or
// before now.
func before(now time.Time, minute, weekday int) time.Time {
	y, m, d := now.Date()
	for i := 0; i <= 7; i++ {
		t := time.Date(y, m, d-i, minute/60, minute%60, 0, 0, now.Location())
		if !t.After(now) && (weekday < 0 || int(t.Weekday()) == weekday) {
			return t
		}
	}
	return time.Time{}
}

// LongCheck is one check about to run: the team, its goal, the member doing
// it and the session to continue.
type LongCheck struct {
	ID      int64
	Kind    string
	At      time.Time
	Team    Team
	Long    Long
	Member  Member
	Session string // "" makes a new one
	Own     bool   // Session is (or will be) AgentRelay's 专属会话
	Rules   []Rule // the team's facts and rules
	Prompt  string
	// Problem: the check cannot run now; it is recorded skipped.
	Problem string
	// Busy: the member is on a team task; the check waits for it.
	Busy bool
}

// Checker is the member who checks: the team's first member.
func checker(t Team) *Member {
	for _, m := range t.Modules {
		for _, a := range m.Members {
			return &a
		}
	}
	return nil
}

// PrepareCheck reads what due needs. It writes nothing; a nil LongCheck means
// the goal is gone or paused meanwhile.
func PrepareCheck(ctx context.Context, db *sql.DB, d Due, dayStart int64) (*LongCheck, error) {
	ts, err := List(ctx, db)
	if err != nil {
		return nil, err
	}
	var c *LongCheck
	for _, t := range ts {
		if t.ID == d.Team && t.Long != nil && !t.Long.Paused {
			c = &LongCheck{Kind: d.Kind, At: d.At, Team: t, Long: *t.Long}
		}
	}
	if c == nil {
		return nil, nil
	}
	a := checker(c.Team)
	if a == nil {
		c.Problem = "团队里还没有成员，没有人来检查。请在「成员与会话」里加一位。"
		return c, nil
	}
	c.Member = *a
	if c.Team.IDEVisible {
		c.Problem = "团队设置要求在 IDE 里看得到过程，AgentRelay 不在后台检查。"
		return c, nil
	}
	if len(c.Long.KRs) == 0 && c.Kind == "daily" {
		c.Problem = "长期目标还没有关键结果，没有要读的数。"
		return c, nil
	}
	var own string
	if err := db.QueryRowContext(ctx, "SELECT own_session FROM team_member WHERE id=?", a.ID).Scan(&own); err != nil {
		return nil, err
	}
	c.Session, c.Own = a.Session, a.Session == ""
	if c.Own {
		c.Session = own
	}
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM team_run WHERE member_id=? AND state IN ('recorded','sent'))", a.ID).Scan(&c.Busy); err != nil {
		return nil, err
	}
	if a.Tool == "kiro" && a.Daily > 0 {
		var used float64
		if err := db.QueryRowContext(ctx, "SELECT (SELECT COALESCE(SUM(credits),0) FROM team_run WHERE member_id=? AND created_at>=?)+(SELECT COALESCE(SUM(credits),0) FROM team_check WHERE member_id=? AND started_at>=?)",
			a.ID, dayStart, a.ID, dayStart).Scan(&used); err != nil {
			return nil, err
		}
		if used >= float64(a.Daily) {
			c.Problem = fmt.Sprintf("「%s」今天已用 %s 额度，达到每日上限 %d，这次没有检查。", a.Name, credits(used), a.Daily)
			return c, nil
		}
	}
	var recent []Report
	if c.Kind == "weekly" {
		if recent, err = reportsOf(ctx, db, c.Team.ID, d.At.Add(-7*24*time.Hour).UnixMilli(), 20); err != nil {
			return nil, err
		}
	}
	if c.Rules, err = CarriedMemories(ctx, db, c.Team.ID, MemoryBudget); err != nil {
		return nil, err
	}
	c.Prompt = checkPrompt(c, recent)
	return c, nil
}

// StartCheck records c as running; false when it was recorded before (a
// second wake for the same time).
func StartCheck(ctx context.Context, db *sql.DB, c *LongCheck, now time.Time) (bool, error) {
	state, why := "running", ""
	if c.Problem != "" {
		state, why = "skipped", c.Problem
	}
	r, err := db.ExecContext(ctx, `INSERT INTO team_check(team_id,member_id,kind,due_at,state,session_id,started_at,ended_at,error) VALUES(?,?,?,?,?,?,?,?,?)
 ON CONFLICT(team_id,kind,due_at) DO NOTHING`, c.Team.ID, c.Member.ID, c.Kind, c.At.UnixMilli(), state, c.Session, now.UnixMilli(), map[bool]int64{true: now.UnixMilli()}[state == "skipped"], why)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		return false, nil
	}
	c.ID, err = r.LastInsertId()
	return true, err
}

// CheckSession records the session a check ran in; a new 专属会话 becomes
// the member's.
func CheckSession(ctx context.Context, db *sql.DB, c *LongCheck, session string) error {
	if !sessionRE.MatchString(session) {
		return nil
	}
	if _, err := db.ExecContext(ctx, "UPDATE team_check SET session_id=? WHERE id=?", session, c.ID); err != nil {
		return err
	}
	if c.Own {
		_, err := db.ExecContext(ctx, "UPDATE team_member SET own_session=? WHERE id=? AND tool=? AND session_id='' AND own_session=''", session, c.Member.ID, c.Member.Tool)
		return err
	}
	return nil
}

// Reading is one key result as a check read it.
type Reading struct {
	KR     int64    `json:"kr"`
	Name   string   `json:"name"`
	Op     string   `json:"op"`
	Target float64  `json:"target"`
	Unit   string   `json:"unit"`
	Value  *float64 `json:"value"`
	Note   string   `json:"note"`
	Over   bool     `json:"over"`
}

// Report is a check as the console and the phone show it.
type Report struct {
	ID       int64     `json:"id"`
	Kind     string    `json:"kind"`
	At       int64     `json:"at"`
	State    string    `json:"state"`
	Readings []Reading `json:"readings"`
	Summary  string    `json:"summary"`
	Advice   string    `json:"advice"`
	Over     int       `json:"over"`
	Error    string    `json:"error"`
	Credits  float64   `json:"credits"`
	// Evidence: where the member read each number (its 证据 section,
	// screened); "" for a check before 0044 or one that wrote none.
	Evidence string `json:"evidence,omitempty"`
	// Decision: dev (交给研发, NeedTask is the need), skip (先不管) or "".
	Decision string `json:"decision"`
	NeedTask int64  `json:"need_task,omitempty"`
	NeedTeam int64  `json:"need_team,omitempty"`
}

// Ended is how a check's turn ended.
type Ended struct {
	OK      bool   // the turn finished
	Reply   string // its last answer
	Error   string // why it did not, in the owner's words
	Credits float64
}

// EndCheck records the end of c: the readings it gave go to the key
// results (a key result it could not read keeps its last value), the
// report to the check.
func EndCheck(ctx context.Context, db *sql.DB, c *LongCheck, e Ended, now time.Time) (Report, error) {
	rep := Report{ID: c.ID, Kind: c.Kind, At: c.At.UnixMilli(), Credits: e.Credits, Readings: []Reading{}}
	if e.OK {
		rep.Readings, rep.Summary, rep.Advice = ParseCheck(e.Reply, c.Long.KRs)
		rep.Evidence = ReplyEvidence(e.Reply)
		if c.Kind == "daily" && !readAny(rep.Readings) && rep.Summary == "" {
			e.OK, e.Error = false, "它这一轮没有按格式写读数和结论。"
		}
	}
	rep.State, rep.Error = "done", ""
	if !e.OK {
		rep.State, rep.Error = "failed", e.Error
	}
	for _, r := range rep.Readings {
		if r.Over {
			rep.Over++
		}
	}
	js, _ := json.Marshal(rep.Readings)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return rep, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE team_check SET state=?,ended_at=?,credits=?,readings=?,summary=?,advice=?,over=?,error=?,evidence=? WHERE id=? AND state='running'",
		rep.State, now.UnixMilli(), e.Credits, string(js), rep.Summary, rep.Advice, rep.Over, rep.Error, rep.Evidence, c.ID); err != nil {
		return rep, err
	}
	for _, r := range rep.Readings {
		if r.Value == nil {
			continue
		}
		// Only while the key result is still what was asked: a target
		// changed meanwhile drops the reading.
		if _, err := tx.ExecContext(ctx, "UPDATE team_kr SET value=?,read_at=?,note=? WHERE id=? AND team_id=? AND op=? AND target=?",
			*r.Value, now.UnixMilli(), r.Note, r.KR, c.Team.ID, r.Op, r.Target); err != nil {
			return rep, err
		}
	}
	return rep, tx.Commit()
}

func readAny(rs []Reading) bool {
	for _, r := range rs {
		if r.Value != nil {
			return true
		}
	}
	return false
}

// CheckSent marks check id's report posted.
func CheckSent(ctx context.Context, db *sql.DB, id int64) error {
	_, err := db.ExecContext(ctx, "UPDATE team_check SET sent=1 WHERE id=?", id)
	return err
}

// RecoverChecks ends the checks a previous process left running: their
// outcome is unknown, they are not run again.
func RecoverChecks(ctx context.Context, db *sql.DB, now time.Time) error {
	return RecoverChecksIn(ctx, db, now, Scope{})
}

// RecoverChecksIn is RecoverChecks for the teams of s.
func RecoverChecksIn(ctx context.Context, db *sql.DB, now time.Time, s Scope) error {
	_, err := db.ExecContext(ctx, "UPDATE team_check SET state='failed',ended_at=?,error='AgentRelay 退出时这次检查还没做完，没有重查。' WHERE state='running'"+s.cond("team_id"), now.UnixMilli())
	return err
}

// reportsOf are team's checks since (newest first, at most n).
func reportsOf(ctx context.Context, q querier, team, since int64, n int) ([]Report, error) {
	rows, err := q.QueryContext(ctx, `SELECT id,kind,due_at,state,readings,summary,advice,over,error,credits,evidence,decision,need_task,
 COALESCE((SELECT t.team_id FROM team_task t WHERE t.id=need_task),0) FROM team_check
 WHERE team_id=? AND due_at>=? AND state<>'running' ORDER BY due_at DESC,id DESC LIMIT ?`, team, since, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Report{}
	for rows.Next() {
		var r Report
		var js string
		if err := rows.Scan(&r.ID, &r.Kind, &r.At, &r.State, &js, &r.Summary, &r.Advice, &r.Over, &r.Error, &r.Credits, &r.Evidence, &r.Decision, &r.NeedTask, &r.NeedTeam); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(js), &r.Readings) != nil || r.Readings == nil {
			r.Readings = []Reading{}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Reports are team's last n checks, newest first.
func Reports(ctx context.Context, db *sql.DB, team int64, n int) ([]Report, error) {
	return reportsOf(ctx, db, team, 0, n)
}

func checkPrompt(c *LongCheck, recent []Report) string {
	var b strings.Builder
	what := map[string]string{"daily": "每日检查", "weekly": "每周小结"}[c.Kind]
	fmt.Fprintf(&b, "你是 AI 团队「%s」的成员「%s」。这个团队是长期团队，现在是 %s 的%s。\n\n", c.Team.Name, c.Member.Name, c.At.Format("01-02 15:04"), what)
	if c.Member.Prompt != "" {
		fmt.Fprintf(&b, "你的职责：%s\n\n", c.Member.Prompt)
	}
	fmt.Fprintf(&b, "长期目标：%s\n\n", c.Long.Goal)
	if len(c.Long.KRs) > 0 {
		b.WriteString("关键结果（每一项都要读出现在的数）：\n")
		for _, k := range c.Long.KRs {
			fmt.Fprintf(&b, "- %s：目标 %s %s%s", k.Name, opWord(k.Op), num(k.Target), k.Unit)
			if k.Value != nil {
				fmt.Fprintf(&b, "；上次读数 %s%s", num(*k.Value), k.Unit)
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	if c.Kind == "weekly" {
		b.WriteString("这是每周小结：回顾这一周，读数怎么变的，出过什么问题，下周建议做什么。")
		if len(recent) > 0 {
			b.WriteString("这一周的检查记录：\n")
			for i := len(recent) - 1; i >= 0; i-- {
				r := recent[i]
				fmt.Fprintf(&b, "- %s %s：%s\n", time.UnixMilli(r.At).In(c.At.Location()).Format("01-02 15:04"), map[string]string{"daily": "每日检查", "weekly": "每周小结"}[r.Kind], cut(oneLine(firstOf(r.Summary, r.Error)), 120))
			}
		}
		b.WriteString("\n")
	}
	if len(c.Rules) > 0 {
		b.WriteString(strings.TrimSpace(rulesPrompt(c.Rules)) + "\n\n")
	}
	fmt.Fprintf(&b, "项目在 %s。这次只读不改：不改项目里的文件，不提交、不推送、不部署，也不发消息给别人。临时文件写到 $TMPDIR。\n\n", c.Team.Project)
	b.WriteString("做完后，在回复的最后按下面的格式写，AgentRelay 会把它整理成汇报发给用户：\n\n## 读数\n")
	if len(c.Long.KRs) == 0 {
		b.WriteString("（没有关键结果，这一节写「无」）\n")
	}
	for _, k := range c.Long.KRs {
		fmt.Fprintf(&b, "- %s：数字（一句说明）\n", k.Name)
	}
	b.WriteString("\n每项一行，名称照抄，数字不带单位。读不到就写「读不到（原因）」。\n\n## 结论\n一两句话：现在怎么样，有没有越线的，像是什么原因。\n\n## 建议\n要用户做什么或交给谁做；没有就写「无」。\n\n## 证据\n每个读数一行：从哪读的（跑的命令、看的文件或页面）和看到的原样数字。不要贴密钥、口令或用户的个人信息。\n")
	return b.String()
}

func opWord(op string) string {
	return map[string]string{"<": "低于", "<=": "不高于", ">": "高于", ">=": "不低于"}[op]
}

func num(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

var (
	readingRE = regexp.MustCompile(`^\s*[-*•]\s*(.+?)\s*[:：]\s*(.*)$`)
	readNumRE = regexp.MustCompile(`^[<>≈~约]?\s*(-?\d+(?:\.\d+)?)`)
	headRE    = regexp.MustCompile(`^\s*#{1,4}\s*(.+?)\s*$`)
)

// MaxEvidence bounds a check's evidence as kept.
const MaxEvidence = 2000

// ReplyEvidence is the 证据 section of a check's reply, screened for
// credentials and cut to MaxEvidence ("" when there is none).
func ReplyEvidence(reply string) string {
	var keep []string
	in := false
	for _, line := range strings.Split(reply, "\n") {
		if m := headRE.FindStringSubmatch(line); m != nil {
			in = strings.HasPrefix(strings.TrimSpace(m[1]), "证据")
			continue
		}
		if in {
			keep = append(keep, line)
		}
	}
	return cut(none(redact.Screen(block(keep))), MaxEvidence)
}

// ParseCheck reads a check's reply: the readings of krs (by name), the
// conclusion and the advice. Lines it does not know are left out; a key
// result not in the reply is not read.
func ParseCheck(reply string, krs []KR) ([]Reading, string, string) {
	sec := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(reply, "\n") {
		if m := headRE.FindStringSubmatch(line); m != nil {
			switch t := strings.TrimSpace(m[1]); {
			case strings.HasPrefix(t, "读数"):
				cur = "read"
			case strings.HasPrefix(t, "结论"):
				cur = "sum"
			case strings.HasPrefix(t, "建议"):
				cur = "adv"
			default:
				cur = ""
			}
			continue
		}
		if cur != "" {
			sec[cur] = append(sec[cur], line)
		}
	}
	got := map[string][2]string{}
	for _, line := range sec["read"] {
		if m := readingRE.FindStringSubmatch(line); m != nil {
			name := strings.ToLower(strings.TrimSpace(m[1]))
			if _, ok := got[name]; !ok {
				got[name] = [2]string{m[1], strings.TrimSpace(m[2])}
			}
		}
	}
	out := []Reading{}
	for _, k := range krs {
		r := Reading{KR: k.ID, Name: k.Name, Op: k.Op, Target: k.Target, Unit: k.Unit}
		v, ok := got[strings.ToLower(k.Name)]
		if !ok {
			r.Note = "这次没有读到"
			out = append(out, r)
			continue
		}
		text := strings.TrimSpace(v[1])
		if m := readNumRE.FindStringSubmatch(text); m != nil {
			if f, err := strconv.ParseFloat(m[1], 64); err == nil {
				r.Value = &f
				text = strings.TrimSpace(text[len(m[0]):])
				text = strings.TrimSpace(strings.TrimPrefix(text, k.Unit))
			}
		}
		r.Note = cut(strings.Trim(strings.TrimSpace(text), "（）()"), 80)
		if r.Value == nil && r.Note == "" {
			r.Note = "这次没有读到"
		}
		r.Over = KR{Op: k.Op, Target: k.Target, Value: r.Value}.Over()
		out = append(out, r)
	}
	return out, cut(block(sec["sum"]), 400), cut(none(block(sec["adv"])), 400)
}

func block(lines []string) string {
	var keep []string
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

func none(s string) string {
	if t := strings.Trim(s, "-*• 。."); t == "无" || t == "没有" {
		return ""
	}
	return s
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) > n {
		return string([]rune(s)[:n]) + "…"
	}
	return s
}

// CheckText is the report as a message to the owner's phone.
func CheckText(teamName string, r Report, loc *time.Location) string {
	var b strings.Builder
	what := map[string]string{"daily": "每日检查", "weekly": "每周小结"}[r.Kind]
	fmt.Fprintf(&b, "%s · %s（%s）\n", teamName, what, time.UnixMilli(r.At).In(loc).Format("01-02 15:04"))
	if r.State != "done" {
		fmt.Fprintf(&b, "这次没有查成：%s", r.Error)
		return b.String()
	}
	for _, x := range r.Readings {
		goal := "目标 " + opWord(x.Op) + " " + num(x.Target) + x.Unit
		switch {
		case x.Value == nil:
			fmt.Fprintf(&b, "%s：读不到（%s）\n", x.Name, x.Note)
		case x.Over:
			fmt.Fprintf(&b, "%s %s%s，越线（%s）", x.Name, num(*x.Value), x.Unit, goal)
		default:
			fmt.Fprintf(&b, "%s %s%s ✓（%s）", x.Name, num(*x.Value), x.Unit, goal)
		}
		if x.Value != nil {
			if x.Note != "" {
				b.WriteString("：" + x.Note)
			}
			b.WriteString("\n")
		}
	}
	if r.Summary != "" {
		b.WriteString("结论：" + r.Summary + "\n")
	}
	if r.Advice != "" {
		b.WriteString("建议：" + r.Advice + "\n")
	}
	if r.Credits > 0 {
		fmt.Fprintf(&b, "这次用了 %s 额度。", credits(r.Credits))
	}
	return strings.TrimRight(b.String(), "\n")
}
