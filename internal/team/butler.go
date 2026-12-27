package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"agentrelay/internal/redact"
)

// 团队管家 (v26 16a): every team has a resident butler. The owner tells it
// what to do; it recommends the flow and the members (one read-only turn
// of the best model on this Mac), and the owner takes it (就这么办) or sets
// it up by hand (我来配, the old 交活 dialog). The butler never writes code,
// approves a design or merges into main; it is not one of the members
// (team_member) and is never dispatched.

// ButlerBase makes the executor request ids of a recommendation's turn.
const ButlerBase int64 = ReplayBase + 1<<32

// ButlerQABase makes the executor request ids of an answer's turn.
const ButlerQABase int64 = ButlerBase + 1<<32

// ButlerLimit is how long a recommendation may think before the console
// falls back to the words (好模型要想十几到几十秒).
const ButlerLimit = 5 * time.Minute

// Butler is the tool and model a team's butler uses. Empty Tool: the best
// on this Mac (the console resolves it).
type Butler struct {
	Team   int64  `json:"team"`
	Tool   string `json:"tool"`
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

// ButlerOf is team's own setting (zero Tool: follow the best).
func ButlerOf(ctx context.Context, q querier, teamID int64) (Butler, error) {
	b := Butler{Team: teamID}
	err := q.QueryRowContext(ctx, "SELECT tool,model,effort FROM team_butler WHERE team_id=?", teamID).Scan(&b.Tool, &b.Model, &b.Effort)
	if errors.Is(err, sql.ErrNoRows) {
		return b, nil
	}
	return b, err
}

var butlerTools = map[string]bool{"kiro": true, "codex": true, "claude": true}

// SetButler saves team's butler setting; an empty tool follows the best
// again.
func SetButler(ctx context.Context, db *sql.DB, b Butler, now time.Time) error {
	if b.Tool != "" && !butlerTools[b.Tool] {
		return Invalid("请重新选择管家用的工具。")
	}
	if b.Model != "" && !modelIDRE.MatchString(b.Model) || b.Effort != "" && !modelIDRE.MatchString(b.Effort) {
		return Invalid("模型 ID 的写法不对，请重新选择。")
	}
	if b.Tool == "" {
		b.Model, b.Effort = "", ""
	}
	var ok bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ai_team WHERE id=?)", b.Team).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return Invalid("找不到这个团队，请刷新。")
	}
	_, err := db.ExecContext(ctx, `INSERT INTO team_butler (team_id,tool,model,effort,updated_at) VALUES (?,?,?,?,?)
 ON CONFLICT(team_id) DO UPDATE SET tool=excluded.tool,model=excluded.model,effort=excluded.effort,updated_at=excluded.updated_at`,
		b.Team, b.Tool, b.Model, b.Effort, now.UnixMilli())
	return err
}

var modelIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]-]{0,127}$`)

// RecMember is one member a recommendation uses: a resident one (Member
// set) or one to hire.
type RecMember struct {
	Role string `json:"role"`
	Tool string `json:"tool"`
	Why  string `json:"why"`
	// Model and Effort (v27 17a): what this member runs this task with,
	// picked for the work (the butler itself thinks with the best);
	// ModelWhy says why in a few words. Empty: the member's own.
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	ModelWhy string `json:"model_why,omitempty"`
	Member   int64  `json:"member,omitempty"`
	Name     string `json:"name,omitempty"`
	Hire     bool   `json:"hire"`
}

// RecOption is one way to do the part of the owner's words the butler did
// not do (管家直接答 ②): what it is, what it leads to and the sentence it
// recommends for next. An empty Goal leaves it there (就这样).
type RecOption struct {
	Title  string `json:"title"`
	Tag    string `json:"tag"`
	Tone   string `json:"tone"` // ok 好撤回, warn 要先处理, gray 什么都不动
	Desc   string `json:"desc"`
	Button string `json:"button"`
	Goal   string `json:"goal"`
}

// RecPlan is what the butler recommends.
type RecPlan struct {
	Flow    string      `json:"flow"`
	Say     string      `json:"say"`
	Why     string      `json:"why"`
	Members []RecMember `json:"members"`
	Minutes int         `json:"minutes"`
	Credits float64     `json:"credits"`
	// Saving is about how much less than every member on the best model
	// this costs, in percent (0: not said).
	Saving int `json:"saving,omitempty"`
	// Answer (flow answer, 管家直接答): the butler's own answer, in
	// Markdown (a table can be copied); Ask leads its Options, the ways to
	// do what it did not do.
	Answer  string      `json:"answer,omitempty"`
	Ask     string      `json:"ask,omitempty"`
	Options []RecOption `json:"options,omitempty"`
}

// Rec is one recommendation.
type Rec struct {
	ID       int64    `json:"id"`
	Team     int64    `json:"team"`
	Request  string   `json:"request"`
	Goal     string   `json:"goal"`
	State    string   `json:"state"`
	Tool     string   `json:"tool"`
	Model    string   `json:"model"`
	Effort   string   `json:"-"`
	Plan     *RecPlan `json:"plan,omitempty"`
	Fallback bool     `json:"fallback"`
	Error    string   `json:"error,omitempty"`
	Reply    string   `json:"reply,omitempty"`
	Credits  float64  `json:"credits"`
	Chosen   string   `json:"chosen,omitempty"`
	Task     int64    `json:"task,omitempty"`
	At       int64    `json:"at"`
	Ended    int64    `json:"ended_at,omitempty"`
	Decided  int64    `json:"decided_at,omitempty"`
	// Source: console or phone (a phone one is posted when it is ready).
	Source string `json:"source"`
	Posted int64  `json:"-"`
	// From is the task it was asked about (任务详情页里补的一句; 0 from
	// the bench).
	From int64 `json:"from,omitempty"`
	// Forgotten: the owner said not to look at it again (别再参考这条).
	Forgotten bool `json:"forgotten,omitempty"`
}

// FlowRoles are the roles each need flow needs, in order.
// 管家直接答 needs no one; 调研整理 one research member.
var FlowRoles = map[string][]string{FlowAnswer: {}, NeedResearch: {"research"}, NeedFeature: {"product", "dev", "qa"}, NeedSmall: {"dev", "qa"}, NeedFix: {"dev", "qa"}, NeedSolo: {"dev"}}

var flowWhy = map[string]string{FlowAnswer: "只读，管家自己看一下就能答，不派成员", NeedResearch: "只读，交一份文档或表格给你看；不合进 main",
	NeedFeature: "要出方案和设计稿、改好几处", NeedSmall: "改一处、不用出设计稿", NeedFix: "你报了一个问题：先复现再修，补测试", NeedSolo: "一位研发从头做到尾，自测完给你看，没有单独验收"}

var roleWhy = map[string]string{"product": "出方案和设计稿", "dev": "照设计稿做，自测", "qa": "跑测试，对照设计稿验收", "research": "读资料，写结论和对比"}

// efforts are the efforts a recommendation may pick.
var efforts = map[string]bool{"minimal": true, "low": true, "medium": true, "high": true, "xhigh": true, "max": true}

const recCols = "id,team_id,request,goal,state,tool,model,effort,plan,fallback,error,reply,credits,chosen,task_id,created_at,ended_at,decided_at,source,posted_at,task_from,forgotten"

func scanRec(row interface{ Scan(...any) error }) (Rec, error) {
	var r Rec
	var plan string
	err := row.Scan(&r.ID, &r.Team, &r.Request, &r.Goal, &r.State, &r.Tool, &r.Model, &r.Effort, &plan, &r.Fallback, &r.Error, &r.Reply, &r.Credits, &r.Chosen, &r.Task, &r.At, &r.Ended, &r.Decided, &r.Source, &r.Posted, &r.From, &r.Forgotten)
	if err == nil && plan != "" {
		var p RecPlan
		if json.Unmarshal([]byte(plan), &p) == nil {
			r.Plan = &p
		}
	}
	return r, err
}

// ForgetRec sets whether the next recommendations still look at what the
// owner did with recommendation id (别再参考这条). Only a recommendation the
// owner took (照办、自己配) is ever looked at, so only those can be set.
func ForgetRec(ctx context.Context, db *sql.DB, id int64, forget bool) (Rec, error) {
	r, err := RecByID(ctx, db, id)
	if err != nil {
		return r, err
	}
	if r.State != "accepted" && r.State != "manual" {
		return r, Invalid("这条管家本来就不会参考。")
	}
	v := 0
	if forget {
		v = 1
	}
	if _, err := db.ExecContext(ctx, "UPDATE butler_rec SET forgotten=? WHERE id=?", v, id); err != nil {
		return r, err
	}
	return RecByID(ctx, db, id)
}

// ForgetPrefs makes the team's FlowPrefs start over: only the flows the
// owner changes from now on count (忘掉学到的流程偏好). The tasks stay as
// they are.
func ForgetPrefs(ctx context.Context, db *sql.DB, teamID int64) error {
	res, err := db.ExecContext(ctx, "UPDATE ai_team SET prefs_after=(SELECT COALESCE(MAX(id),0) FROM team_task WHERE team_id=?) WHERE id=?", teamID, teamID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Invalid("找不到这个团队，请刷新。")
	}
	return nil
}

// RecByID is recommendation id.
func RecByID(ctx context.Context, q querier, id int64) (Rec, error) {
	r, err := scanRec(q.QueryRowContext(ctx, "SELECT "+recCols+" FROM butler_rec WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, Invalid("找不到这次推荐，请刷新。")
	}
	return r, err
}

// RecFromPhone marks recommendation id as asked from the phone: its card
// is posted when it is ready.
func RecFromPhone(ctx context.Context, db *sql.DB, id int64) error {
	_, err := db.ExecContext(ctx, "UPDATE butler_rec SET source='phone' WHERE id=?", id)
	return err
}

// RecPosted marks recommendation id's card sent; false: it was already.
func RecPosted(ctx context.Context, db *sql.DB, id int64, now time.Time) (bool, error) {
	res, err := db.ExecContext(ctx, "UPDATE butler_rec SET posted_at=? WHERE id=? AND posted_at=0", now.UnixMilli(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// PlanFor is rec's plan with flow (the owner's change), fitted to the
// team as it is now.
func PlanFor(ctx context.Context, db *sql.DB, r Rec, flow string) (RecPlan, error) {
	t, err := teamByID(ctx, db, r.Team)
	if err != nil {
		return RecPlan{}, err
	}
	p := RecPlan{Flow: NeedSmall}
	if r.Plan != nil {
		p = *r.Plan
	}
	if flow != "" && flow != p.Flow {
		p.Flow, p.Say, p.Why, p.Minutes, p.Credits, p.Saving = flow, "", flowWhy[flow], 0, 0, 0
		p.Answer, p.Ask, p.Options = "", "", nil
	}
	fitPlan(t, &p)
	return p, nil
}

// HireFor are the members to hire for p's missing roles, as the console's
// 就这么办 hires them (the role's default name, deliverable and prompt).
func HireFor(p RecPlan) []Member {
	defaults := map[string][3]string{
		"product":  {"产品", "任务书和设计稿", "提出产品建议，整理需求与设计依据，交给我审批。"},
		"dev":      {"研发", "实现和自测报告", "依据已批准的任务书实现功能，提交变更和自测结果。"},
		"qa":       {"验收", "验收报告与复现证据", "独立核对验收标准，记录问题和复现步骤。禁止修改业务代码。"},
		"research": {"调研", "调研报告（docs/调研/）", "读代码、文档和公开资料，整理成报告：先写结论，再写对比表和依据。只读，不改项目里的文件。"},
	}
	var out []Member
	for _, m := range p.Members {
		if !m.Hire {
			continue
		}
		d := defaults[m.Role]
		a := Member{Name: d[0], Role: m.Role, Deliverable: d[1], Prompt: d[2], Tool: m.Tool, Model: m.Model, Effort: m.Effort}
		if a.Tool == "kiro" && a.Model == "" {
			a.Effort = ""
		}
		out = append(out, a)
	}
	return out
}

// RecText is a recommendation as the phone card says it.
func RecText(teamName string, r Rec, p RecPlan) string {
	var b strings.Builder
	if r.Fallback {
		b.WriteString("管家没想出来，按字挑的")
		if r.Error != "" {
			b.WriteString("（" + r.Error + "）")
		}
		b.WriteString("。\n")
	}
	if p.Flow == FlowAnswer {
		// 手机 ⑩: the summary; a table as lines, the whole on the Mac. Its
		// ways to go on are a card of their own (AnswerAsk, ⑪).
		fmt.Fprintf(&b, "%s · 只读，没改文件\n%s\n", teamName, p.Say)
		b.WriteString(answerLines(p.Answer))
		if strings.Contains(p.Answer, "|") {
			b.WriteString("\n完整的表回电脑看，能复制。")
		}
		return strings.TrimRight(b.String(), "\n")
	}
	fmt.Fprintf(&b, "%s\n**%s**：%s\n", teamName, NeedFlowNames[p.Flow], p.Why)
	steps := map[string]string{NeedResearch: "调研出报告 › 你看结论（只读，不合进 main）", NeedFeature: "产品出方案和设计稿 › 研发做 › 验收测 › 合进 main", NeedSmall: "研发做 › 验收测 › 合进 main", NeedFix: "研发复现和修 › 验收复验 › 合进 main", NeedSolo: "研发做完自测 › 你看结果 · 合进 main"}
	b.WriteString(steps[p.Flow] + "\n")
	var who, hire []string
	for _, m := range p.Members {
		model := ""
		if m.Model != "" || m.Effort != "" {
			model = "，" + strings.Trim(ModelShort(m.Model)+" · "+EffortNames[m.Effort], " ·")
		}
		if m.Hire {
			hire = append(hire, roleNames[m.Role])
			who = append(who, roleNames[m.Role]+" "+toolNames[m.Tool]+model+"（招一位）")
		} else {
			who = append(who, m.Name+" "+toolNames[m.Tool]+model)
		}
	}
	b.WriteString(strings.Join(who, " · "))
	if len(hire) == 0 {
		b.WriteString("，都在，不用招")
	}
	if p.Minutes > 0 || p.Credits > 0 {
		b.WriteString("\n预计")
		if p.Minutes > 0 {
			b.WriteString(" " + minutesText(p.Minutes))
		}
		if p.Credits > 0 {
			fmt.Fprintf(&b, "，额度约 %s", strconv.FormatFloat(float64(int(p.Credits*10+0.5))/10, 'f', -1, 64))
		}
		if p.Saving > 0 {
			fmt.Fprintf(&b, "，比都用 Opus 省约 %d%%", p.Saving)
		}
	}
	b.WriteString("\n管家自己想用最好的模型；干活的模型按活挑。")
	b.WriteString("\n要换流程，长按这张卡片回一句「按新功能做」「按小改动做」「按修问题做」或「按一个人干」。")
	return b.String()
}

var digitsRE = regexp.MustCompile(`\d+`)

// EffortNames are the efforts in the owner's words.
var EffortNames = map[string]string{"minimal": "最低", "low": "低", "medium": "中", "high": "高", "xhigh": "很高", "max": "最高"}

// ModelShort is a model's short name (Sonnet 4.5, Opus): the family and
// its version, else the ID; "默认" for none.
func ModelShort(id string) string {
	if id == "" {
		return "默认"
	}
	l := strings.ToLower(id)
	for _, k := range []string{"opus", "sonnet", "haiku"} {
		if strings.Contains(l, k) {
			name := strings.ToUpper(k[:1]) + k[1:]
			var ver []string
			for _, v := range digitsRE.FindAllString(id, -1) {
				if len(v) >= 4 {
					break
				}
				ver = append(ver, v)
			}
			if len(ver) > 0 {
				name += " " + strings.Join(ver, ".")
			}
			return name
		}
	}
	return id
}

func minutesText(m int) string {
	switch {
	case m < 60:
		return fmt.Sprintf("约 %d 分钟", m)
	case m < 1440:
		return "约 " + strconv.FormatFloat(float64(int(float64(m)/30+0.5))/2, 'f', -1, 64) + " 小时"
	}
	return "约 " + strconv.FormatFloat(float64(int(float64(m)/720+0.5))/2, 'f', -1, 64) + " 天"
}

// AskButler records a recommendation for goal, thinking, with butler b
// (already resolved: Tool set). The same request again returns the first;
// one recommendation per team thinks at a time.
func AskButler(ctx context.Context, db *sql.DB, teamID int64, goal, request string, b Butler, now time.Time) (Rec, bool, error) {
	if !requestRE.MatchString(request) {
		return Rec{}, false, Invalid("请求无效，请刷新页面后重试。")
	}
	if r, err := scanRec(db.QueryRowContext(ctx, "SELECT "+recCols+" FROM butler_rec WHERE request=?", request)); err == nil {
		return r, true, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Rec{}, false, err
	}
	goal = strings.TrimSpace(strings.ReplaceAll(goal, "\r\n", "\n"))
	if goal == "" || utf8.RuneCountInString(goal) > MaxGoal {
		return Rec{}, false, Invalid(fmt.Sprintf("请写一句要团队做什么，最多 %d 个字。", MaxGoal))
	}
	if !printable(strings.NewReplacer("\n", " ", "\t", " ").Replace(goal)) {
		return Rec{}, false, Invalid("这句话里有看不见的控制字符，请删掉后再试。")
	}
	if !butlerTools[b.Tool] {
		return Rec{}, false, Invalid("这台 Mac 上还没有连好的 AI 工具，管家没法想。先去「连接」里接上 Kiro、Claude Code 或 Codex。")
	}
	var ok bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ai_team WHERE id=?)", teamID).Scan(&ok); err != nil {
		return Rec{}, false, err
	}
	if !ok {
		return Rec{}, false, Invalid("找不到这个团队，请刷新。")
	}
	var thinking bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM butler_rec WHERE team_id=? AND state='thinking')", teamID).Scan(&thinking); err != nil {
		return Rec{}, false, err
	}
	if thinking {
		return Rec{}, false, Invalid("管家还在想上一件事，等它想完，或者先点「我来配」。")
	}
	res, err := db.ExecContext(ctx, `INSERT INTO butler_rec (team_id,request,goal,state,tool,model,effort,created_at) VALUES (?,?,?,'thinking',?,?,?,?)`,
		teamID, request, goal, b.Tool, b.Model, b.Effort, now.UnixMilli())
	if err != nil {
		return Rec{}, false, err
	}
	id, _ := res.LastInsertId()
	r, err := RecByID(ctx, db, id)
	return r, false, err
}

// teamByID is team id with its members.
func teamByID(ctx context.Context, db *sql.DB, id int64) (*Team, error) {
	ts, err := List(ctx, db)
	if err != nil {
		return nil, err
	}
	for i := range ts {
		if ts[i].ID == id {
			return &ts[i], nil
		}
	}
	return nil, Invalid("找不到这个团队，请刷新。")
}

func teamMembers(t *Team) []Member {
	var out []Member
	for _, m := range t.Modules {
		out = append(out, m.Members...)
	}
	return out
}

// GuessFlow picks a flow from the words alone, as the console's 交活
// does: a problem is fix; something new or long is feature; the rest is
// small. Never solo.
func GuessFlow(goal string) string {
	t := strings.TrimSpace(goal)
	if regexp.MustCompile(`修|闪退|崩溃|报错|出错|不对|不能用|打不开|失败|(?i:bug)|错误`).MatchString(t) {
		return NeedFix
	}
	if regexp.MustCompile(`加一个|新做|新增|新建|做一个|页面|功能|模块`).MatchString(t) || utf8.RuneCountInString(t) > 40 {
		return NeedFeature
	}
	return NeedSmall
}

// fallbackPlan is the plan from the words when the butler had none.
func fallbackPlan(t *Team, goal string) RecPlan {
	f := GuessFlow(goal)
	if p := t.FlowPrefs[f]; p != "" {
		f = p
	}
	p := RecPlan{Flow: f, Say: "管家没想出来，先按字挑了「" + NeedFlowNames[f] + "」。", Why: flowWhy[f]}
	fitPlan(t, &p)
	return p
}

// fitPlan makes p fit the team: a known flow, each of its roles once (a
// resident member where the team has one, else one to hire), each with a
// sane model and effort, short texts and sane numbers. An answer keeps
// its Markdown (newlines, tables).
func fitPlan(t *Team, p *RecPlan) {
	if FlowRoles[p.Flow] == nil || p.Flow == FlowAnswer && strings.TrimSpace(p.Answer) == "" {
		p.Flow = NeedSmall
	}
	p.Say = clipRunes(oneLine(redact.Screen(p.Say)), 160)
	p.Why = clipRunes(oneLine(redact.Screen(p.Why)), 240)
	if p.Say == "" {
		p.Say = "这件事我建议按「" + NeedFlowNames[p.Flow] + "」走。"
	}
	if p.Why == "" {
		p.Why = flowWhy[p.Flow]
	}
	if p.Flow == FlowAnswer {
		p.Answer = clipRunes(strings.TrimSpace(strings.ReplaceAll(redact.Screen(p.Answer), "\r\n", "\n")), 6000)
		p.Ask = clipRunes(oneLine(redact.Screen(p.Ask)), 160)
		var opts []RecOption
		for _, o := range p.Options {
			o.Title = clipRunes(oneLine(redact.Screen(o.Title)), 30)
			if o.Title == "" || len(opts) >= 3 {
				continue
			}
			o.Tag = clipRunes(oneLine(redact.Screen(o.Tag)), 14)
			o.Desc = clipRunes(oneLine(redact.Screen(o.Desc)), 140)
			o.Goal = clipRunes(oneLine(redact.Screen(o.Goal)), MaxGoal)
			o.Button = clipRunes(oneLine(redact.Screen(o.Button)), 12)
			if o.Tone != "ok" && o.Tone != "warn" {
				o.Tone = "gray"
			}
			if o.Button == "" {
				o.Button = map[bool]string{true: "按这个做", false: "就这样"}[o.Goal != ""]
			}
			opts = append(opts, o)
		}
		p.Options = opts
	} else {
		p.Answer, p.Ask, p.Options = "", "", nil
	}
	given := map[string]RecMember{}
	for _, m := range p.Members {
		if _, seen := given[m.Role]; !seen {
			given[m.Role] = m
		}
	}
	ms := teamMembers(t)
	tool := "kiro"
	if len(ms) > 0 {
		tool = ms[0].Tool
	}
	out := []RecMember{}
	for _, role := range FlowRoles[p.Flow] {
		g := given[role]
		m := RecMember{Role: role, Why: clipRunes(oneLine(redact.Screen(g.Why)), 40), ModelWhy: clipRunes(oneLine(redact.Screen(g.ModelWhy)), 30)}
		if m.Why == "" {
			m.Why = roleWhy[role]
		}
		if modelIDRE.MatchString(g.Model) {
			m.Model = g.Model
		}
		if efforts[g.Effort] {
			m.Effort = g.Effort
		}
		var have *Member
		for i := range ms {
			if ms[i].Role == role {
				have = &ms[i]
				break
			}
		}
		if have != nil {
			m.Member, m.Name, m.Tool = have.ID, have.Name, have.Tool
			if g.Tool != "" && g.Tool != have.Tool {
				m.Model = "" // picked for another tool
			}
		} else {
			m.Hire, m.Tool = true, g.Tool
			if !butlerTools[m.Tool] {
				m.Tool, m.Model = tool, ""
			}
		}
		if m.Tool == "kiro" && m.Model == "" {
			m.Effort = ""
		}
		if m.Model == "" && m.Effort == "" {
			m.ModelWhy = ""
		}
		out = append(out, m)
	}
	p.Members = out
	if p.Minutes < 0 {
		p.Minutes = 0
	}
	if p.Minutes > 14*24*60 {
		p.Minutes = 14 * 24 * 60
	}
	if p.Credits < 0 || p.Credits != p.Credits {
		p.Credits = 0
	}
	if p.Credits > 1e7 {
		p.Credits = 1e7
	}
	if p.Saving < 0 || p.Saving > 95 {
		p.Saving = 0
	}
}

// ParsePlan reads the butler's answer: the last JSON block (or object) in
// reply. ok is false when there is none usable.
func ParsePlan(reply string) (RecPlan, bool) {
	var p RecPlan
	body := ""
	if i := strings.LastIndex(reply, "```json"); i >= 0 {
		rest := reply[i+len("```json"):]
		if j := strings.Index(rest, "```"); j >= 0 {
			body = rest[:j]
		}
	}
	if body == "" {
		i, j := strings.Index(reply, "{"), strings.LastIndex(reply, "}")
		if i < 0 || j <= i {
			return p, false
		}
		body = reply[i : j+1]
	}
	var raw struct {
		Flow    string          `json:"flow"`
		Say     string          `json:"say"`
		Why     string          `json:"why"`
		Members []RecMember     `json:"members"`
		Minutes json.RawMessage `json:"minutes"`
		Credits json.RawMessage `json:"credits"`
		Saving  json.RawMessage `json:"saving"`
		Answer  string          `json:"answer"`
		Ask     string          `json:"ask"`
		Options []RecOption     `json:"options"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(body)), &raw) != nil {
		return p, false
	}
	raw.Flow = strings.ToLower(strings.TrimSpace(raw.Flow))
	if FlowRoles[raw.Flow] == nil || raw.Flow == FlowAnswer && strings.TrimSpace(raw.Answer) == "" {
		return p, false
	}
	p = RecPlan{Flow: raw.Flow, Say: raw.Say, Why: raw.Why, Answer: raw.Answer, Ask: raw.Ask, Options: raw.Options}
	for _, m := range raw.Members {
		m.Role = strings.ToLower(strings.TrimSpace(m.Role))
		m.Tool = strings.ToLower(strings.TrimSpace(m.Tool))
		if taskRoles[m.Role] {
			p.Members = append(p.Members, RecMember{Role: m.Role, Tool: m.Tool, Why: m.Why, Model: strings.TrimSpace(m.Model),
				Effort: strings.ToLower(strings.TrimSpace(m.Effort)), ModelWhy: m.ModelWhy})
		}
	}
	var f float64
	if json.Unmarshal(raw.Minutes, &f) == nil {
		p.Minutes = int(f + 0.5)
	}
	if json.Unmarshal(raw.Credits, &f) == nil {
		p.Credits = f
	}
	if json.Unmarshal(raw.Saving, &f) == nil {
		p.Saving = int(f + 0.5)
	}
	return p, true
}

// knownModels drops the models p picked that this Mac does not have: a
// model not in its tool's list (when the list is known) goes, and Kiro's
// effort with it. Claude Code always takes its aliases.
func knownModels(p *RecPlan, models map[string][]string) {
	for i := range p.Members {
		m := &p.Members[i]
		list := models[m.Tool]
		if m.Model == "" || len(list) == 0 {
			continue
		}
		ok := m.Tool == "claude" && (m.Model == "opus" || m.Model == "sonnet" || m.Model == "haiku")
		for _, x := range list {
			ok = ok || x == m.Model
		}
		if !ok {
			m.Model = ""
			if m.Tool == "kiro" {
				m.Effort = ""
			}
		}
	}
}

// PlanModels are the models and efforts p picked, by role, for the task
// (NeedIntake.Models).
func PlanModels(p RecPlan) map[string]RoleModel {
	out := map[string]RoleModel{}
	for _, m := range p.Members {
		if m.Model != "" || m.Effort != "" {
			out[m.Role] = RoleModel{Model: m.Model, Effort: m.Effort}
		}
	}
	return out
}

// MaxReply is how much of the butler's answer is kept (看会话).
const MaxReply = 16 << 10

// EndRec records the end of recommendation id's turn: the plan the butler
// gave, fitted to the team, or the one from the words.
func EndRec(ctx context.Context, db *sql.DB, id int64, e Ended, sid string, now time.Time) (Rec, error) {
	return EndRecWith(ctx, db, id, e, sid, now, nil)
}

// EndRecWith is EndRec with the models this Mac has, by tool: a picked
// model that is not there is dropped.
func EndRecWith(ctx context.Context, db *sql.DB, id int64, e Ended, sid string, now time.Time, models map[string][]string) (Rec, error) {
	r, err := RecByID(ctx, db, id)
	if err != nil || r.Ended != 0 {
		return r, err
	}
	// Decided while it thought (我来配, 先不办): the answer and the credits
	// are still recorded (看会话, 这周花了多少); the decision stays.
	t, err := teamByID(ctx, db, r.Team)
	if err != nil {
		return r, err
	}
	p, ok := RecPlan{}, false
	if e.OK {
		p, ok = ParsePlan(e.Reply)
	}
	problem := e.Error
	if e.OK && !ok {
		problem = "管家的回答里没有能读懂的推荐"
	}
	if ok {
		fitPlan(t, &p)
		knownModels(&p, models)
	} else {
		p = fallbackPlan(t, r.Goal)
	}
	b, _ := json.Marshal(p)
	reply := cut(redact.Screen(e.Reply), MaxReply)
	if _, err := db.ExecContext(ctx, `UPDATE butler_rec SET state=CASE state WHEN 'thinking' THEN 'ready' ELSE state END,plan=?,fallback=?,error=?,reply=?,session_id=?,credits=?,ended_at=? WHERE id=? AND ended_at=0`,
		string(b), !ok, clipRunes(problem, 200), reply, sid, e.Credits, now.UnixMilli(), id); err != nil {
		return r, err
	}
	return RecByID(ctx, db, id)
}

// RecSession records the session of recommendation id's turn.
func RecSession(ctx context.Context, db *sql.DB, id int64, sid string) error {
	_, err := db.ExecContext(ctx, "UPDATE butler_rec SET session_id=? WHERE id=?", sid, id)
	return err
}

// StaleRecs falls back to the words for team's recommendations thinking
// longer than ButlerLimit and a minute (the process that ran them is gone).
func StaleRecs(ctx context.Context, db *sql.DB, teamID int64, now time.Time) error {
	rows, err := db.QueryContext(ctx, "SELECT id FROM butler_rec WHERE team_id=? AND state='thinking' AND created_at<?", teamID, now.Add(-ButlerLimit-time.Minute).UnixMilli())
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if _, err := EndRec(ctx, db, id, Ended{Error: "管家想得太久，没有想完"}, "", now); err != nil {
			return err
		}
	}
	return rows.Err()
}

// DecideRec records what the owner did with recommendation id: accepted
// (就这么办, task is what was sent and flow its flow), manual (我来配) or
// dropped (先不办). A manual one may still record the task sent from the
// dialog afterwards.
func DecideRec(ctx context.Context, db *sql.DB, id int64, state, flow string, task int64, now time.Time) (Rec, error) {
	r, err := RecByID(ctx, db, id)
	if err != nil {
		return r, err
	}
	if state != "accepted" && state != "manual" && state != "dropped" || flow != "" && FlowRoles[flow] == nil || task < 0 {
		return r, Invalid("请求无效，请刷新页面后重试。")
	}
	switch {
	case r.State == "manual" && state == "manual" && r.Task == 0 && (task > 0 || flow != ""):
		// the dialog sent it
	case r.State == state:
		return r, nil // again: nothing new
	case r.State != "ready" && r.State != "thinking":
		return r, Invalid("这次推荐已经处理过了。")
	}
	if task > 0 {
		var ok bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM team_task WHERE id=? AND team_id=?)", task, r.Team).Scan(&ok); err != nil {
			return r, err
		}
		if !ok {
			return r, Invalid("找不到交出去的这件活，请刷新。")
		}
	}
	if _, err := db.ExecContext(ctx, "UPDATE butler_rec SET state=?,chosen=?,task_id=?,decided_at=? WHERE id=?", state, flow, task, now.UnixMilli(), id); err != nil {
		return r, err
	}
	return RecByID(ctx, db, id)
}

// ButlerWeek is the butler's numbers over the last seven days.
type ButlerWeek struct {
	Recs     int     `json:"recs"`
	Decided  int     `json:"decided"`
	Accepted int     `json:"accepted"`
	Credits  float64 `json:"credits"`
}

// Week is team's butler numbers since since.
func Week(ctx context.Context, q querier, teamID int64, since time.Time) (ButlerWeek, error) {
	var w ButlerWeek
	err := q.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(state IN ('accepted','manual','dropped')),0),COALESCE(SUM(state='accepted' AND (chosen='' OR chosen=CASE WHEN json_valid(plan) THEN json_extract(plan,'$.flow') END)),0),COALESCE(SUM(credits),0)
 FROM butler_rec WHERE team_id=? AND created_at>=?`, teamID, since.UnixMilli()).Scan(&w.Recs, &w.Decided, &w.Accepted, &w.Credits)
	return w, err
}

