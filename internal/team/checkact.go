package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 长期团队的汇报卡片（手机 ⑯⑰⑱）: 交给研发 and 先不管 on a check's report,
// and a reply quoting the report that adds a key result to the goal
// (「以后支付失败率超过 1% 也告诉我」) or takes it back (撤回). All local:
// no model is called.

// Check card options (im.Callback.Option of a check's buttons).
const (
	CheckToDev    = "chk-dev"
	CheckSkip     = "chk-skip"
	CheckEvidence = "chk-ev" // 证据 ▾: where each number was read
)

// CheckCard is a check's report as the phone card shows it.
type CheckCard struct {
	ID      int64
	Team    string
	Title   string // 骑牛记运维 · 每日检查
	Text    string // the report (CheckText)
	Over    bool
	Weekly  bool
	Advice  bool // it advises something (a weekly summary's 交给研发排)
	Decided bool
	Night   bool // the team wants an over-the-line report at night too
	// To is the dev team 交给研发 hands it to ("" none: the card says so).
	To string
}

// CardOf is check id's card.
func CardOf(ctx context.Context, db *sql.DB, id int64, loc *time.Location) (CheckCard, error) {
	var c CheckCard
	var teamID int64
	var night bool
	var decision string
	err := db.QueryRowContext(ctx, `SELECT c.team_id,t.name,COALESCE(g.night,1),c.decision FROM team_check c JOIN ai_team t ON t.id=c.team_id
 LEFT JOIN team_goal g ON g.team_id=c.team_id WHERE c.id=?`, id).Scan(&teamID, &c.Team, &night, &decision)
	if err != nil {
		return c, err
	}
	rs, err := reportsOf(ctx, db, teamID, 0, 1<<30)
	if err != nil {
		return c, err
	}
	for _, r := range rs {
		if r.ID == id {
			c.ID, c.Over, c.Weekly, c.Advice, c.Night, c.Decided = id, r.Over > 0, r.Kind == "weekly", r.Advice != "", night, decision != ""
			c.Title = c.Team + " · " + map[string]string{"daily": "每日检查", "weekly": "每周小结"}[r.Kind]
			c.Text = CheckText(c.Team, r, loc)
			if i := strings.Index(c.Text, "\n"); i >= 0 {
				c.Text = c.Text[i+1:] // the title line is the card's title
			}
			if (c.Over || c.Advice) && !c.Decided {
				// 团队之间交接先问你 (需求 51): the card names the team it would go to.
				dt, _, _, err := devTeam(ctx, db, teamID)
				if err != nil {
					return c, err
				}
				if dt != nil {
					c.To = dt.Name
					c.Text += "\n**要不要交给研发团队「" + dt.Name + "」？** 交过去后它按这件事配流程，到关口再找你；你不点，AgentRelay 不会自己交。"
				} else {
					c.Text += "\n这个项目还没有能接需求的研发团队（要有产品成员）。要交给研发，先回电脑建一个。"
				}
			}
			return c, nil
		}
	}
	return c, sql.ErrNoRows
}

// CheckProof is 证据 ▾ on check id's card: each reading with what the
// member wrote about where it read it, and the session that holds the
// whole turn. Local: no model is called, nothing changes.
func CheckProof(ctx context.Context, db *sql.DB, id int64) (string, string, error) {
	var teamID int64
	var team, kind, member string
	err := db.QueryRowContext(ctx, `SELECT c.team_id,t.name,c.kind,COALESCE(m.name,'') FROM team_check c JOIN ai_team t ON t.id=c.team_id
 LEFT JOIN team_member m ON m.id=c.member_id WHERE c.id=?`, id).Scan(&teamID, &team, &kind, &member)
	if errors.Is(err, sql.ErrNoRows) {
		return "长期团队", "找不到这次汇报了，可能团队已经删掉。", nil
	}
	if err != nil {
		return "", "", err
	}
	title := team + " · " + map[string]string{"daily": "每日检查", "weekly": "每周小结"}[kind] + " · 证据"
	rs, err := reportsOf(ctx, db, teamID, 0, 1<<30)
	if err != nil {
		return "", "", err
	}
	var r *Report
	for i := range rs {
		if rs[i].ID == id {
			r = &rs[i]
		}
	}
	if r == nil {
		return title, "这次检查还没做完，做完再看证据。", nil
	}
	var b strings.Builder
	if r.State != "done" {
		fmt.Fprintf(&b, "这次没有查成：%s\n", r.Error)
	}
	for _, x := range r.Readings {
		v := "读不到"
		if x.Value != nil {
			v = num(*x.Value) + x.Unit
		}
		fmt.Fprintf(&b, "**%s**：%s", x.Name, v)
		if x.Note != "" {
			b.WriteString("（" + x.Note + "）")
		}
		b.WriteString("\n")
	}
	if r.Evidence != "" {
		b.WriteString("**它怎么读的**\n" + r.Evidence + "\n")
	} else if r.State == "done" {
		b.WriteString("这次它没写每个数是从哪读的（升级前的检查也没有记）。\n")
	}
	who := "检查成员"
	if member != "" {
		who = "「" + member + "」"
	}
	b.WriteString("完整过程在" + who + "的会话里：回到电脑在团队的「成员」里点「看会话」。")
	return title, b.String(), nil
}

