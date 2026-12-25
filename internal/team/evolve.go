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

// 自我进化第一段 (v7 第 9 步, 需求 87、88, 13h-evolve): the week's signals
// (retros stuck, failures, the owner's changes, what the owner turned
// down, the quota), counted on this Mac; a weekly improvement plan the
// evolution team's product member writes read-only; each item becomes a
// need of that team only when the owner hands it over, under the team's
// gates. Evolution spends at most EvoShare of the month's credits a week.
// Upgrading and going back a generation live in internal/evolve.

// EvoBase makes the executor request ids of a plan's turn.
const EvoBase int64 = RetroBase + 1<<32

// EvoShare is the share of the month's credits evolution may spend in a
// week (12-23: 10%).
const EvoShare = 0.10

// EvoSignals are a week's signals.
type EvoSignals struct {
	From      int64    `json:"from"`
	To        int64    `json:"to"`
	Stuck     []string `json:"stuck"`     // retros: where it got stuck
	Failures  []string `json:"failures"`  // runs that did not end well
	Revisions []string `json:"revisions"` // the owner's changes
	Rejected  []string `json:"rejected"`  // proposals the owner turned down
	Used      float64  `json:"used"`      // the month's credits used (0: unknown)
	Limit     float64  `json:"limit"`     // the month's credits (0: unknown)
}

func strs(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		if s = strings.TrimSpace(oneLine(s)); s != "" {
			out = append(out, cut(s, 200))
		}
	}
	return out, rows.Err()
}

// SignalsOf are the signals of [from, to).
func SignalsOf(ctx context.Context, db *sql.DB, from, to time.Time) (EvoSignals, error) {
	s := EvoSignals{From: from.UnixMilli(), To: to.UnixMilli()}
	f, t := s.From, s.To
	var err error
	if s.Stuck, err = strs(ctx, db, `SELECT CASE WHEN COALESCE(k.title,'')<>'' THEN k.title||'：'||x.stuck ELSE x.stuck END FROM team_retro x LEFT JOIN team_task k ON k.id=x.task_id WHERE x.stuck<>'' AND x.started_at>=? AND x.started_at<? ORDER BY x.id`, f, t); err != nil {
		return s, err
	}
	if s.Failures, err = strs(ctx, db, `SELECT CASE WHEN r.error<>'' THEN r.tool||'：'||r.outcome||' '||r.error ELSE r.tool||'：'||r.outcome||r.state END FROM team_run r
 WHERE (r.outcome IN ('failed','not_sent') OR r.state='unclear') AND r.created_at>=? AND r.created_at<? ORDER BY r.id`, f, t); err != nil {
		return s, err
	}
	rev, err := strs(ctx, db, `SELECT '提出修改：'||text FROM team_decision WHERE kind='revise' AND channel<>'auto' AND at>=? AND at<? ORDER BY id`, f, t)
	if err != nil {
		return s, err
	}
	re, err := strs(ctx, db, `SELECT '改选了按习惯替你定的回答' FROM delegation_use WHERE rechoice_state<>'' AND rechoice_at>=? AND rechoice_at<?`, f, t)
	if err != nil {
		return s, err
	}
	cfg, err := strs(ctx, db, `SELECT '配置改动不要：'||path FROM config_change WHERE state='rejected' AND updated_at>=? AND updated_at<?`, f, t)
	if err != nil {
		return s, err
	}
	s.Revisions = append(append(rev, re...), cfg...)
	mem, err := strs(ctx, db, `SELECT '记忆提议不要：'||text FROM memory WHERE origin='inferred' AND state='forgotten' AND updated_at>=? AND updated_at<?`, f, t)
	if err != nil {
		return s, err
	}
	mp, err := strs(ctx, db, `SELECT '分工提议不换：'||kind||' '||from_tool||'→'||to_tool FROM member_proposal WHERE state IN ('declined','reverted') AND decided_at>=? AND decided_at<?`, f, t)
	if err != nil {
		return s, err
	}
	dl, err := strs(ctx, db, `SELECT '交给它定：还是问我' FROM delegation WHERE state IN ('declined','revoked') AND decided_at>=? AND decided_at<?`, f, t)
	if err != nil {
		return s, err
	}
	s.Rejected = append(append(mem, mp...), dl...)
	return s, nil
}