// Recs are team's latest recommendations, newest first; each plan's
// members say again who is resident now (a member may have been hired
// or let go since).
func Recs(ctx context.Context, db *sql.DB, teamID int64, n int) ([]Rec, error) {
	t, err := teamByID(ctx, db, teamID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT "+recCols+" FROM butler_rec WHERE team_id=? ORDER BY id DESC LIMIT ?", teamID, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rec{}
	for rows.Next() {
		r, err := scanRec(rows)
		if err != nil {
			return nil, err
		}
		if r.Plan != nil && r.State == "ready" {
			fitPlan(t, r.Plan)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecTurn is what the runner needs for recommendation id's turn.
type RecTurn struct {
	Rec     Rec
	Project string
	Team    string
	Prompt  string
}

// PrepareRec is recommendation id's turn, nil when it is no longer
// thinking. models are the models this Mac has, by tool (the material
// for picking each member's).
func PrepareRec(ctx context.Context, db *sql.DB, id int64, now time.Time, models map[string][]string) (*RecTurn, error) {
	r, err := RecByID(ctx, db, id)
	if err != nil || r.State != "thinking" {
		return nil, err
	}
	t, err := teamByID(ctx, db, r.Team)
	if err != nil {
		return nil, err
	}
	p, err := butlerPrompt(ctx, db, t, r, now, models)
	if err != nil {
		return nil, err
	}
	if r.From > 0 {
		p += TaskContext(ctx, db, r.From)
	}
	return &RecTurn{Rec: r, Project: t.Project, Team: t.Name, Prompt: p}, nil
}

var roleNames = map[string]string{"product": "产品", "dev": "研发", "qa": "验收", "research": "调研", "custom": "其他"}
var toolNames = map[string]string{"kiro": "Kiro", "codex": "Codex", "claude": "Claude Code"}

// butlerPrompt is the material of a recommendation: the project, the
// members and what each did lately, the last tasks with their time and
// credits, the flows the owner changed to and the last recommendations.
func butlerPrompt(ctx context.Context, db *sql.DB, t *Team, r Rec, now time.Time, models map[string][]string) (string, error) {
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f, a...) }
	w("你是 AgentRelay 里团队「%s」的管家，常驻在这个团队。用户刚跟你说了一件要团队做的事。你的活：先认清这件事要交出来的是什么，再推荐按哪种流程走、用哪几位成员和模型，并说清为什么；只读就能答的，你自己直接答。\n", t.Name)
	w("这一轮只能读，不能改项目里的任何文件，不要跑会写东西的命令。可以读项目里的代码和文档，判断这件事要改哪、改多大。不要替成员干活。\n\n")
	w("## 用户要做的事\n%s\n\n", r.Goal)
	w("## 项目\n目录：%s\n", t.Project)
	if rules, err := RulesOf(ctx, db, t.ID); err == nil {
		n := 0
		for _, x := range rules {
			if n >= 24 {
				break
			}
			w("- %s\n", clipRunes(oneLine(x.Text), 160))
			n++
		}
	}
	w("\n## 先认清要交出来的是什么\n")
	w("- 一句话里常有几件事，先拆开：只要知道答案的（梳理、看看、查一下、有哪些、是干嘛的、为什么）和要动东西的（挪文件、汇总、改代码、删除）。\n")
	w("- 只读、你这一轮读完就能答的：flow 写 answer，把答案直接写进 answer，不派成员。能列成表的写成 Markdown 表格。\n")
	w("- 要动东西的那部分你不要做：在 options 里给 2 到 3 种做法，每种写清楚后果（好撤回、要先处理什么），最后一种可以是「先不做」；用户选了，再按那种做法推荐谁来做。\n")
	w("- 只读但要花工夫的（调研、对比、整理一大片资料，写一份报告）：flow 写 research，交给调研成员。\n")
	w("- 要改代码、改文件的，才用 feature、small、fix、solo。不要把只读的活派给研发。\n")
	w("\n## 流程（只能选这六种）\n")
	w("- answer 管家直接答：你这一轮读到的就够答，直接答，不派成员。members 写空数组。\n")
	w("- research 调研整理：一位调研成员只读，读代码、文档和资料，交一份报告（存进 docs/调研/）给用户看结论；不改文件，不测试，也不合进 main。要 research。\n")
	w("- feature 新功能：产品出方案和设计稿（用户看）→ 研发做 → 验收测 → 合进 main。要 product、dev、qa。\n")
	w("- small 小改动：研发做 → 验收测 → 合进 main。不出设计稿。要 dev、qa。\n")
	w("- fix 修问题：研发复现和修、补回归测试 → 验收复验 → 合进 main。要 dev、qa。\n")
	w("- solo 一个人干：一位研发从头做到尾，自测完给用户看，没有单独验收。要 dev。\n")
	w("提效优先：小活不要走重流程；只有要定交互、要画界面、改好几处的才走新功能。\n")
	g := t.Gates
	w("这个团队的关口：设计稿%s，合进 main 前%s。\n\n", map[bool]string{true: "等用户看", false: "不等用户"}[g.Design], map[bool]string{true: "问用户", false: "不问用户"}[g.Release])
	w("## 现在的成员（常驻，优先用他们）\n")
	ms := teamMembers(t)
	if len(ms) == 0 {
		w("还没有成员。这件事要用的角色都要招，招来的人常驻。\n")
	}
	for _, m := range ms {
		model := m.Model
		if model == "" {
			model = "工具默认模型"
		}
		w("- %s（%s，%s，%s）：%s\n", m.Name, roleNames[m.Role], toolNames[m.Tool], model, clipRunes(oneLine(m.Deliverable), 60))
	}
	w("缺哪个角色就推荐招一位，并选工具：kiro、codex 或 claude。\n\n")
	w("## 模型怎么挑\n你自己用最好的模型想事；干活的成员按活挑模型和思考强度，不要都用最好的：\n")
	w("- 读资料、写文字、改一处的小活：中等的模型（例如 Sonnet），强度 low 或 medium 就够。\n")
	w("- 改好几处、要出设计、难查的问题：好一些的模型，或者强度 high。\n")
	w("- 只有特别难的才用最好的（Opus），强度 xhigh 或 max。\n")
	w("这台 Mac 上能用的模型（model 只能从下面挑，写 ID；不写就用成员自己的设置）：\n")
	for _, tool := range []string{"kiro", "claude", "codex"} {
		list := models[tool]
		if tool == "claude" && len(list) == 0 {
			list = []string{"opus", "sonnet", "haiku"}
		}
		if len(list) == 0 {
			w("- %s：不知道有哪些，不写 model，只写 effort\n", tool)
			continue
		}
		if len(list) > 24 {
			list = list[:24]
		}
		w("- %s：%s\n", tool, strings.Join(list, "、"))
	}
	w("effort 只能写 low、medium、high、xhigh、max；kiro 要写了 model 才能写 effort。\n\n")
	rows, err := db.QueryContext(ctx, `SELECT t.id,t.title,t.need_flow,t.state,t.created_at,
 COALESCE((SELECT SUM(r.credits) FROM team_run r WHERE r.task_id=t.id),0),
 COALESCE((SELECT SUM(CASE WHEN r.started_at>0 AND r.ended_at>r.started_at THEN r.ended_at-r.started_at ELSE 0 END) FROM team_run r WHERE r.task_id=t.id),0),
 COALESCE((SELECT GROUP_CONCAT(DISTINCT s.member_id) FROM team_step s WHERE s.task_id=t.id),'')
 FROM team_task t WHERE t.team_id=? AND t.source_kind='need' ORDER BY t.id DESC LIMIT 8`, t.ID)
	if err != nil {
		return "", err
	}
	names := map[string]string{}
	for _, m := range ms {
		names[fmt.Sprint(m.ID)] = m.Name
	}
	var lines []string
	for rows.Next() {
		var id, at, millis int64
		var title, flow, state, who string
		var credits float64
		if err := rows.Scan(&id, &title, &flow, &state, &at, &credits, &millis, &who); err != nil {
			rows.Close()
			return "", err
		}
		var by []string
		for _, x := range strings.Split(who, ",") {
			if n := names[x]; n != "" {
				by = append(by, n)
			}
		}
		lines = append(lines, fmt.Sprintf("- %s %s：%s，%s，AI 干活 %d 分钟，花了 %.1f 额度%s", Code(id), clipRunes(title, 30), NeedFlowNames[flow],
			map[string]string{"closed": "做完了", "cancelled": "取消了"}[state]+map[bool]string{true: "还在做", false: ""}[state != "closed" && state != "cancelled"],
			millis/60000, credits, map[bool]string{true: "，" + strings.Join(by, "、") + "做的", false: ""}[len(by) > 0]))
	}
	rows.Close()
	if len(lines) > 0 {
		w("## 最近几件活（估时间和额度时参考）\n%s\n\n", strings.Join(lines, "\n"))
	}
	if len(t.FlowPrefs) > 0 {
		w("## 用户换过的流程\n")
		for from, to := range t.FlowPrefs {
			w("- 按字像「%s」的活，用户上两次都换成了「%s」。\n", NeedFlowNames[from], NeedFlowNames[to])
		}
		w("\n")
	}
	if rs, err := db.QueryContext(ctx, "SELECT goal,plan,state,chosen FROM butler_rec WHERE team_id=? AND id<>? AND state IN ('accepted','manual') AND forgotten=0 ORDER BY id DESC LIMIT 5", t.ID, r.ID); err == nil {
		var past []string
		for rs.Next() {
			var goal, plan, state, chosen string
			if rs.Scan(&goal, &plan, &state, &chosen) != nil {
				continue
			}
			var p RecPlan
			_ = json.Unmarshal([]byte(plan), &p)
			if chosen == "" {
				chosen = p.Flow
			}
			mine := "用户照办了"
			if state == "manual" {
				mine = "用户自己配，最后走了「" + NeedFlowNames[chosen] + "」"
			}
			past = append(past, fmt.Sprintf("- 「%s」：你推荐「%s」，%s", clipRunes(oneLine(goal), 40), NeedFlowNames[p.Flow], mine))
		}
		rs.Close()
		if len(past) > 0 {
			w("## 你最近的推荐\n%s\n\n", strings.Join(past, "\n"))
		}
	}
	w("## 回答格式\n先用一两句话想清楚，最后只给一个 JSON 代码块（```json 开头），字段都用中文写。派成员的：\n")
	w("```json\n{\"flow\": \"small\", \"say\": \"这件事我建议按「小改动」走，用现在的研发和验收。\", \"why\": \"为什么这么走：改哪、要不要设计稿、验收看什么，两三句\", ")
	w("\"members\": [{\"role\": \"dev\", \"tool\": \"kiro\", \"model\": \"模型 ID\", \"effort\": \"low\", \"why\": \"这件事里它做什么，十几个字\", \"model_why\": \"只改一处，用不着 Opus\"}, {\"role\": \"qa\", \"tool\": \"codex\", \"effort\": \"medium\", \"why\": \"…\", \"model_why\": \"照清单测，中等就行\"}], \"minutes\": 60, \"credits\": 3, \"saving\": 60}\n```\n")
	w("你直接答的：\n")
	w("```json\n{\"flow\": \"answer\", \"say\": \"这句话里有两件事，我分开办：梳理只读，我刚才看过了，直接答你；汇总要挪文件，等你看完再定。\", \"answer\": \"| 目录 | 是什么 | 怎么办 |\\n|---|---|---|\\n| … | … | … |\", ")
	w("\"ask\": \"第二步：汇总怎么做？选一个，我再推荐谁来做。\", \"options\": [{\"title\": \"A · 只挪产物\", \"tag\": \"好撤回\", \"tone\": \"ok\", \"desc\": \"做什么、动哪些，一两句\", \"button\": \"按 A 做\", \"goal\": \"选了以后交给团队的一句话，要能单独看懂\"}, ")
	w("{\"title\": \"先不汇总\", \"tag\": \"什么都不动\", \"tone\": \"gray\", \"desc\": \"…\", \"button\": \"就这样\", \"goal\": \"\"}], \"members\": [], \"minutes\": 0, \"credits\": 0}\n```\n")
	w("flow 只能是 answer、research、feature、small、fix、solo；members 按这种流程要的角色各写一位，role 只能是 product、dev、qa、research；每位都写 model（可以不写）、effort 和 model_why。")
	w("minutes 是预计用多少分钟做完，credits 是预计花多少额度（参考最近几件活），saving 是比所有成员都用 Opus 最高强度大约省多少（百分数，整数，估不出写 0）。")
	w("answer 只在 flow 是 answer 时写；tone 只能是 ok（好撤回）、warn（要先处理）、gray（什么都不动）；goal 为空就是什么都不做。\n")
	_ = now
	return b.String(), nil
}