// devTeam is the team of the same project a long-term team hands a
// problem to: the first one without a long-term goal that has a product
// member (needs start with the product member).
func devTeam(ctx context.Context, db *sql.DB, from int64) (*Team, *Module, *Member, error) {
	ts, err := List(ctx, db)
	if err != nil {
		return nil, nil, nil, err
	}
	project := ""
	for _, t := range ts {
		if t.ID == from {
			project = t.Project
		}
	}
	for i := range ts {
		t := &ts[i]
		if t.ID == from || t.Project != project || t.Long != nil || t.IDEVisible {
			continue
		}
		for j := range t.Modules {
			for k := range t.Modules[j].Members {
				if t.Modules[j].Members[k].Role == "product" {
					return t, &t.Modules[j], &t.Modules[j].Members[k], nil
				}
			}
		}
	}
	return nil, nil, nil, nil
}

// CheckDecide carries out 交给研发 or 先不管 on check id from the phone (or
// the console); request is the event key (a repeated delivery does
// nothing again). envOf is the environment of the team the need goes to.
func CheckDecide(ctx context.Context, db *sql.DB, id int64, option, request string, envOf func(context.Context, int64) (Env, error)) (string, string, error) {
	var teamID, needTask int64
	var team, decision, kind string
	var due int64
	err := db.QueryRowContext(ctx, `SELECT c.team_id,t.name,c.decision,c.need_task,c.kind,c.due_at FROM team_check c JOIN ai_team t ON t.id=c.team_id WHERE c.id=?`, id).
		Scan(&teamID, &team, &decision, &needTask, &kind, &due)
	if errors.Is(err, sql.ErrNoRows) {
		return "长期团队", "找不到这次汇报了，可能团队已经删掉。", nil
	}
	if err != nil {
		return "", "", err
	}
	title := team + " · " + map[string]string{"daily": "每日检查", "weekly": "每周小结"}[kind]
	switch decision {
	case "dev":
		return title, "这次汇报已经交给研发了（" + Code(needTask) + "）。", nil
	case "skip":
		return title, "这次汇报你选了先不管。下次检查越线还会告诉你。", nil
	}
	now := time.Now().UnixMilli()
	switch option {
	case CheckSkip:
		if _, err := db.ExecContext(ctx, "UPDATE team_check SET decision='skip',decided_at=? WHERE id=? AND decision=''", now, id); err != nil {
			return "", "", err
		}
		return title, "好，这次先不管。下次检查越线还会告诉你。", nil
	case CheckToDev:
	default:
		return title, "这个按钮现在用不了，请回到电脑处理。", nil
	}
	dt, mod, pm, err := devTeam(ctx, db, teamID)
	if err != nil {
		return "", "", err
	}
	if dt == nil {
		return title, "这个项目里还没有能接需求的研发团队（要有产品成员）。请回到电脑「新建团队」建一个，再点「交给研发」。", nil
	}
	env, err := envOf(ctx, dt.ID)
	if err != nil {
		return title, "读不到研发团队「" + dt.Name + "」的配置，请回到电脑处理。", nil
	}
	var rep *Report
	rs, err := reportsOf(ctx, db, teamID, due, 50)
	if err != nil {
		return "", "", err
	}
	for i := range rs {
		if rs[i].ID == id {
			rep = &rs[i]
		}
	}
	if rep == nil {
		return title, "找不到这次汇报了。", nil
	}
	goal := needGoal(team, *rep, time.UnixMilli(due))
	key := "chk-" + digest([]byte(fmt.Sprintf("%d:%s", id, request)))[:40]
	task, _, err := CreateNeed(ctx, db, env, NeedIntake{TeamID: dt.ID, ModuleID: mod.ID, MemberID: pm.ID, Goal: goal, Request: key})
	var bad Invalid
	if errors.As(err, &bad) {
		return title, "没能交给研发团队「" + dt.Name + "」：" + string(bad), nil
	}
	if err != nil {
		return "", "", err
	}
	r, err := db.ExecContext(ctx, "UPDATE team_check SET decision='dev',decided_at=?,need_task=? WHERE id=? AND decision=''", now, task, id)
	if err != nil {
		return "", "", err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return title, "这次汇报已经处理过了。", nil
	}
	return title, fmt.Sprintf("已交给研发团队「%s」：%s。%s先出方案，到关口再找你。", dt.Name, Code(task), pm.Name), nil
}