// EvoTeam is the team that develops AgentRelay itself: its project is the
// AgentRelay source (go.mod says module agentrelay), it has a product
// member, and it is neither a long-term team nor one seen in the IDE.
func EvoTeam(ctx context.Context, db *sql.DB) (*Team, *Member, error) {
	ts, err := List(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	for i := range ts {
		t := &ts[i]
		if t.Long != nil || t.IDEVisible || !agentRelaySource(t.Project) {
			continue
		}
		for _, md := range t.Modules {
			for j := range md.Members {
				if md.Members[j].Role == "product" {
					m := md.Members[j]
					return t, &m, nil
				}
			}
		}
	}
	return nil, nil, nil
}

// evoNeed hands an improvement of the evolution team t as a need: by
// default 一个人干 to the dev member of product member m's module (the
// first dev of the team when that module has none), so a small change does
// not go through plan, design, test and fix; to m as 新功能 when the team
// has no dev member. It says who took it and in what words.
func evoNeed(ctx context.Context, db *sql.DB, env Env, t *Team, m *Member, goal, request string) (int64, string, error) {
	mod, lead, flow := int64(0), m, NeedFeature
	for _, md := range t.Modules {
		for _, a := range md.Members {
			if a.ID == m.ID {
				mod = md.ID
			}
		}
	}
	var dev *Member
	var devMod int64
	for _, md := range t.Modules {
		for j := range md.Members {
			if a := &md.Members[j]; a.Role == "dev" && (dev == nil || md.ID == mod && devMod != mod) {
				dev, devMod = a, md.ID
			}
		}
	}
	if dev != nil {
		lead, mod, flow = dev, devMod, NeedSolo
	}
	task, _, err := CreateNeed(ctx, db, env, NeedIntake{TeamID: t.ID, ModuleID: mod, MemberID: lead.ID, Goal: cut(goal, MaxGoal-1), Flow: flow, Request: request})
	if err != nil {
		return 0, "", err
	}
	if flow == NeedSolo {
		return task, fmt.Sprintf("按「一个人干」交给「%s」的%s：%s。它做完自测给你看结果，你同意了才合进 main。", t.Name, lead.Name, Code(task)), nil
	}
	return task, fmt.Sprintf("交给「%s」：%s。%s先出方案，到关口再找你。", t.Name, Code(task), lead.Name), nil
}

func agentRelaySource(dir string) bool {
	if dir == "" {
		return false
	}
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return false
	}
	first, _, _ := strings.Cut(string(b), "\n")
	return strings.TrimSpace(first) == "module agentrelay"
}

// EvoWeek is the Monday 09:00 a week's plan is due at.
func EvoWeek(now time.Time) time.Time {
	m := monday(now).Add(9 * time.Hour)
	if now.Before(m) {
		m = m.AddDate(0, 0, -7)
	}
	return m
}

// EvoSpent is what evolution spent this week (credits): the plans' turns,
// the needs handed over from them and the replays' judging.
func EvoSpent(ctx context.Context, db *sql.DB, now time.Time) (float64, error) {
	from := monday(now).UnixMilli()
	var plans, needs float64
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM evo_plan WHERE started_at>=?", from).Scan(&plans); err != nil {
		return 0, err
	}
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(SUM(r.credits),0) FROM team_run r JOIN evo_item i ON i.task_id=r.task_id WHERE i.task_id>0 AND r.created_at>=?", from).Scan(&needs); err != nil {
		return 0, err
	}
	var replays float64
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM evo_candidate WHERE started_at>=?", from).Scan(&replays); err != nil {
		return 0, err
	}
	return plans + needs + replays, nil
}

