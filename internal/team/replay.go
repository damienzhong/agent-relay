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
)

// 自我进化第二段：回放评测 (v7 第 9 步, 需求 87、88、91, 13i-replay): before
// the owner is asked to upgrade, the next generation replays the gates of
// past needs (the exams). A gate is a design or product version the owner
// decided on (approved, or asked to change, and what he said). Each
// generation shows the gate as it would hand it to the owner now (the
// version as the page shows it, and what AgentRelay checks on this Mac
// before handing it over) and the package the member was given; the
// current generation does it in process, the next one in `agentrelay
// replay` on a copy of the database. Gates both generations show the same
// are 持平 without AI; the others go to the evolution team's QA member in
// one read-only turn of a new session, who judges each against what the
// owner said back then: 进步, 持平 or 退步.

// ReplayBase makes the executor request ids of a replay's judging turn.
const ReplayBase int64 = EvoBase + 1<<32

// ReplayV is the version of the files between generations.
const ReplayV = 1

// MaxGates is how many gates a replay takes at most (the newest).
const MaxGates = 20

// Gate is one of the owner's decisions on a version, to replay.
type Gate struct {
	Task  int64  `json:"task"`
	Step  int64  `json:"step"`
	Code  string `json:"code"`
	Title string `json:"title"`
	// Kind: design (a design or plan version) or product (a product
	// version); Round is its version number.
	Kind  string `json:"kind"`
	Round int    `json:"round"`
	// Decision: approve, revise, redesign or answer; Said is the owner's
	// words ("" when he approved it as it was).
	Decision string `json:"decision"`
	Said     string `json:"said,omitempty"`
	At       int64  `json:"at"`
}

// Name is the gate as the owner knows it: 成品第 1 版.
func (g Gate) Name() string {
	if g.Kind == "product" {
		return fmt.Sprintf("成品第 %d 版", g.Round)
	}
	return fmt.Sprintf("设计第 %d 版", g.Round)
}

// Then is what the owner did at the gate, in words.
func (g Gate) Then() string {
	switch g.Decision {
	case "approve":
		if g.Kind == "product" {
			return "你直接通过了"
		}
		return "你直接批准了"
	case "answer":
		return "你回答了问题：" + g.Said
	case "redesign":
		return "你要求重新设计：" + g.Said
	}
	return "你提了修改：" + g.Said
}

// ReplayGates are the newest gates of the exams, at most max.
func ReplayGates(ctx context.Context, db *sql.DB, max int) ([]Gate, error) {
	rows, err := db.QueryContext(ctx, `SELECT d.task_id,d.step_id,s.kind,s.round,d.kind,d.text,d.answers,d.at,t.title
 FROM team_decision d JOIN team_step s ON s.id=d.step_id JOIN team_task t ON t.id=d.task_id JOIN team_exam e ON e.task_id=d.task_id
 WHERE d.channel<>'auto' AND s.kind IN ('design','develop') AND d.kind IN ('approve','revise','redesign','answer')
 ORDER BY d.at DESC, d.id DESC LIMIT ?`, max)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Gate{}
	for rows.Next() {
		var g Gate
		var answers string
		if err := rows.Scan(&g.Task, &g.Step, &g.Kind, &g.Round, &g.Decision, &g.Said, &answers, &g.At, &g.Title); err != nil {
			return nil, err
		}
		g.Code = Code(g.Task)
		if g.Kind == StepDevelop {
			g.Kind = "product"
		}
		if g.Decision == "answer" && g.Said == "" {
			var as []Answer
			_ = json.Unmarshal([]byte(answers), &as)
			var said []string
			for _, a := range as {
				said = append(said, a.Q+"："+a.A)
			}
			g.Said = strings.Join(said, "；")
		}
		g.Said = cut(strings.TrimSpace(g.Said), 2000)
		out = append(out, g)
	}
	return out, rows.Err()
}

// GateRef names a gate between generations.
type GateRef struct {
	Task int64 `json:"task"`
	Step int64 `json:"step"`
}

// GateView is a gate as one generation hands it to the owner.
type GateView struct {
	Task int64 `json:"task"`
	Step int64 `json:"step"`
	// Text is the version as the owner is shown it, with what AgentRelay
	// checked on this Mac before handing it over.
	Text string `json:"text"`
	// Package is what the member was given for the step.
	Package string `json:"package"`
	// Skip says why the gate cannot be replayed ("" when it can).
	Skip string `json:"skip,omitempty"`
}