// needGoal is the need a report becomes for the dev team.
func needGoal(team string, r Report, at time.Time) string {
	var b strings.Builder
	what := map[string]string{"daily": "每日检查", "weekly": "每周小结"}[r.Kind]
	fmt.Fprintf(&b, "长期团队「%s」%s的%s发现的问题，请处理。", team, at.Format("01-02 15:04"), what)
	var over []string
	for _, x := range r.Readings {
		if x.Over && x.Value != nil {
			s := fmt.Sprintf("%s %s%s（目标 %s %s%s）", x.Name, num(*x.Value), x.Unit, opWord(x.Op), num(x.Target), x.Unit)
			if x.Note != "" {
				s += "：" + x.Note
			}
			over = append(over, s)
		}
	}
	if len(over) > 0 {
		b.WriteString("\n越线：" + strings.Join(over, "；") + "。")
	}
	if r.Summary != "" {
		b.WriteString("\n结论：" + r.Summary)
	}
	if r.Advice != "" {
		b.WriteString("\n建议：" + r.Advice)
	}
	return cut(b.String(), MaxGoal-1)
}

// CheckWord is a reply quoting check id's card: 撤回 takes back the key
// result this card added (while it is unread); anything else is a key
// result to add, in the owner's words. The answer is the reply's title
// and text.
func CheckWord(ctx context.Context, db *sql.DB, id int64, text string) (string, string, error) {
	var teamID int64
	var team, kind string
	err := db.QueryRowContext(ctx, "SELECT c.team_id,t.name,c.kind FROM team_check c JOIN ai_team t ON t.id=c.team_id WHERE c.id=?", id).Scan(&teamID, &team, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return "长期团队", "找不到这次汇报了，可能团队已经删掉。", nil
	}
	if err != nil {
		return "", "", err
	}
	title := team + " · 长期目标"
	t := strings.Trim(strings.TrimSpace(text), "。.！!？?，, ")
	if t == "撤回" || t == "撤销" {
		var krID int64
		var name string
		err := db.QueryRowContext(ctx, "SELECT id,name FROM team_kr WHERE team_id=? AND added_by=? ORDER BY id DESC LIMIT 1", teamID, id).Scan(&krID, &name)
		if errors.Is(err, sql.ErrNoRows) {
			return title, "这张汇报没有加过关键结果，没有可撤回的。", nil
		}
		if err != nil {
			return "", "", err
		}
		r, err := db.ExecContext(ctx, "DELETE FROM team_kr WHERE id=? AND value IS NULL", krID)
		if err != nil {
			return "", "", err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return title, "「" + name + "」已经读过数了，不在手机上撤。要删的话，回电脑「团队设置 → 长期目标」里删。", nil
		}
		return title, "已撤回「" + name + "」，长期目标恢复原样。", nil
	}
	k, ok := ParseKR(t)
	if !ok {
		return title, "没认出要盯哪个数。可以这样说：「支付失败率超过 1% 就告诉我」或「日活低于 5000 告诉我」。也可以回电脑在「团队设置 → 长期目标」里加。", nil
	}
	var n int
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(MAX(lower(name)=lower(?)),0) FROM team_kr WHERE team_id=?", k.Name, teamID).Scan(&n, &exists); err != nil {
		return "", "", err
	}
	if exists {
		return title, "「" + k.Name + "」已经在盯了。要改目标值，回电脑「团队设置 → 长期目标」里改。", nil
	}
	if n >= MaxKRs {
		return title, "关键结果已经有 8 项了，加不了。回电脑「团队设置 → 长期目标」里删掉一项再加。", nil
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO team_kr(team_id,name,op,target,unit,pos,added_by) VALUES(?,?,?,?,?,?,?)", teamID, k.Name, k.Op, k.Target, k.Unit, n, id); err != nil {
		return "", "", err
	}
	return title, fmt.Sprintf("长期目标加了一项：%s，目标 %s %s%s。从下一次检查起读数里多一行，越线马上告诉你。\n认错了的话，长按这张汇报回复「撤回」。", k.Name, opWord(k.Op), num(k.Target), k.Unit), nil
}