// EvoBudget says whether evolution may spend more this week: limit is the
// month's credits (0: unknown, then it does not refuse).
func EvoBudget(ctx context.Context, db *sql.DB, limit float64, now time.Time) (spent, capCredits float64, ok bool, err error) {
	spent, err = EvoSpent(ctx, db, now)
	if err != nil || limit <= 0 {
		return spent, 0, err == nil, err
	}
	capCredits = limit * EvoShare
	return spent, capCredits, spent < capCredits, nil
}

// EvoPlanJob is a plan to write.
type EvoPlanJob struct {
	ID      int64
	Team    Team
	Member  Member
	Session string
	Own     bool
	Prompt  string
	Signals EvoSignals
	Problem string
	Busy    bool
}

// StartEvoPlan records this week's plan (once a week unless force) and
// says who writes it; nil when there is one already or nothing to write
// from. quota is the month's credits (used, limit).
func StartEvoPlan(ctx context.Context, db *sql.DB, force bool, used, limit float64, now time.Time) (*EvoPlanJob, error) {
	week := EvoWeek(now)
	if !force {
		if now.Before(week) {
			return nil, nil
		}
		var n int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM evo_plan WHERE week=?", week.UnixMilli()).Scan(&n); err != nil || n > 0 {
			return nil, err
		}
	}
	var running int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM evo_plan WHERE state='running'").Scan(&running); err != nil || running > 0 {
		return nil, err
	}
	t, m, err := EvoTeam(ctx, db)
	if err != nil {
		return nil, err
	}
	if t == nil && !force {
		return nil, nil // no team develops AgentRelay here: nothing weekly
	}
	j := &EvoPlanJob{}
	if j.Signals, err = SignalsOf(ctx, db, week.AddDate(0, 0, -7), now); err != nil {
		return nil, err
	}
	j.Signals.Used, j.Signals.Limit = used, limit
	switch {
	case t == nil:
		j.Problem = "没有找到研发 AgentRelay 自己的团队（项目是 AgentRelay 的源码、有产品成员）。"
	default:
		j.Team, j.Member = *t, *m
		if _, _, ok, err := EvoBudget(ctx, db, limit, now); err != nil {
			return nil, err
		} else if !ok {
			j.Problem = "这周进化的额度用满了（上限是本月额度的 10%），下周接着。"
		}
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
			return j, nil
		}
		rs, err := CarriedMemories(ctx, db, j.Team.ID, MemoryBudget)
		if err != nil {
			return nil, err
		}
		j.Prompt = evoPrompt(j, rs)
	}
	state := "running"
	if j.Problem != "" {
		state = "skipped"
	}
	sig, _ := json.Marshal(j.Signals)
	at := now.UnixMilli()
	r, err := db.ExecContext(ctx, `INSERT INTO evo_plan(team_id,member_id,week,state,signals,error,started_at,ended_at) VALUES(?,?,?,?,?,?,?,?)`,
		j.Team.ID, j.Member.ID, week.UnixMilli(), state, string(sig), j.Problem, at, map[bool]int64{true: at}[state == "skipped"])
	if err != nil {
		return nil, err
	}
	j.ID, _ = r.LastInsertId()
	return j, nil
}