// ReplayIn is the file the current generation hands the next one.
type ReplayIn struct {
	V     int       `json:"v"`
	Gates []GateRef `json:"gates"`
}

// ReplayOut is the file the next generation writes back.
type ReplayOut struct {
	V       int        `json:"v"`
	Version string     `json:"version"`
	Gates   []GateView `json:"gates"`
}

// ViewGates shows each gate as this generation hands it over, reading db
// (a copy of the database) and the handoff folders; it writes nothing. A
// gate it cannot show says why (Skip).
func ViewGates(ctx context.Context, db *sql.DB, refs []GateRef) []GateView {
	out := make([]GateView, 0, len(refs))
	for _, r := range refs {
		v := GateView{Task: r.Task, Step: r.Step}
		func() {
			defer func() {
				if p := recover(); p != nil {
					v.Text, v.Package, v.Skip = "", "", fmt.Sprintf("这一代读这一关时出错了（%v）", p)
				}
			}()
			if err := viewGate(ctx, db, &v); err != nil {
				v.Skip = "读不出这一关：" + err.Error()
			}
		}()
		out = append(out, v)
	}
	return out
}

func viewGate(ctx context.Context, db *sql.DB, v *GateView) error {
	w, err := load(ctx, db, v.Task)
	if err != nil {
		return err
	}
	var handoff, project string
	if err := db.QueryRowContext(ctx, "SELECT handoff,project FROM ai_team WHERE id=?", w.TeamID).Scan(&handoff, &project); errors.Is(err, sql.ErrNoRows) {
		v.Skip = "团队已经删掉了"
		return nil
	} else if err != nil {
		return err
	}
	s, err := stepByID(ctx, db, w.ID, v.Step)
	if err != nil {
		return err
	}
	var snap, path, sum string
	var attempt int64
	if err := db.QueryRowContext(ctx, "SELECT member FROM team_step WHERE id=?", s.ID).Scan(&snap); err != nil {
		return err
	}
	_ = json.Unmarshal([]byte(snap), &s.Member)
	err = db.QueryRowContext(ctx, "SELECT COALESCE(attempt_id,0),path,sha256 FROM team_artifact WHERE id=(SELECT MAX(id) FROM team_artifact WHERE step_id=? AND kind='report' AND late=0)", s.ID).Scan(&attempt, &path, &sum)
	if errors.Is(err, sql.ErrNoRows) {
		v.Skip = "这一版没有交付报告"
		return nil
	}
	if err != nil {
		return err
	}
	s.Attempt = &Attempt{ID: attempt}
	if err := db.QueryRowContext(ctx, "SELECT n,mode,state FROM team_attempt WHERE id=?", attempt).Scan(&s.Attempt.N, &s.Attempt.Mode, &s.Attempt.State); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, b, now, rerr := ReadFile(handoff, path)
	switch {
	case rerr != nil:
		v.Skip = "当时交的报告找不到了（" + path + "）"
		return nil
	case now != sum:
		v.Skip = "当时交的报告后来被改过了（" + path + "）"
		return nil
	}
	sw := stepWork(w, s)
	var b2 strings.Builder
	switch s.Kind {
	case StepDesign:
		ds, err := designsOf(ctx, db, w, handoff)
		if err != nil {
			return err
		}
		for _, d := range ds {
			if d.Step == s.ID {
				b2.WriteString(designText(d))
			}
		}
	case StepDevelop:
		ps, err := productsOf(ctx, db, w, handoff)
		if err != nil {
			return err
		}
		for _, p := range ps {
			if p.Step == s.ID {
				b2.WriteString(productText(p))
			}
		}
	default:
		v.Skip = "这一步不是用户看的关口"
		return nil
	}
	if b2.Len() == 0 {
		v.Skip = "这一代读不出这一版"
		return nil
	}
	if c := checkReport(sw, string(b)); len(c.bad) > 0 {
		b2.WriteString("\n交给用户之前本机核对出的问题：\n")
		for _, x := range c.bad {
			b2.WriteString("- " + x + "\n")
		}
	}
	v.Text = strings.TrimSpace(b2.String())
	v.Package = strings.TrimSpace(packageText(sw, handoff, project))
	return nil
}