var (
	krNumRE = regexp.MustCompile(`(-?\d+(?:\.\d+)?)\s*(%|‰|ms|毫秒|秒|分钟|次|个|人|笔|元|MB|GB|KB)?`)
	// krOps: the owner's words before the number, longest first, and the
	// goal they mean (超过 1% 就告诉我 → the goal is 不高于 1%).
	krOps = []struct{ word, op string }{
		{"不超过", "<="}, {"不高于", "<="}, {"不大于", "<="}, {"不低于", ">="}, {"不少于", ">="}, {"不小于", ">="},
		{"超过", "<="}, {"高于", "<="}, {"大于", "<="}, {"多于", "<="}, {"超出", "<="}, {"过了", "<="}, {"上了", "<="},
		{"低于", ">="}, {"少于", ">="}, {"小于", ">="}, {"不到", ">="}, {"跌破", ">="}, {"掉到", ">="},
		{"<=", "<="}, {">=", ">="}, {"<", "<"}, {">", ">"}, {"≤", "<="}, {"≥", ">="},
	}
	krFill = strings.NewReplacer("以后", "", "也", "", "再", "", "帮我", "", "帮忙", "", "盯一下", "", "盯着", "", "盯", "", "看一下", "", "看着", "", "看看", "", "关注", "",
		"一下", "", "把", "", "的话", "", "如果", "", "要是", "", "一旦", "", "每天", "", "就", "", "目标", "")
)

// ParseKR reads a key result from the owner's words: a name, a comparison
// word and a number, as in 「以后支付失败率超过 1% 就告诉我」. The comparison
// is the goal (超过 1% 告诉我: not above 1%).
func ParseKR(text string) (KR, bool) {
	for _, clause := range regexp.MustCompile(`[，,；;。！!\n]`).Split(text, -1) {
		for _, o := range krOps {
			i := strings.Index(clause, o.word)
			if i < 0 {
				continue
			}
			if i == 0 || strings.TrimSpace(krFill.Replace(clause[:i])) == "" {
				break // no name before it (「不超过 800ms」 is not 「不」 超过)
			}
			m := krNumRE.FindStringSubmatchIndex(clause[i+len(o.word):])
			if m == nil || strings.TrimSpace(clause[i+len(o.word):i+len(o.word)+m[0]]) != "" {
				continue
			}
			rest := clause[i+len(o.word):]
			v, err := strconv.ParseFloat(rest[m[2]:m[3]], 64)
			if err != nil {
				continue
			}
			unit := ""
			if m[4] >= 0 {
				unit = rest[m[4]:m[5]]
			}
			name := strings.TrimSpace(krFill.Replace(clause[:i]))
			if name == "" || utf8.RuneCountInString(name) > 32 {
				continue
			}
			return KR{Name: name, Op: o.op, Target: v, Unit: unit}, true
		}
	}
	return KR{}, false
}