func evoPrompt(j *EvoPlanJob, rs []Rule) string {
	s := j.Signals
	var b strings.Builder
	fmt.Fprintf(&b, "你是 AI 团队「%s」的成员「%s」。这个团队研发 AgentRelay 自己（项目在 %s）。请按 AgentRelay 这一周在本机记下的信号，写下一代该改的几件事。\n\n", j.Team.Name, j.Member.Name, j.Team.Project)
	list := func(title string, xs []string) {
		fmt.Fprintf(&b, "## %s（%d）\n", title, len(xs))
		if len(xs) == 0 {
			b.WriteString("无\n")
		}
		for i, x := range xs {
			if i >= 20 {
				fmt.Fprintf(&b, "……还有 %d 条\n", len(xs)-20)
				break
			}
			b.WriteString("- " + x + "\n")
		}
		b.WriteString("\n")
	}
	list("复盘里卡住的地方", s.Stuck)
	list("故障", s.Failures)
	list("用户的修改意见", s.Revisions)
	list("用户点了不要的提议", s.Rejected)
	if s.Limit > 0 {
		fmt.Fprintf(&b, "本月 Kiro 额度用了 %.1f%%。\n\n", s.Used/s.Limit*100)
	}
	if len(rs) > 0 {
		b.WriteString("已有的规矩和记忆：" + rulesPrompt(rs) + "\n\n")
	}
	b.WriteString(`进化的边界（不许提）：不改红线和关口（始终问用户的事、用户看的关口、规矩里不许做的）；不让下一代自己换掉这一代；不删记录，不改用户采纳过的规矩；不放宽权限。

可以读项目里的代码和 git 记录核对原因。这次只读不改：不改文件、不提交、不推送、不发消息。

按下面的格式写在回复最后，最多 5 条，按值得做的先后排；信号里没有依据的不要写：

## 改进
- 一句话写改什么 ｜ 来自：哪个信号、几次 ｜ 大小：小、中或大，改哪一块
没有值得改的就写「无」。
`)
	return b.String()
}

var evoItemRE = regexp.MustCompile(`^\s*[-*•]\s*(.+?)\s*[｜|]\s*来自\s*[:：]\s*(.+?)\s*[｜|]\s*大小\s*[:：]\s*(.+)$`)

// EvoItem is one improvement.
type EvoItem struct {
	ID      int64  `json:"id"`
	Plan    int64  `json:"plan"`
	Title   string `json:"title"`
	Source  string `json:"source"`
	Size    string `json:"size"`
	State   string `json:"state"`
	Task    int64  `json:"task"`
	Code    string `json:"code,omitempty"`
	Decided int64  `json:"decided_at"`
}

// ParseEvoPlan reads a plan's reply.
func ParseEvoPlan(reply string) []EvoItem {
	var out []EvoItem
	in := false
	for _, line := range strings.Split(reply, "\n") {
		if m := headRE.FindStringSubmatch(line); m != nil {
			in = strings.HasPrefix(strings.TrimSpace(m[1]), "改进")
			continue
		}
		if !in || len(out) >= 5 {
			continue
		}
		m := evoItemRE.FindStringSubmatch(line)
		if m == nil || none(m[1]) == "" || utf8.RuneCountInString(m[1]) < 4 {
			continue
		}
		out = append(out, EvoItem{Title: cut(m[1], 120), Source: cut(m[2], 160), Size: cut(m[3], 60)})
	}
	return out
}