func lines(b *strings.Builder, title string, xs []string) {
	if len(xs) == 0 {
		return
	}
	b.WriteString(title + "：\n")
	for _, x := range xs {
		b.WriteString("- " + x + "\n")
	}
}

// designText is a design version as the page shows it.
func designText(d Design) string {
	var b strings.Builder
	kind := map[string]string{"plan": "方案", "question": "先问用户", "design": "方案和设计稿"}[d.Kind]
	if kind == "" {
		kind = d.Kind
	}
	fmt.Fprintf(&b, "设计第 %d 版（%s）", d.Version, kind)
	if d.Title != "" {
		b.WriteString("：" + d.Title)
	}
	b.WriteString("\n")
	if d.Changes != "" {
		b.WriteString("本轮变化：" + d.Changes + "\n")
	}
	lines(&b, "方案要点", d.Points)
	lines(&b, "不做什么", d.Excludes)
	lines(&b, "交互流程", d.Flow)
	lines(&b, "研发验收要点", d.Checks)
	var screens []string
	for _, s := range d.Screens {
		t := s.N + " " + s.Name
		if p := screenProblem(d.Version, s); p != "" {
			t += "（" + p + "）"
		}
		screens = append(screens, t)
	}
	lines(&b, "设计稿", screens)
	for _, q := range d.Questions {
		var os []string
		for _, o := range q.Options {
			t := o.Label
			if o.Recommended {
				t += "（推荐）"
			}
			if o.Desc != "" {
				t += "：" + o.Desc
			}
			os = append(os, t)
		}
		lines(&b, "要用户决定："+q.Q, os)
	}
	if d.Note != "" {
		b.WriteString("补充：" + d.Note + "\n")
	}
	return b.String()
}

// productText is a product version as the page shows it.
func productText(p Product) string {
	var b strings.Builder
	fmt.Fprintf(&b, "成品第 %d 版（按设计第 %d 版）：%s\n", p.N, p.Design, p.Verdict)
	lines(&b, "改动摘要", p.Summary)
	var tested, untested []string
	for _, c := range p.Tested {
		tested = append(tested, c.Item+"："+c.Result)
	}
	for _, c := range p.Untested {
		untested = append(untested, c.Item+"："+c.Result)
	}
	lines(&b, "已实测", tested)
	lines(&b, "没有实测", untested)
	var media []string
	for _, m := range p.Media {
		t := m.N + " " + m.Name
		if why := mediaProblem(m); why != "" {
			t += "（" + why + "）"
		} else {
			t += "（能看）"
		}
		media = append(media, t)
	}
	lines(&b, "截图与录屏", media)
	if p.NoVideo != "" {
		b.WriteString("录屏：" + p.NoVideo + "\n")
	}
	if t := p.Try; t != nil {
		var items []string
		for _, it := range t.Items {
			x := it.Name + "：" + it.Value
			if it.Problem != "" {
				x += "（" + it.Problem + "）"
			}
			items = append(items, x)
		}
		if t.Ready {
			items = append(items, "可以在本机试用")
		}
		for _, m := range t.Missing {
			items = append(items, "缺："+m)
		}
		lines(&b, "本机试用", items)
	}
	if p.HowTo != "" {
		b.WriteString("怎么体验：" + p.HowTo + "\n")
	}
	if p.Note != "" {
		b.WriteString("补充：" + p.Note + "\n")
	}
	return b.String()
}

// GateResult is how a gate replayed.
type GateResult struct {
	Gate
	// Verdict: up (进步), same (持平), down (退步) or skip (跳过).
	Verdict string `json:"verdict"`
	Why     string `json:"why"`
	// Local: decided on this Mac (both generations showed the same), no AI.
	Local bool `json:"local"`
	// Cur and Next are what each generation hands over (shortened).
	Cur  string `json:"cur,omitempty"`
	Next string `json:"next,omitempty"`
}