// EndEvoPlan records how plan j's turn ended.
func EndEvoPlan(ctx context.Context, db *sql.DB, j *EvoPlanJob, e Ended, now time.Time) error {
	state, why := "done", ""
	var items []EvoItem
	if e.OK {
		items = ParseEvoPlan(e.Reply)
		if len(items) == 0 && !strings.Contains(e.Reply, "无") {
			state, why = "failed", "它这一轮没有按格式写改进计划。"
		}
	} else {
		state, why = "failed", e.Error
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, it := range items {
		if _, err := tx.ExecContext(ctx, "INSERT INTO evo_item(plan_id,title,source,size,state) VALUES(?,?,?,?,'proposed')", j.ID, it.Title, it.Source, it.Size); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE evo_plan SET state=?,error=?,credits=?,ended_at=? WHERE id=? AND state='running'", state, why, e.Credits, now.UnixMilli(), j.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// RecoverEvoPlans ends the plans a previous process left running.
func RecoverEvoPlans(ctx context.Context, db *sql.DB, now time.Time) error {
	_, err := db.ExecContext(ctx, "UPDATE evo_plan SET state='failed',ended_at=?,error='AgentRelay 退出时计划还没写完。' WHERE state='running'", now.UnixMilli())
	return err
}

// EvoPlanSession records the session a plan ran in.
func EvoPlanSession(ctx context.Context, db *sql.DB, j *EvoPlanJob, session string) error {
	if !sessionRE.MatchString(session) {
		return nil
	}
	if _, err := db.ExecContext(ctx, "UPDATE evo_plan SET session_id=? WHERE id=?", session, j.ID); err != nil {
		return err
	}
	if j.Own {
		_, err := db.ExecContext(ctx, "UPDATE team_member SET own_session=? WHERE id=? AND tool=? AND session_id='' AND own_session=''", session, j.Member.ID, j.Member.Tool)
		return err
	}
	return nil
}

// EvoPlan is a plan as the page and the phone show it.
type EvoPlan struct {
	ID      int64      `json:"id"`
	TeamID  int64      `json:"team"`
	Team    string     `json:"team_name"`
	State   string     `json:"state"`
	Error   string     `json:"error"`
	Credits float64    `json:"credits"`
	At      int64      `json:"at"`
	Ended   int64      `json:"ended_at"`
	Items   []EvoItem  `json:"items"`
	Signals EvoSignals `json:"signals"`
}

// LatestEvoPlan is the newest plan (nil: none).
func LatestEvoPlan(ctx context.Context, db *sql.DB) (*EvoPlan, error) {
	var id int64
	err := db.QueryRowContext(ctx, "SELECT id FROM evo_plan ORDER BY id DESC LIMIT 1").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p, err := EvoPlanOf(ctx, db, id)
	return &p, err
}

// EvoPlanOf is plan id with its items.
func EvoPlanOf(ctx context.Context, db *sql.DB, id int64) (EvoPlan, error) {
	var p EvoPlan
	var sig string
	if err := db.QueryRowContext(ctx, `SELECT p.id,p.team_id,COALESCE(t.name,''),p.state,p.error,p.credits,p.started_at,p.ended_at,p.signals FROM evo_plan p LEFT JOIN ai_team t ON t.id=p.team_id WHERE p.id=?`, id).
		Scan(&p.ID, &p.TeamID, &p.Team, &p.State, &p.Error, &p.Credits, &p.At, &p.Ended, &sig); err != nil {
		return p, err
	}
	_ = json.Unmarshal([]byte(sig), &p.Signals)
	rows, err := db.QueryContext(ctx, "SELECT id,plan_id,title,source,size,state,task_id,decided_at FROM evo_item WHERE plan_id=? ORDER BY id", id)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	p.Items = []EvoItem{}
	for rows.Next() {
		var it EvoItem
		if err := rows.Scan(&it.ID, &it.Plan, &it.Title, &it.Source, &it.Size, &it.State, &it.Task, &it.Decided); err != nil {
			return p, err
		}
		if it.Task > 0 {
			it.Code = Code(it.Task)
		}
		p.Items = append(p.Items, it)
	}
	return p, rows.Err()
}

// EvoPlansUnsent are the finished plans whose card was not posted (marked).
func EvoPlansUnsent(ctx context.Context, db *sql.DB) ([]EvoPlan, error) {
	rows, err := db.QueryContext(ctx, "SELECT id FROM evo_plan WHERE sent=0 AND state<>'running'")
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	var out []EvoPlan
	for _, id := range ids {
		if _, err := db.ExecContext(ctx, "UPDATE evo_plan SET sent=1 WHERE id=?", id); err != nil {
			return nil, err
		}
		p, err := EvoPlanOf(ctx, db, id)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// DecideEvoItem is the owner's 交给研发 (hand) or 不做 (decline) on item id;
// envOf is the evolution team's environment. limit is the month's credits.
func DecideEvoItem(ctx context.Context, db *sql.DB, id int64, hand bool, limit float64, envOf func(context.Context, int64) (Env, error), now time.Time) (string, error) {
	var it EvoItem
	var teamID int64
	err := db.QueryRowContext(ctx, "SELECT i.id,i.plan_id,i.title,i.source,i.state,i.task_id,p.team_id FROM evo_item i JOIN evo_plan p ON p.id=i.plan_id WHERE i.id=?", id).
		Scan(&it.ID, &it.Plan, &it.Title, &it.Source, &it.State, &it.Task, &teamID)
	if errors.Is(err, sql.ErrNoRows) {
		return "找不到这一条了。", nil
	}
	if err != nil {
		return "", err
	}
	switch it.State {
	case "handed":
		return "这一条已经交给研发了（" + Code(it.Task) + "）。", nil
	case "declined":
		return "这一条你选了不做。", nil
	}
	if !hand {
		if _, err := db.ExecContext(ctx, "UPDATE evo_item SET state='declined',decided_at=? WHERE id=? AND state='proposed'", now.UnixMilli(), id); err != nil {
			return "", err
		}
		return "好，「" + it.Title + "」不做。", nil
	}
	if _, _, ok, err := EvoBudget(ctx, db, limit, now); err != nil {
		return "", err
	} else if !ok {
		return "这周进化的额度用满了（上限是本月额度的 10%），下周一再交给研发。", nil
	}
	t, m, err := EvoTeam(ctx, db)
	if err != nil {
		return "", err
	}
	if t == nil || t.ID != teamID {
		return "研发 AgentRelay 自己的团队变了，请回到电脑重新出计划。", nil
	}
	env, err := envOf(ctx, t.ID)
	if err != nil {
		return "读不到团队「" + t.Name + "」的配置，请回到电脑处理。", nil
	}
	goal := "自我进化：" + it.Title + "\n来自：" + it.Source + "\n（AgentRelay 本周改进计划里的一条，用户交给研发的。改动尽量小。）"
	task, said, err := evoNeed(ctx, db, env, t, m, goal, fmt.Sprintf("evo-item-%d", id))
	var bad Invalid
	if errors.As(err, &bad) {
		return "没能交给研发：" + string(bad), nil
	}
	if err != nil {
		return "", err
	}
	if _, err := db.ExecContext(ctx, "UPDATE evo_item SET state='handed',task_id=?,decided_at=? WHERE id=? AND state='proposed'", task, now.UnixMilli(), id); err != nil {
		return "", err
	}
	return "已" + said, nil
}

// EvoPlanText is a plan's phone card body.
func EvoPlanText(p EvoPlan) string {
	lines := []string{p.Team + " · 按这周的信号"}
	if p.State != "done" {
		return strings.Join(append(lines, "这周没出成计划："+p.Error), "\n")
	}
	if len(p.Items) == 0 {
		return strings.Join(append(lines, "这周的信号里没有值得改的。"), "\n")
	}
	for i, it := range p.Items {
		lines = append(lines, fmt.Sprintf("%d. %s（%s）", i+1, it.Title, it.Source))
	}
	lines = append(lines, fmt.Sprintf("点了才交给研发，默认按「一个人干」：研发做完自测给你看，你同意了才合进 main。这次出计划用了 %s 额度。", credits(p.Credits)))
	return strings.Join(lines, "\n")
}

// EvoDone are the handed items whose need is done (closed, or merged or
// released) and not told yet; they are marked told.
func EvoDone(ctx context.Context, db *sql.DB) ([]EvoItem, error) {
	rows, err := db.QueryContext(ctx, `SELECT i.id,i.plan_id,i.title,i.source,i.size,i.state,i.task_id,i.decided_at FROM evo_item i JOIN team_task t ON t.id=i.task_id
 WHERE i.state='handed' AND i.done_told=0 AND (t.state='closed' OR EXISTS(SELECT 1 FROM team_release r WHERE r.task_id=t.id AND r.state='live'))`)
	if err != nil {
		return nil, err
	}
	var out []EvoItem
	for rows.Next() {
		var it EvoItem
		if err := rows.Scan(&it.ID, &it.Plan, &it.Title, &it.Source, &it.Size, &it.State, &it.Task, &it.Decided); err != nil {
			rows.Close()
			return nil, err
		}
		it.Code = Code(it.Task)
		out = append(out, it)
	}
	rows.Close()
	for _, it := range out {
		if _, err := db.ExecContext(ctx, "UPDATE evo_item SET done_told=1 WHERE id=?", it.ID); err != nil {
			return nil, err
		}
	}
	return out, rows.Err()
}