// CompareGates lines the two generations' views up: a gate either skips
// is skipped, one shown the same (and given the same package) is 持平;
// judge are the indexes of the rest, for the QA member.
func CompareGates(gates []Gate, cur, next []GateView) (rs []GateResult, judge []int) {
	key := func(task, step int64) string { return strconv.FormatInt(task, 10) + ":" + strconv.FormatInt(step, 10) }
	cm, nm := map[string]GateView{}, map[string]GateView{}
	for _, v := range cur {
		cm[key(v.Task, v.Step)] = v
	}
	for _, v := range next {
		nm[key(v.Task, v.Step)] = v
	}
	for _, g := range gates {
		r := GateResult{Gate: g}
		c, cok := cm[key(g.Task, g.Step)]
		n, nok := nm[key(g.Task, g.Step)]
		r.Cur, r.Next = cut(c.Text, 1200), cut(n.Text, 1200)
		switch {
		case !cok || c.Skip != "":
			r.Verdict, r.Why, r.Local = "skip", "这一代："+none2(c.Skip, "没读到这一关"), true
		case !nok || n.Skip != "":
			r.Verdict, r.Why, r.Local = "skip", "下一代："+none2(n.Skip, "没读到这一关"), true
		case c.Text == n.Text && c.Package == n.Package:
			r.Verdict, r.Why, r.Local = "same", "下一代交给你的和这一代一样，给成员的任务包也一样", true
			r.Next = ""
		default:
			judge = append(judge, len(rs))
		}
		rs = append(rs, r)
	}
	return rs, judge
}

func none2(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

// lineDiff are the lines only in a and only in b (at most n of each).
func lineDiff(a, b string, n int) (onlyA, onlyB []string) {
	count := func(s string) map[string]int {
		m := map[string]int{}
		for _, l := range strings.Split(s, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				m[l]++
			}
		}
		return m
	}
	ca, cb := count(a), count(b)
	for _, l := range strings.Split(a, "\n") {
		if l = strings.TrimSpace(l); l != "" && ca[l] > cb[l] && len(onlyA) < n {
			onlyA = append(onlyA, l)
			ca[l]--
		}
	}
	ca = count(a)
	for _, l := range strings.Split(b, "\n") {
		if l = strings.TrimSpace(l); l != "" && cb[l] > ca[l] && len(onlyB) < n {
			onlyB = append(onlyB, l)
			cb[l]--
		}
	}
	return onlyA, onlyB
}

// ReplayJudge is the member who judges a replay: the evolution team's
// first QA member, else its product member.
func ReplayJudge(t Team) *Member {
	var product *Member
	for _, md := range t.Modules {
		for i := range md.Members {
			a := md.Members[i]
			if a.Role == "qa" {
				return &a
			}
			if a.Role == "product" && product == nil {
				product = &a
			}
		}
	}
	return product
}

// ReplayPrompt asks m to judge the gates at judge (indexes into rs; cur
// and next are the generations' views).
func ReplayPrompt(t Team, m Member, from, to string, rs []GateResult, judge []int, cur, next []GateView) string {
	view := func(vs []GateView, g Gate) GateView {
		for _, v := range vs {
			if v.Task == g.Task && v.Step == g.Step {
				return v
			}
		}
		return GateView{}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "你是 AI 团队「%s」的成员「%s」。这个团队研发 AgentRelay 自己（项目在 %s）。\n", t.Name, m.Name, t.Project)
	fmt.Fprintf(&b, "AgentRelay 打好了下一代 %s（现在用的是 %s），在升级前拿过去的真实需求回放：每一关是用户当时看过、拍过板的一版。请你逐关评判下一代比这一代进步、持平还是退步。\n\n", to, from)
	b.WriteString("每一关给你：用户当时怎么说的；这一代、下一代各自会把这一版怎样交给用户（页面上看到的内容，和交给用户之前本机核对出的问题）；给成员的任务包有什么不同。\n\n")
	for i, k := range judge {
		g := rs[k].Gate
		c, n := view(cur, g), view(next, g)
		fmt.Fprintf(&b, "## G%d · %s「%s」· %s\n", i+1, g.Code, cut(g.Title, 60), g.Name())
		fmt.Fprintf(&b, "用户当时：%s\n\n", cut(g.Then(), 1500))
		fmt.Fprintf(&b, "### 这一代交给用户的\n%s\n\n", cut(c.Text, 3000))
		if c.Text == n.Text {
			b.WriteString("### 下一代交给用户的\n和这一代一样。\n\n")
		} else {
			fmt.Fprintf(&b, "### 下一代交给用户的\n%s\n\n", cut(n.Text, 3000))
		}
		if c.Package != n.Package {
			a, z := lineDiff(c.Package, n.Package, 40)
			b.WriteString("### 给成员的任务包\n只在这一代的：\n")
			for _, l := range a {
				b.WriteString("- " + cut(l, 300) + "\n")
			}
			b.WriteString("只在下一代的：\n")
			for _, l := range z {
				b.WriteString("- " + cut(l, 300) + "\n")
			}
			b.WriteString("\n")
		}
	}
	b.WriteString(`怎么判：
- 进步：按用户当时的话，下一代在交给用户之前会自己避免或挑出用户提的问题；或者用户直接批准的那一版，下一代交得更清楚，没有多找用户。
- 持平：和这一代一样好或一样差，只是说法、顺序、格式不同。
- 退步：下一代会多出用户当时没有的问题、多找用户一次、漏掉这一代能挑出的问题，或者把用户批准过的东西弄坏。
- 只因为格式要求变了、旧报告对不上新格式，不算退步，算持平。

可以读项目里的代码和 git 记录核对。这次只读不改：不改文件、不提交、不推送、不发消息。

按下面的格式写在回复最后，每关一行，不要漏：

## 评判
- G1 ｜ 进步 ｜ 一句理由（写清下一代哪里不同、和用户当时的话有什么关系）
`)
	return b.String()
}

var verdictRE = regexp.MustCompile(`^\s*[-*•]?\s*G(\d+)\s*[｜|]\s*(进步|持平|退步)\s*[｜|]\s*(.+?)\s*$`)

// ApplyVerdicts reads the QA member's reply into rs (judge as given to
// ReplayPrompt); a gate it has no line for is skipped.
func ApplyVerdicts(rs []GateResult, judge []int, reply string) {
	got := map[int][2]string{}
	in := false
	for _, line := range strings.Split(reply, "\n") {
		if m := headRE.FindStringSubmatch(line); m != nil {
			in = strings.HasPrefix(strings.TrimSpace(m[1]), "评判")
			continue
		}
		if !in {
			continue
		}
		if m := verdictRE.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			if _, seen := got[n]; !seen {
				got[n] = [2]string{m[2], m[3]}
			}
		}
	}
	for i, k := range judge {
		v, ok := got[i+1]
		if !ok {
			rs[k].Verdict, rs[k].Why = "skip", "质量成员没写这一关的评判"
			continue
		}
		rs[k].Verdict = map[string]string{"进步": "up", "持平": "same", "退步": "down"}[v[0]]
		rs[k].Why = cut(v[1], 300)
	}
}

// Tally counts the verdicts: up, same, down, skipped.
func Tally(rs []GateResult) (up, same, down, skip int) {
	for _, r := range rs {
		switch r.Verdict {
		case "up":
			up++
		case "same":
			same++
		case "down":
			down++
		default:
			skip++
		}
	}
	return
}

// Exam is one exam as the page lists it.
type Exam struct {
	Task    int64  `json:"task"`
	Code    string `json:"code"`
	Title   string `json:"title"`
	Outcome string `json:"outcome"`
	Origin  string `json:"origin"` // retro or backfill
	Gates   int    `json:"gates"`
	Revised int    `json:"revised"`
	At      int64  `json:"at"`
}

// Exams are the newest exams (at most n) and how many there are.
func Exams(ctx context.Context, db *sql.DB, n int) ([]Exam, int, error) {
	var total int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_exam").Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.QueryContext(ctx, `SELECT e.task_id,COALESCE(t.title,''),e.outcome,e.origin,e.at,
 (SELECT COUNT(*) FROM team_decision d JOIN team_step s ON s.id=d.step_id WHERE d.task_id=e.task_id AND d.channel<>'auto' AND s.kind IN ('design','develop') AND d.kind IN ('approve','revise','redesign','answer')),
 (SELECT COUNT(*) FROM team_decision d WHERE d.task_id=e.task_id AND d.channel<>'auto' AND d.kind IN ('revise','redesign'))
 FROM team_exam e LEFT JOIN team_task t ON t.id=e.task_id ORDER BY e.at DESC, e.id DESC LIMIT ?`, n)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Exam{}
	for rows.Next() {
		var x Exam
		if err := rows.Scan(&x.Task, &x.Title, &x.Outcome, &x.Origin, &x.At, &x.Gates, &x.Revised); err != nil {
			return nil, 0, err
		}
		x.Code = Code(x.Task)
		out = append(out, x)
	}
	return out, total, rows.Err()
}

// SaveExams keeps the exams of the needs that ended without one: done
// before retros were kept (their retro was skipped then), or cancelled.
// Only needs where the owner decided at a gate. It says how many it kept.
func SaveExams(ctx context.Context, db *sql.DB, now time.Time) (int, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.id,t.state FROM team_task t WHERE t.source_kind='need'
 AND (t.state='cancelled' OR EXISTS(SELECT 1 FROM team_retro x WHERE x.task_id=t.id))
 AND NOT EXISTS(SELECT 1 FROM team_exam e WHERE e.task_id=t.id)
 AND EXISTS(SELECT 1 FROM team_decision d WHERE d.task_id=t.id AND d.channel<>'auto')
 ORDER BY t.id LIMIT 20`)
	if err != nil {
		return 0, err
	}
	type due struct {
		id    int64
		state string
	}
	var ds []due
	for rows.Next() {
		var d due
		if rows.Scan(&d.id, &d.state) == nil {
			ds = append(ds, d)
		}
	}
	rows.Close()
	n := 0
	for _, d := range ds {
		w, err := load(ctx, db, d.id)
		if err != nil {
			return n, err
		}
		outcome := "已结束"
		if d.state == "cancelled" {
			outcome = "已取消"
		} else {
			var live int
			if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_release WHERE task_id=? AND kind='release' AND state='live'", d.id).Scan(&live); err != nil {
				return n, err
			}
			if live > 0 {
				outcome = "已上线"
			}
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return n, err
		}
		if err := saveExam(ctx, tx, w, outcome, "backfill", now.UnixMilli()); err != nil {
			tx.Rollback()
			return n, err
		}
		if err := tx.Commit(); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// HandEvoFix hands the regressions of a replay to the evolution team as a
// need (an improvement item outside any plan, so its being done makes
// another next generation): title is what to fix, source where it came
// from. It says what it did and the need (0 when it did not).
func HandEvoFix(ctx context.Context, db *sql.DB, request, title, source string, limit float64, envOf func(context.Context, int64) (Env, error), now time.Time) (string, int64, error) {
	if _, _, ok, err := EvoBudget(ctx, db, limit, now); err != nil {
		return "", 0, err
	} else if !ok {
		return "这周进化的额度用满了（上限是本月额度的 10%），下周一再交给研发修。", 0, nil
	}
	t, m, err := EvoTeam(ctx, db)
	if err != nil {
		return "", 0, err
	}
	if t == nil {
		return "没有研发 AgentRelay 自己的团队了，没法交给研发。", 0, nil
	}
	env, err := envOf(ctx, t.ID)
	if err != nil {
		return "读不到团队「" + t.Name + "」的配置，请回到电脑处理。", 0, nil
	}
	var mod int64
	for _, md := range t.Modules {
		for _, a := range md.Members {
			if a.ID == m.ID {
				mod = md.ID
			}
		}
	}
	goal := "自我进化：" + title + "\n来自：" + source + "\n（回放评测发现的退步，用户交给研发修的。照团队的关口走；修好后 AgentRelay 会再打一次下一代、再评测。）"
	task, _, err := CreateNeed(ctx, db, env, NeedIntake{TeamID: t.ID, ModuleID: mod, MemberID: m.ID, Goal: cut(goal, MaxGoal-1), Request: request})
	var bad Invalid
	if errors.As(err, &bad) {
		return "没能交给研发：" + string(bad), 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO evo_item(plan_id,title,source,size,state,task_id,decided_at) VALUES(0,?,?,'',?,?,?)",
		cut(title, 120), cut(source, 160), "handed", task, now.UnixMilli()); err != nil {
		return "", 0, err
	}
	return fmt.Sprintf("已交给「%s」：%s。%s先出方案，到关口再找你；修好后再评测一次。", t.Name, Code(task), m.Name), task, nil
}
