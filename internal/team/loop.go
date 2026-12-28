package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Testing, fixing, rechecking and the release assessment of a need
// (P2.3.4). After the owner passed the experience of a product version, a
// test step (kind acceptance) checks it. Its report lists the problems it
// found (发现的问题), each one of four kinds:
//
//   - fix (可修复): a plain defect against the approved design, local in its
//     effect. Only these go to a fix step: the tester, in a new session of
//     its own (neither the test's nor the developer's), in a copy of the
//     tested version, writing only that copy and the fix report. Then a
//     recheck step tests the fixed copy (a new version), only the checks
//     the fix affects.
//   - decide (需要决定): the owner chooses one of the report's options; the
//     choice only goes into the acceptance requirements, and the developer
//     makes a new version from it.
//   - missing (缺条件): only the checks it affects wait for a supplementary
//     check (in an isolated environment, or the owner's own evidence,
//     marked as handed in by hand and never a pass by itself).
//   - dev (交研发): goes to the developer.
//
// Rounds of fixing are counted per need from the step records (a restart
// does not reset them): at most MaxFixRounds. Automatic fixing stops (暂缓
// 上线 · 建议转给研发) at the limit, when the same problem stayed unsolved in
// two rounds in a row, when a fix touched something outside its copy, when
// the budget is used up or the outcome is unknown; every round's evidence
// and copy stay. The assessment (建议上线, 暂缓上线 or 需要决定) is computed
// from the latest version's evidence, never a step of its own, and
// authorises nothing. Nothing here calls an AI: a step made ready is
// dispatched by the team runner as any other.

// Step kinds of the loop.
const (
	StepFix     = "fix"
	StepRecheck = "recheck"
)

// MaxFixRounds is how many rounds of automatic fixing a need may have.
const MaxFixRounds = 2

// checkKind: a step that tests a version (the test and every recheck).
func checkKind(k string) bool { return k == StepTest || k == StepRecheck }

// Problem kinds, as a report writes them and as kept.
var issueKinds = map[string]string{"可修复": "fix", "需要决定": "decide", "缺条件": "missing", "交研发": "dev"}

// IssueKindNames are the words of each problem kind.
var IssueKindNames = map[string]string{"fix": "可修复", "decide": "需要决定", "missing": "缺条件", "dev": "交研发"}

// Issue is one problem a check report lists.
type Issue struct {
	ID      int64    `json:"id"`
	Step    int64    `json:"step"`
	Code    string   `json:"code"`
	Title   string   `json:"title"`
	Kind    string   `json:"kind"`
	Checks  []string `json:"checks"`
	Repro   string   `json:"repro"`
	Options []Option `json:"options"`
	Advice  string   `json:"advice"`
	// The owner's choice on a decide problem (Choice: the option's label)
	// and the develop step it went to (Handed, 0 while not yet).
	Choice     string `json:"choice,omitempty"`
	ChoiceText string `json:"choice_text,omitempty"`
	Channel    string `json:"channel,omitempty"`
	ChoiceAt   int64  `json:"choice_at,omitempty"`
	Handed     int64  `json:"handed,omitempty"`
	// Stale: a decide problem no later report lists again. It is not
	// asked any more (it is not open).
	Stale bool `json:"stale,omitempty"`
}

// Carried is a check a recheck report keeps from an earlier version
// (沿用的旧证据): which version and why it is not affected.
type Carried struct {
	Item   string `json:"item"`
	From   string `json:"from"`
	Reason string `json:"reason"`
}

var (
	issueSplitRE = regexp.MustCompile(`\s*[、，,；;/]\s*`)
	noneRE       = regexp.MustCompile(`^(无|没有|暂无|-+|—+|none|n/?a)$`)
)

// parseIssues reads a check report's 发现的问题 table and the options of
// its 需要决定 problems. found: the section is there. bad: what is wrong
// with its form (the report's header-fix request covers it).
func parseIssues(text string) (issues []Issue, found bool, bad []string) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	section := ""
	var cur *Issue
	head := -1
	cols := map[string]int{}
	byCode := map[string]int{}
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "## ") || line == "##" {
			h := strings.TrimSpace(strings.TrimLeft(line, "#"))
			switch {
			case strings.Contains(h, "发现的问题"):
				section, found, head = "issues", true, -1
			case strings.Contains(h, "需要决定"):
				section = "options"
			default:
				section = ""
			}
			cur = nil
			continue
		}
		switch section {
		case "issues":
			if !strings.HasPrefix(line, "|") {
				if noneRE.MatchString(strings.ToLower(bare(strings.TrimLeft(line, "-*• ")))) {
					continue
				}
				continue
			}
			cs := cells(line)
			if separator(cs) {
				continue
			}
			if head < 0 {
				head = 1
				for j, c := range cs {
					switch {
					case strings.Contains(c, "编号"):
						cols["code"] = j
					case strings.Contains(c, "类型"):
						cols["kind"] = j
					case strings.Contains(c, "影响"):
						cols["checks"] = j
					case strings.Contains(c, "复现"):
						cols["repro"] = j
					case strings.Contains(c, "问题"):
						cols["title"] = j
					}
				}
				for _, k := range []string{"code", "title", "kind", "checks", "repro"} {
					if _, ok := cols[k]; !ok {
						bad = append(bad, "「发现的问题」表要有编号、问题、类型、影响的检查项、复现步骤五列")
						return nil, found, bad
					}
				}
				continue
			}
			get := func(k string) string {
				j := cols[k]
				if j >= len(cs) {
					return ""
				}
				return clipRunes(bare(cs[j]), 300)
			}
			code, title := get("code"), get("title")
			if noneRE.MatchString(strings.ToLower(code)) || noneRE.MatchString(strings.ToLower(title)) || code == "" && title == "" {
				continue
			}
			if code == "" {
				code = fmt.Sprintf("Q%d", len(issues)+1)
			}
			if _, dup := byCode[code]; dup {
				bad = append(bad, "「发现的问题」里编号 "+code+" 用了不止一次")
				continue
			}
			word := get("kind")
			kind := issueKinds[word]
			if kind == "" {
				bad = append(bad, "问题 "+code+" 的类型是「"+clip(word, 20)+"」，只能写可修复、需要决定、缺条件、交研发中的一个")
				continue
			}
			var checks []string
			for _, c := range issueSplitRE.Split(get("checks"), -1) {
				if c = bare(c); c != "" && !noneRE.MatchString(strings.ToLower(c)) {
					checks = append(checks, clipRunes(c, 120))
				}
			}
			if len(issues) >= 20 {
				continue
			}
			byCode[code] = len(issues)
			issues = append(issues, Issue{Code: clipRunes(code, 16), Title: title, Kind: kind, Checks: checks, Repro: get("repro"), Options: []Option{}})
		case "options":
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "###") {
				h := strings.TrimSpace(strings.TrimLeft(line, "#"))
				code := strings.Fields(h)
				cur = nil
				if len(code) > 0 {
					c := strings.Trim(code[0], "：:.、")
					if i, ok := byCode[c]; ok {
						cur = &issues[i]
					}
				}
				continue
			}
			if cur == nil {
				continue
			}
			item := strings.TrimSpace(strings.TrimLeft(line, "-*•·"))
			if v, ok := strings.CutPrefix(item, "建议："); ok {
				cur.Advice = clipRunes(strings.TrimSpace(v), 200)
				continue
			}
			if v, ok := strings.CutPrefix(item, "建议:"); ok {
				cur.Advice = clipRunes(strings.TrimSpace(v), 200)
				continue
			}
			if len(cur.Options) >= 4 {
				continue
			}
			o := Option{}
			label, desc, _ := strings.Cut(item, "：")
			if desc == "" {
				label, desc, _ = strings.Cut(item, ":")
			}
			if recommendRE.MatchString(label) {
				o.Recommended = true
				label = recommendRE.ReplaceAllString(label, "")
			}
			o.Label, o.Desc = clipRunes(bare(label), 40), clipRunes(strings.TrimSpace(desc), 160)
			if o.Label != "" {
				cur.Options = append(cur.Options, o)
			}
		}
	}
	for _, is := range issues {
		if is.Kind == "decide" && len(is.Options) < 2 {
			bad = append(bad, "问题 "+is.Code+" 是「需要决定」，要在「需要决定的选项」里写「### "+is.Code+"」和至少两个选项（每个写明影响，推荐的标「（推荐）」）")
		}
	}
	return issues, found, bad
}

// parseCarried reads a recheck report's 沿用的旧证据 table.
func parseCarried(text string) []Carried {
	var out []Carried
	in, head := false, false
	cols := map[string]int{}
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") {
			in, head = strings.Contains(line, "沿用"), false
			continue
		}
		if !in || !strings.HasPrefix(line, "|") {
			continue
		}
		cs := cells(line)
		if separator(cs) {
			continue
		}
		if !head {
			head = true
			for j, c := range cs {
				switch {
				case strings.Contains(c, "检查"):
					cols["item"] = j
				case strings.Contains(c, "版本") || strings.Contains(c, "来源"):
					cols["from"] = j
				case strings.Contains(c, "理由") || strings.Contains(c, "原因"):
					cols["reason"] = j
				}
			}
			continue
		}
		get := func(k string) string {
			j, ok := cols[k]
			if !ok || j >= len(cs) {
				return ""
			}
			return clipRunes(bare(cs[j]), 200)
		}
		if c := (Carried{Item: get("item"), From: get("from"), Reason: get("reason")}); c.Item != "" && len(out) < 60 {
			if noneRE.MatchString(strings.ToLower(c.Reason)) {
				c.Reason = ""
			}
			out = append(out, c)
		}
	}
	return out
}

// Inputs of the loop's steps: a fix of check step c's version (digest),
// and a recheck of the version of step from (a fix: its copy; a check
// step: the same version again, a supplementary check).
func fixInput(check int64, sum string) string { return fmt.Sprintf("fix:%d@%s", check, sum) }
func recheckInput(from int64, sum string) string {
	return fmt.Sprintf("recheck:%d@%s", from, sum)
}

// stepFrom is the step a fix or recheck step goes on from and the digest
// of the version it works on.
func stepFrom(s *Step) (int64, string) {
	v, sum, _ := strings.Cut(s.Input, "@")
	_, n, _ := strings.Cut(v, ":")
	id, _ := strconv.ParseInt(n, 10, 64)
	return id, sum
}

// versionOf is the digest of the version a check step tests.
func versionOf(s *Step) string {
	if s.Kind == StepTest {
		_, sum := testOf(s)
		return sum
	}
	_, sum := stepFrom(s)
	return sum
}

// loopStep is one step of the loop as read from the records.
type loopStep struct {
	ID       int64
	Kind     string
	Round    int
	Input    string
	State    string
	MemberID int64
	Member   Member
	Report   string // relative to the handoff folder ("" before a report)
	SHA      string
	Verdict  string
	Session  string // the session its latest run used
	Tool     string
}

// chainOf is the latest test step of task and every fix and recheck step
// after it, oldest first (nil when there is no test step).
func chainOf(ctx context.Context, q querier, task int64) ([]loopStep, error) {
	var start int64
	if err := q.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM team_step WHERE task_id=? AND kind=?", task, StepTest).Scan(&start); err != nil || start == 0 {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, `SELECT s.id,s.kind,s.round,s.input_version,s.state,s.member_id,s.member,COALESCE(r.path,''),COALESCE(r.sha256,''),
 COALESCE((SELECT u.session_id FROM team_run u JOIN team_attempt a ON a.id=u.attempt_id WHERE a.step_id=s.id ORDER BY u.id DESC LIMIT 1),''),
 COALESCE((SELECT u.tool FROM team_run u JOIN team_attempt a ON a.id=u.attempt_id WHERE a.step_id=s.id ORDER BY u.id DESC LIMIT 1),'')
 FROM team_step s LEFT JOIN team_artifact r ON r.id=(SELECT MAX(id) FROM team_artifact WHERE step_id=s.id AND kind='report' AND late=0)
 WHERE s.task_id=? AND s.id>=? AND s.kind IN ('acceptance','fix','recheck') ORDER BY s.id`, task, start)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []loopStep
	for rows.Next() {
		var s loopStep
		var snap string
		if err := rows.Scan(&s.ID, &s.Kind, &s.Round, &s.Input, &s.State, &s.MemberID, &snap, &s.Report, &s.SHA, &s.Session, &s.Tool); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(snap), &s.Member)
		out = append(out, s)
	}
	return out, rows.Err()
}

// readReport reads a step's accepted report, nil when it is not the file
// accepted any more.
func readReport(handoff string, s loopStep) []byte {
	if s.Report == "" || handoff == "" {
		return nil
	}
	_, b, sum, err := ReadFile(handoff, s.Report)
	if err != nil || sum != s.SHA {
		return nil
	}
	return b
}

// issuesOf are the problems recorded for step (0: every step of task).
func issuesOf(ctx context.Context, q querier, task, step int64) ([]Issue, error) {
	rows, err := q.QueryContext(ctx, `SELECT id,step_id,code,title,kind,checks,repro,options,advice,choice,choice_text,choice_channel,choice_at,handed
 FROM team_issue WHERE task_id=? AND (?=0 OR step_id=?) ORDER BY id`, task, step, step)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Issue{}
	for rows.Next() {
		var is Issue
		var checks, options string
		if err := rows.Scan(&is.ID, &is.Step, &is.Code, &is.Title, &is.Kind, &checks, &is.Repro, &options, &is.Advice, &is.Choice, &is.ChoiceText, &is.Channel, &is.ChoiceAt, &is.Handed); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(checks), &is.Checks)
		_ = json.Unmarshal([]byte(options), &is.Options)
		if is.Checks == nil {
			is.Checks = []string{}
		}
		if is.Options == nil {
			is.Options = []Option{}
		}
		out = append(out, is)
	}
	return out, rows.Err()
}

// recordIssues keeps the problems of check step s's report (once: a
// replay or a restart records nothing more).
func recordIssues(ctx context.Context, db *sql.DB, env Env, task int64, s loopStep) error {
	b := readReport(env.Handoff, s)
	if b == nil {
		return nil
	}
	issues, _, _ := parseIssues(string(b))
	for _, is := range issues {
		checks, _ := json.Marshal(is.Checks)
		options, _ := json.Marshal(is.Options)
		if _, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO team_issue(task_id,step_id,code,title,kind,checks,repro,options,advice,at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			task, s.ID, is.Code, is.Title, is.Kind, string(checks), is.Repro, string(options), is.Advice, env.now()); err != nil {
			return err
		}
	}
	return nil
}

// Stop is why automatic fixing stopped or is held after a step.
type Stop struct {
	Step int64  `json:"step"`
	Code string `json:"code"`
	Text string `json:"text"`
	At   int64  `json:"at"`
	// Held: it waits for something the owner can provide (a verified
	// executor, a tester, an independent reviewer) and is checked again
	// on 重新核对; the others end automatic fixing for this version.
	Held bool `json:"held"`
}

var heldStops = map[string]bool{"isolation": true, "tester": true, "reviewer": true}

// StopNames are the stop codes as the console and the phone name them.
var StopNames = map[string]string{"limit": "达到修复上限", "same": "同一问题连续两轮没解决", "outside": "越界写入", "budget": "预算不足",
	"unclear": "结果不明", "isolation": "交研发处理", "tester": "缺质量成员", "reviewer": "复核挂起"}

func stopsOf(ctx context.Context, q querier, task int64) ([]Stop, error) {
	rows, err := q.QueryContext(ctx, "SELECT step_id,code,text,at FROM team_stop WHERE task_id=? ORDER BY id", task)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Stop
	for rows.Next() {
		var s Stop
		if err := rows.Scan(&s.Step, &s.Code, &s.Text, &s.At); err != nil {
			return nil, err
		}
		s.Held = heldStops[s.Code]
		out = append(out, s)
	}
	return out, rows.Err()
}

// stopIn is the stop recorded for a step of chain (nil when none).
func stopIn(stops []Stop, chain []loopStep) *Stop {
	in := map[int64]bool{}
	for _, s := range chain {
		in[s.ID] = true
	}
	var last *Stop
	for i := range stops {
		if in[stops[i].Step] {
			last = &stops[i]
		}
	}
	return last
}

// stop records that automatic fixing stopped (or is held) after step, once.
func stop(ctx context.Context, db *sql.DB, env Env, task, step int64, code, text string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := env.now()
	r, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO team_stop(task_id,step_id,code,text,at) VALUES(?,?,?,?,?)", task, step, code, text, now)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil
	}
	head := "已停止自动修复："
	if heldStops[code] {
		head = "没有开始自动修复："
	}
	if _, err := tx.ExecContext(ctx, "UPDATE team_task SET revision=revision+1,updated_at=? WHERE id=?", now, task); err != nil {
		return err
	}
	if err := event(ctx, tx, task, step, 0, "fix_stop", "", head+text+"每一轮的证据和副本都保留着；这一步没有调用模型。", now); err != nil {
		return err
	}
	return tx.Commit()
}

// fixRounds is how many fix steps the need has (from the step records).
func fixRounds(ctx context.Context, q querier, task int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind=?", task, StepFix).Scan(&n)
	return n, err
}

// Advance moves a need on after a step of the loop ended: the problems of
// a check report are recorded; a fixable one starts a fix step (or the
// reason automatic fixing stops); a finished fix starts its recheck; a
// decided problem goes to the developer once nothing else runs. It never
// calls an AI and does nothing for a step already moved on from, so a
// replay, a restart or two callers at once advance once. made says
// whether a new step was made.
func Advance(ctx context.Context, db *sql.DB, env Env, task int64) (made bool, err error) {
	w, err := load(ctx, db, task)
	if err != nil || w.SourceKind != "need" || w.Step == nil {
		return false, err
	}
	k := w.Step.Kind
	if k != StepTest && k != StepFix && k != StepRecheck {
		return false, nil
	}
	if env.Folder() != nil {
		return false, nil
	}
	chain, err := chainOf(ctx, db, task)
	if err != nil || len(chain) == 0 {
		return false, err
	}
	last := chain[len(chain)-1]
	if last.ID != w.Step.ID {
		return false, nil
	}
	if w.State == "unclear" && (k == StepFix || k == StepRecheck) {
		// Sent, the outcome unknown: never sent again by itself, and
		// automatic fixing ends here.
		return false, stop(ctx, db, env, task, last.ID, "unclear", "这一轮"+map[string]string{StepFix: "修复", StepRecheck: "复验"}[k]+"发出后结果不明，AgentRelay 不会自己重发。")
	}
	if w.State != "pending" || w.Step.State != "reported" {
		return false, nil
	}
	stops, err := stopsOf(ctx, db, task)
	if err != nil {
		return false, err
	}
	for _, s := range stops {
		if s.Step == last.ID {
			return false, nil
		}
	}
	if checkKind(k) {
		if err := recordIssues(ctx, db, env, task, last); err != nil {
			return false, err
		}
		return afterCheck(ctx, db, env, w, chain)
	}
	return afterFix(ctx, db, env, w, chain)
}

// AdvanceAll advances every need waiting at a step of the loop (at start:
// a report accepted just before a restart). No AI.
func AdvanceAll(ctx context.Context, db *sql.DB, env func(ctx context.Context, team int64) (Env, error)) (int, error) {
	return AdvanceAllIn(ctx, db, env, Scope{})
}

// AdvanceAllIn is AdvanceAll for the teams of sc.
func AdvanceAllIn(ctx context.Context, db *sql.DB, env func(ctx context.Context, team int64) (Env, error), sc Scope) (int, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.id,t.team_id FROM team_task t JOIN team_step s ON s.id=(SELECT MAX(id) FROM team_step WHERE task_id=t.id)
 WHERE t.source_kind='need' AND t.state IN ('pending','unclear') AND s.kind IN ('acceptance','fix','recheck')`+sc.cond("t.team_id"))
	if err != nil {
		return 0, err
	}
	type pair struct{ id, team int64 }
	var list []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.id, &p.team); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, p)
	}
	rows.Close()
	n := 0
	for _, p := range list {
		e, err := env(ctx, p.team)
		if err != nil {
			continue
		}
		if made, err := Advance(ctx, db, e, p.id); err != nil {
			return n, err
		} else if made {
			n++
		}
	}
	return n, nil
}

// failing reports whether problem is still open in check step s: a fix
// problem of the same code, or one about the same checks.
func sameIssue(a, b Issue) bool {
	if a.Code == b.Code {
		return true
	}
	for _, x := range a.Checks {
		for _, y := range b.Checks {
			if x == y {
				return true
			}
		}
	}
	return false
}

// afterCheck decides what follows a check step's report.
func afterCheck(ctx context.Context, db *sql.DB, env Env, w *Work, chain []loopStep) (bool, error) {
	last := chain[len(chain)-1]
	issues, err := issuesOf(ctx, db, w.ID, last.ID)
	if err != nil {
		return false, err
	}
	var fixable []Issue
	for _, is := range issues {
		if is.Kind == "fix" {
			fixable = append(fixable, is)
		}
	}
	if len(fixable) == 0 {
		return handDecided(ctx, db, env, w, chain)
	}
	rounds, err := fixRounds(ctx, db, w.ID)
	if err != nil {
		return false, err
	}
	// The same problem unsolved after the last two fix rounds in a row.
	if unsolved := streak(ctx, db, w.ID, chain, last.ID, fixable); unsolved >= 2 {
		return false, stop(ctx, db, env, w.ID, last.ID, "same", fmt.Sprintf("同一个问题连续 %d 轮修复后仍没解决。", unsolved))
	}
	if rounds >= MaxFixRounds {
		return false, stop(ctx, db, env, w.ID, last.ID, "limit", fmt.Sprintf("已经修了 %d 轮，达到每个需求最多 %d 轮的上限。", rounds, MaxFixRounds))
	}
	qa, err := fixerOf(ctx, db, w, last)
	if err != nil {
		return false, err
	}
	if qa == nil {
		return false, stop(ctx, db, env, w.ID, last.ID, "tester", "这个模块没有质量成员，没人做隔离修复。请在「成员与会话」里添加质量成员后点「重新核对」，或交研发处理。")
	}
	var visible bool
	_ = db.QueryRowContext(ctx, "SELECT ide_visible FROM ai_team WHERE id=?", w.TeamID).Scan(&visible)
	if !visible && w.Mode != "manual" {
		// Automatic fixing only where the executor's write isolation was
		// verified; by hand the owner carries it (no AI starts here).
		why := "还没有验证这个执行器的写目录隔离"
		if env.Isolation != nil {
			why = env.Isolation(ctx, *qa)
		}
		if why != "" {
			return false, stop(ctx, db, env, w.ID, last.ID, "isolation", why+"，不自动修复，没有调用模型。请交研发处理，或在「连接」里完成真实运行检查后点「重新核对」。")
		}
		if p := budgetProblem(ctx, db, w.ID, *qa, env); p != "" {
			return false, stop(ctx, db, env, w.ID, last.ID, "budget", p)
		}
	}
	snap, _ := json.Marshal(qa)
	var codes []string
	for _, is := range fixable {
		codes = append(codes, is.Code)
	}
	text := fmt.Sprintf("测试发现 %d 个可修复的问题（%s），交给「%s」在新的独立会话里做第 %d 轮隔离修复：只写本轮修复副本和修复说明，不改原测试报告和证据，不放宽检查项。",
		len(fixable), strings.Join(codes, "、"), qa.Name, rounds+1)
	return true, newLoopStep(ctx, db, env, w, StepFix, qa.ID, string(snap), rounds+1, fixInput(last.ID, versionOf(&Step{Kind: last.Kind, Input: last.Input})), "fix", text)
}

// streak is how many fix rounds in a row, ending with the one check step
// c rechecked, targeted one of problems (the same problem: its code or one
// of its checks) and did not solve it.
func streak(ctx context.Context, q querier, task int64, chain []loopStep, c int64, problems []Issue) int {
	byID := map[int64]loopStep{}
	for _, s := range chain {
		byID[s.ID] = s
	}
	n := 0
	for {
		s, ok := byID[c]
		if !ok || s.Kind != StepRecheck {
			return n
		}
		from, _ := stepFrom(&Step{Input: s.Input})
		fix, ok := byID[from]
		if !ok || fix.Kind != StepFix {
			return n
		}
		prev, _ := stepFrom(&Step{Input: fix.Input})
		before, err := issuesOf(ctx, q, task, prev)
		if err != nil {
			return n
		}
		var still []Issue
		for _, b := range before {
			if b.Kind != "fix" {
				continue
			}
			for _, a := range problems {
				if sameIssue(a, b) {
					still = append(still, b)
					break
				}
			}
		}
		if len(still) == 0 {
			return n
		}
		n++
		c, problems = prev, still
	}
}

// fixerOf is the member who fixes after check step s: its tester when
// still a tester, else the module's first tester.
func fixerOf(ctx context.Context, q querier, w *Work, s loopStep) (*Member, error) {
	m, err := memberIn(ctx, q, w.TeamID, w.ModuleID, s.MemberID)
	if err != nil {
		return nil, err
	}
	if m != nil && m.Role == "qa" {
		return m, nil
	}
	return memberOfRole(ctx, q, w.TeamID, w.ModuleID, "qa")
}

// budgetProblem says why member's budget does not allow another round ("":
// it does, or the tool cannot be metered: no hard budget is promised).
func budgetProblem(ctx context.Context, q querier, task int64, m Member, env Env) string {
	if m.Tool != "kiro" && m.Tool != "custom" {
		return ""
	}
	var used, today float64
	t := time.UnixMilli(env.now())
	y, mo, d := t.Date()
	start := time.Date(y, mo, d, 0, 0, 0, 0, t.Location()).UnixMilli()
	if m.Tool == "custom" {
		// Tokens (design: 预算按 tokens 计), of custom model runs only.
		_ = q.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM team_run WHERE task_id=? AND tool='custom'", task).Scan(&used)
		_ = q.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM team_run WHERE member_id=? AND tool='custom' AND created_at>=?", m.ID, start).Scan(&today)
		switch {
		case m.PerTask > 0 && used >= float64(m.PerTask):
			return fmt.Sprintf("这个需求已用 %.0f tokens，达到「%s」的单任务上限 %d tokens，不再自动修复，也不会换成别的收费工具。", used, m.Name, m.PerTask)
		case m.Daily > 0 && today >= float64(m.Daily):
			return fmt.Sprintf("「%s」今天已用 %.0f tokens，达到每日上限 %d tokens，不再自动修复，也不会换成别的收费工具。", m.Name, today, m.Daily)
		}
		return ""
	}
	_ = q.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM team_run WHERE task_id=?", task).Scan(&used)
	_ = q.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM team_run WHERE member_id=? AND created_at>=?", m.ID, start).Scan(&today)
	switch {
	case m.PerTask > 0 && used >= float64(m.PerTask):
		return fmt.Sprintf("这个需求已用 %s 额度，达到「%s」的单任务上限 %d，不再自动修复，也不会换成别的收费工具。", credits(used), m.Name, m.PerTask)
	case m.Daily > 0 && today >= float64(m.Daily):
		return fmt.Sprintf("「%s」今天已用 %s 额度，达到每日上限 %d，不再自动修复，也不会换成别的收费工具。", m.Name, credits(today), m.Daily)
	}
	return ""
}

// newLoopStep makes the next step of the loop (in 待核对, then prepared),
// from task state pending (or unclear) at the revision read: a second
// caller at the same time makes nothing.
func newLoopStep(ctx context.Context, db *sql.DB, env Env, w *Work, kind string, member int64, snap string, round int, input, ev, text string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := env.now()
	r, err := tx.ExecContext(ctx, "UPDATE team_task SET state='review',reason='',hold=0,revision=revision+1,updated_at=? WHERE id=? AND state=? AND revision=?", now, w.ID, w.State, w.Revision)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return nil
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO team_step(task_id,kind,member_id,member,round,input_version,state) VALUES(?,?,?,?,?,?,'waiting_start')`,
		w.ID, kind, member, snap, round, input)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return nil
		}
		return err
	}
	step, _ := res.LastInsertId()
	if err := newAttempt(ctx, tx, w.ID, step, now); err != nil {
		return err
	}
	if err := event(ctx, tx, w.ID, w.Step.ID, 0, ev, "", text, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	prepare(ctx, db, env, w.ID)
	return nil
}

// fixReport is what a fix report says besides its self-test.
type fixReport struct {
	verdict   string
	fixed     []string
	important string // 权限, 金额, 数据 or 架构 ("" for an ordinary fix)
	summary   []string
}

var importantWords = []string{"权限", "金额", "数据", "架构"}

func parseFix(text string) fixReport {
	f := reportFields(text)
	r := fixReport{verdict: f["结论"]}
	for _, c := range issueSplitRE.Split(f["修复的问题"], -1) {
		if c = bare(c); c != "" {
			r.fixed = append(r.fixed, c)
		}
	}
	if v := f["重要变更"]; strings.HasPrefix(v, "是") {
		r.important = "重要变更"
		for _, w := range importantWords {
			if strings.Contains(v, w) {
				r.important = w
				break
			}
		}
	}
	section := ""
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "## ") {
			section = ""
			if strings.Contains(line, "改动") {
				section = "summary"
			}
			continue
		}
		if t, ok := summaryItem(raw); section == "summary" && ok && len(r.summary) < 20 {
			r.summary = append(r.summary, t)
		}
	}
	return r
}

// afterFix decides what follows a fix step's report: its recheck, by an
// independent reviewer for an important change; another round when it
// did not fix; or why automatic fixing stops.
func afterFix(ctx context.Context, db *sql.DB, env Env, w *Work, chain []loopStep) (bool, error) {
	last := chain[len(chain)-1]
	b := readReport(env.Handoff, last)
	if b == nil {
		return false, stop(ctx, db, env, w.ID, last.ID, "unclear", "修复说明在收下后改过或不见了，没法确认这一轮做了什么。")
	}
	// The tests' reports and evidence must be as they were accepted.
	for _, s := range chain {
		if checkKind(s.Kind) && s.Report != "" && readReport(env.Handoff, s) == nil {
			return false, stop(ctx, db, env, w.ID, last.ID, "outside", "原测试报告「"+filepath.Base(s.Report)+"」在修复期间被改过或不见了。")
		}
	}
	fr := parseFix(string(b))
	checkID, _ := stepFrom(&Step{Input: last.Input})
	rounds, err := fixRounds(ctx, db, w.ID)
	if err != nil {
		return false, err
	}
	if fr.verdict != "已修复" {
		targets, err := issuesOf(ctx, db, w.ID, checkID)
		if err != nil {
			return false, err
		}
		// Not fixed: the check step's problems stay; the next round, if any.
		var fixable []Issue
		for _, is := range targets {
			if is.Kind == "fix" {
				fixable = append(fixable, is)
			}
		}
		if 1+streak(ctx, db, w.ID, chain, checkID, fixable) >= 2 {
			return false, stop(ctx, db, env, w.ID, last.ID, "same", "同一个问题连续两轮修复后仍没解决（这一轮修复说明是「未修复」）。")
		}
		if rounds >= MaxFixRounds {
			return false, stop(ctx, db, env, w.ID, last.ID, "limit", fmt.Sprintf("第 %d 轮修复说明是「未修复」，已经达到每个需求最多 %d 轮的上限。", rounds, MaxFixRounds))
		}
		snap, _ := json.Marshal(last.Member)
		return true, newLoopStep(ctx, db, env, w, StepFix, last.MemberID, string(snap), rounds+1, fixInput(checkID, versionOfStep(chain, checkID)), "fix",
			fmt.Sprintf("第 %d 轮修复说明是「未修复」（%d 个问题仍在），交给「%s」在新的独立会话里做第 %d 轮。", rounds, len(fixable), last.Member.Name, rounds+1))
	}
	rel, ok := snapshotOf(env.Handoff, stepWork(w, &Step{ID: last.ID, Kind: last.Kind, Round: last.Round, Input: last.Input}))
	if !ok {
		return false, stop(ctx, db, env, w.ID, last.ID, "unclear", "找不到本轮修复副本，没法复验。")
	}
	_, sum, ok := changesOf(env.Handoff, rel)
	if !ok {
		return false, stop(ctx, db, env, w.ID, last.ID, "unclear", "读不到本轮修复副本的导出清单，没法确认修复后的版本。")
	}
	reviewer := &last.Member
	if cur, err := memberIn(ctx, db, w.TeamID, w.ModuleID, last.MemberID); err == nil && cur != nil {
		reviewer = cur
	}
	how := "修复者自测"
	if fr.important != "" {
		r, err := independentReviewer(ctx, db, w, last)
		if err != nil {
			return false, err
		}
		if r == nil {
			return false, stop(ctx, db, env, w.ID, last.ID, "reviewer", "修复说明标了重要变更（"+fr.important+"），要由没参与修改的质量成员复核。这个模块里缺一位这样的成员（「独立验收」角色，不是修复者「"+last.Member.Name+"」）。复验挂起，添加成员后点「重新核对」。")
		}
		reviewer, how = r, "独立复核"
	}
	snap, _ := json.Marshal(reviewer)
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*)+1 FROM team_step WHERE task_id=? AND kind=?", w.ID, StepRecheck).Scan(&n); err != nil {
		return false, err
	}
	return true, newLoopStep(ctx, db, env, w, StepRecheck, reviewer.ID, string(snap), n, recheckInput(last.ID, sum), "recheck",
		fmt.Sprintf("第 %d 轮修复完成（修复副本摘要 %s），交给「%s」复验受影响的检查项（%s）。", last.Round, short(sum), reviewer.Name, how))
}

func versionOfStep(chain []loopStep, id int64) string {
	for _, s := range chain {
		if s.ID == id {
			return versionOf(&Step{Kind: s.Kind, Input: s.Input})
		}
	}
	return ""
}

// independentReviewer is a tester of the module who took no part in the
// change: not the fixer, not a member who developed this need.
func independentReviewer(ctx context.Context, q querier, w *Work, fix loopStep) (*Member, error) {
	rows, err := q.QueryContext(ctx, `SELECT a.id FROM team_member a JOIN team_module m ON m.id=a.module_id WHERE m.id=? AND m.team_id=? AND a.role='qa' AND a.id<>?
 AND a.id NOT IN (SELECT member_id FROM team_step WHERE task_id=? AND kind IN ('develop','fix')) ORDER BY a.id`, w.ModuleID, w.TeamID, fix.MemberID, w.ID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		m, err := memberIn(ctx, q, w.TeamID, w.ModuleID, id)
		if err != nil {
			return nil, err
		}
		if m != nil && (m.Session == "" || m.Session != fix.Member.Session) {
			return m, nil
		}
	}
	return nil, nil
}

// handDecided hands the owner's decided problems of the chain to the
// developer once nothing else runs (the decision itself was the owner's
// confirmation). made says whether a develop step was made.
func handDecided(ctx context.Context, db *sql.DB, env Env, w *Work, chain []loopStep) (bool, error) {
	issues, err := chainIssues(ctx, db, w.ID, chain)
	if err != nil {
		return false, err
	}
	var decided []Issue
	for _, is := range issues {
		if is.Kind == "decide" && is.Choice != "" && is.Handed == 0 {
			decided = append(decided, is)
		}
	}
	if len(decided) == 0 {
		return false, nil
	}
	last := chain[len(chain)-1]
	_, err = toDeveloper(ctx, db, env, w, last.ID, "auto-"+strconv.FormatInt(last.ID, 10)+"-"+strconv.FormatInt(decided[0].ID, 10), "console", "你的决定写进了验收要求")
	return err == nil, err
}

// chainIssues are the problems of every check step of chain.
func chainIssues(ctx context.Context, q querier, task int64, chain []loopStep) ([]Issue, error) {
	all, err := issuesOf(ctx, q, task, 0)
	if err != nil {
		return nil, err
	}
	in := map[int64]bool{}
	for _, s := range chain {
		in[s.ID] = true
	}
	out := []Issue{}
	for _, is := range all {
		if in[is.Step] {
			out = append(out, is)
		}
	}
	return out, nil
}

// Choose is the owner's choice on a 需要决定 problem, from the console or the
// phone.
type Choose struct {
	Task    int64  `json:"task"`
	Issue   int64  `json:"issue"`
	Option  string `json:"option"`
	Text    string `json:"text"`
	Request string `json:"request"`
	Channel string `json:"-"`
}

// DecideIssue records the owner's choice on a 需要决定 problem: once per
// problem (a repeated tap, the other end or an old card does nothing and
// says so). The choice goes into the acceptance requirements only; no
// permission or policy changes. When the need is not running anything,
// the developer makes a new version from it right away; otherwise once
// the running step ends.
func DecideIssue(ctx context.Context, db *sql.DB, env Env, teamID int64, c Choose) (Decided, error) {
	if !requestRE.MatchString(c.Request) {
		return Decided{}, Invalid("请求无效，请刷新页面后重试。")
	}
	if channelNames[c.Channel] == "" {
		c.Channel = "console"
	}
	w, err := load(ctx, db, c.Task)
	if err != nil {
		return Decided{}, err
	}
	if teamID != 0 && w.TeamID != teamID || w.SourceKind != "need" {
		return Decided{}, Invalid("找不到这个协作任务，请刷新。")
	}
	var seen int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM team_issue WHERE choice_request=?", c.Request).Scan(&seen); err == nil {
		t, err := issueDecided(ctx, db, seen)
		return Decided{Done: true, Text: t}, err
	}
	issues, err := issuesOf(ctx, db, w.ID, 0)
	if err != nil {
		return Decided{}, err
	}
	var is *Issue
	for i := range issues {
		if issues[i].ID == c.Issue {
			is = &issues[i]
		}
	}
	if is == nil || is.Kind != "decide" {
		return Decided{}, Invalid("找不到这个要你决定的问题，请刷新。")
	}
	if is.Choice != "" {
		t, err := issueDecided(ctx, db, is.ID)
		return Decided{Text: t}, err
	}
	chain, err := chainOf(ctx, db, w.ID)
	if err != nil {
		return Decided{}, err
	}
	inChain := false
	for _, s := range chain {
		inChain = inChain || s.ID == is.Step
	}
	if !inChain || w.Step.Kind == StepDevelop || w.Step.Kind == StepDesign {
		return Decided{Text: "这个问题属于旧版本的测试，已经有新的一版了，这次没有记下。请看最新版本。"}, nil
	}
	ok := false
	for _, o := range is.Options {
		ok = ok || o.Label == c.Option
	}
	if !ok {
		return Decided{}, Invalid("请从报告里的选项中选一个。")
	}
	c.Text = strings.TrimSpace(c.Text)
	if utf8.RuneCountInString(c.Text) > 500 || !printable(strings.ReplaceAll(c.Text, "\n", " ")) {
		return Decided{}, Invalid("补充说明最多 500 个字。")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Decided{}, err
	}
	defer tx.Rollback()
	now := env.now()
	r, err := tx.ExecContext(ctx, "UPDATE team_issue SET choice=?,choice_text=?,choice_channel=?,choice_request=?,choice_at=? WHERE id=? AND choice=''",
		c.Option, c.Text, c.Channel, c.Request, now, is.ID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			tx.Rollback()
			t, err := issueDecided(ctx, db, is.ID)
			return Decided{Done: true, Text: t}, err
		}
		return Decided{}, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		tx.Rollback()
		t, err := issueDecided(ctx, db, is.ID)
		return Decided{Text: t}, err
	}
	text := fmt.Sprintf("你在%s对问题 %s「%s」选了「%s」。这个选择只写进验收要求，不改任何系统权限；研发按它出新版，之后由独立成员复核。", channelNames[c.Channel], is.Code, clip(is.Title, 40), c.Option)
	if _, err := tx.ExecContext(ctx, "UPDATE team_task SET revision=revision+1,updated_at=? WHERE id=?", now, w.ID); err != nil {
		return Decided{}, err
	}
	if err := event(ctx, tx, w.ID, is.Step, 0, "rule", c.Request, text, now); err != nil {
		return Decided{}, err
	}
	if err := tx.Commit(); err != nil {
		return Decided{}, err
	}
	if w2, err := load(ctx, db, w.ID); err == nil && w2.State == "pending" && checkKind(w2.Step.Kind) {
		if _, err := Advance(ctx, db, env, w.ID); err != nil {
			return Decided{}, err
		}
		if w3, err := load(ctx, db, w.ID); err == nil && w3.Step.Kind == StepDevelop {
			text += "已交给「" + w3.Step.Member.Name + "」出新版。"
		}
	} else {
		text += "现在还有一步在进行，它结束后再交研发。"
	}
	return Decided{Done: true, Text: text}, nil
}

func issueDecided(ctx context.Context, db *sql.DB, id int64) (string, error) {
	var code, choice, channel string
	var at int64
	if err := db.QueryRowContext(ctx, "SELECT code,choice,choice_channel,choice_at FROM team_issue WHERE id=?", id).Scan(&code, &choice, &channel, &at); err != nil {
		return "", err
	}
	return fmt.Sprintf("问题 %s 已经在%s选了「%s」（%s），这次没有再记。", code, channelNames[channel], choice, time.UnixMilli(at).Format("01-02 15:04")), nil
}

// LoopAct is an owner action on a need's test loop: handoff (交给研发处理),
// supplement (安排补验 in an isolated environment) or recheck (重新核对 a
// held stop: the executor, a tester or a reviewer may be there now).
type LoopAct struct {
	Task    int64  `json:"task"`
	Step    int64  `json:"step"` // the check (or fix) step the page showed
	Kind    string `json:"kind"`
	Request string `json:"request"`
	Channel string `json:"-"`
}

// ActLoop applies an owner action on a need's test loop. Each step takes
// one handoff or supplement (an old page, a repeated or a second tap does
// nothing and says so). No AI is called here.
func ActLoop(ctx context.Context, db *sql.DB, env Env, teamID int64, a LoopAct) (Decided, error) {
	if !requestRE.MatchString(a.Request) {
		return Decided{}, Invalid("请求无效，请刷新页面后重试。")
	}
	if channelNames[a.Channel] == "" {
		a.Channel = "console"
	}
	w, err := load(ctx, db, a.Task)
	if err != nil {
		return Decided{}, err
	}
	if teamID != 0 && w.TeamID != teamID || w.SourceKind != "need" {
		return Decided{}, Invalid("找不到这个协作任务，请刷新。")
	}
	if err := env.Folder(); err != nil {
		return Decided{}, err
	}
	var seen int64
	if err := db.QueryRowContext(ctx, "SELECT step_id FROM team_decision WHERE request=?", a.Request).Scan(&seen); err == nil {
		return Decided{Done: true, Text: "这次操作之前已经做过了，没有再做。"}, nil
	}
	if a.Step != w.Step.ID {
		return Decided{Text: "这一步已经有了新的进展，旧页面或旧卡片上的按钮不再生效。请刷新看最新版本。"}, nil
	}
	switch a.Kind {
	case "recheck":
		if _, err := db.ExecContext(ctx, "DELETE FROM team_stop WHERE step_id=? AND code IN ('isolation','tester','reviewer')", a.Step); err != nil {
			return Decided{}, err
		}
		made, err := Advance(ctx, db, env, w.ID)
		if err != nil {
			return Decided{}, err
		}
		if made {
			return Decided{Done: true, Text: "重新核对通过，已经接着往下做。"}, nil
		}
		return Decided{Text: "重新核对过了，原因还在，没有开始新的一步。"}, nil
	case "handoff":
		if w.State != "pending" && w.State != "unclear" {
			return Decided{Text: "现在还有一步在进行，等它结束再交研发。"}, nil
		}
		// Only decide problems left: the developer is not given them without
		// a choice and could only send the version back as it was (T-1: six
		// rounds, no code changed).
		if as, err := Assess(ctx, db, w, env.Handoff); err == nil && as != nil && as.Label == "等你决定" {
			return Decided{Text: "这一版测试没有别的问题，只剩要你决定的「" + clip(as.Head, 40) + "」。先在它下面选一个选项再交研发；现在直接交研发，研发拿不到你的选择，只会原样交回。"}, nil
		}
		return toDeveloper(ctx, db, env, w, a.Step, a.Request, a.Channel, "你把测试结果交给研发处理")
	case "supplement":
		return supplement(ctx, db, env, w, a)
	}
	return Decided{}, Invalid("无法识别这项操作。")
}

// toDeveloper makes the next develop step from the latest product version:
// the developer gets the test's problems, every round's evidence and the
// owner's decisions (as acceptance requirements). Recorded as the step's
// handoff decision, once.
func toDeveloper(ctx context.Context, db *sql.DB, env Env, w *Work, step int64, request, channel, why string) (Decided, error) {
	var input string
	var round int
	err := db.QueryRowContext(ctx, "SELECT input_version,round FROM team_step WHERE task_id=? AND kind='develop' ORDER BY round DESC LIMIT 1", w.ID).Scan(&input, &round)
	if err != nil {
		return Decided{}, Invalid("找不到这个需求的研发版本。")
	}
	var n int
	_ = db.QueryRowContext(ctx, "SELECT COALESCE(MAX(n),0) FROM team_product WHERE task_id=?", w.ID).Scan(&n)
	dev, err := memberOfRole(ctx, db, w.TeamID, w.ModuleID, "dev")
	if err != nil {
		return Decided{}, err
	}
	if dev == nil {
		return Decided{}, Invalid("这个模块没有研发成员了。请先在「成员与会话」里添加研发成员。")
	}
	design, commit := devBase(&Step{Input: input})
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Decided{}, err
	}
	defer tx.Rollback()
	now := env.now()
	if _, err := tx.ExecContext(ctx, "INSERT INTO team_decision(task_id,step_id,kind,channel,request,report_sha,text,screen,answers,at) VALUES(?,?,?,?,?,?,?,?,?,?)",
		w.ID, step, "handoff", channel, request, "", "", "", "", now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Decided{Text: "这一步的测试结果已经交给研发了，这次没有再交。"}, nil
		}
		return Decided{}, err
	}
	r, err := tx.ExecContext(ctx, "UPDATE team_task SET state='review',reason='',hold=0,revision=revision+1,updated_at=? WHERE id=? AND state IN ('pending','unclear')", now, w.ID)
	if err != nil {
		return Decided{}, err
	}
	if c, _ := r.RowsAffected(); c != 1 {
		return Decided{}, Conflict
	}
	snap, _ := json.Marshal(dev)
	res, err := tx.ExecContext(ctx, `INSERT INTO team_step(task_id,kind,member_id,member,round,input_version,state) VALUES(?,?,?,?,?,?,'waiting_start')`,
		w.ID, StepDevelop, dev.ID, string(snap), round+1, devInput(design, commit, n))
	if err != nil {
		return Decided{}, err
	}
	id, _ := res.LastInsertId()
	if err := newAttempt(ctx, tx, w.ID, id, now); err != nil {
		return Decided{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE team_issue SET handed=? WHERE task_id=? AND kind='decide' AND choice<>'' AND handed=0`, id, w.ID); err != nil {
		return Decided{}, err
	}
	text := fmt.Sprintf("%s：交给「%s」在成品第 %d 版的副本上出第 %d 版，带上测试发现的问题、每一轮的证据和你的决定。新版仍由你体验，之后由独立成员复核；这不是上线授权。", why, dev.Name, n, round+1)
	if err := event(ctx, tx, w.ID, step, 0, "to_dev", request, text, now); err != nil {
		return Decided{}, err
	}
	if err := tx.Commit(); err != nil {
		return Decided{}, err
	}
	prepare(ctx, db, env, w.ID)
	return Decided{Done: true, Text: text}, nil
}

// supplement starts a supplementary check of the same version, only the
// checks the 缺条件 problems affect, by the tester in a new session.
func supplement(ctx context.Context, db *sql.DB, env Env, w *Work, a LoopAct) (Decided, error) {
	if w.State != "pending" || !checkKind(w.Step.Kind) {
		return Decided{Text: "现在没有等补验的检查项。"}, nil
	}
	issues, err := issuesOf(ctx, db, w.ID, w.Step.ID)
	if err != nil {
		return Decided{}, err
	}
	var missing []string
	for _, is := range issues {
		if is.Kind == "missing" {
			missing = append(missing, is.Checks...)
		}
	}
	if len(missing) == 0 {
		return Decided{Text: "这一版没有缺条件的检查项。"}, nil
	}
	qa, err := memberOfRole(ctx, db, w.TeamID, w.ModuleID, "qa")
	if err != nil {
		return Decided{}, err
	}
	if qa == nil {
		return Decided{}, Invalid("这个模块没有质量成员，没人做补验。你也可以自己提交实测证据。")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Decided{}, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO team_decision(task_id,step_id,kind,channel,request,report_sha,text,screen,answers,at) VALUES(?,?,?,?,?,?,?,?,?,?)",
		w.ID, w.Step.ID, "supplement", a.Channel, a.Request, "", "", "", "", env.now()); err != nil {
		tx.Rollback()
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Decided{Text: "这一版已经安排过补验或交了研发，这次没有再做。"}, nil
		}
		return Decided{}, err
	}
	if err := tx.Commit(); err != nil {
		return Decided{}, err
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*)+1 FROM team_step WHERE task_id=? AND kind=?", w.ID, StepRecheck).Scan(&n); err != nil {
		return Decided{}, err
	}
	snap, _ := json.Marshal(qa)
	text := fmt.Sprintf("你在%s安排了补验：「%s」在隔离环境里只补验同一版本的 %d 项（%s），其他检查项的结果保留。只用合成数据和临时测试账号，不连生产；环境检查不通过就停下，不放宽权限。",
		channelNames[a.Channel], qa.Name, len(missing), strings.Join(missing, "、"))
	w2, err := load(ctx, db, w.ID)
	if err != nil {
		return Decided{}, err
	}
	if err := newLoopStep(ctx, db, env, w2, StepRecheck, qa.ID, string(snap), n, recheckInput(w.Step.ID, versionOf(w.Step)), "supplement", text); err != nil {
		return Decided{}, err
	}
	return Decided{Done: true, Text: text}, nil
}

// scopeOf are the checks a recheck step retests: the checks of the
// problems its fix targeted, or of the 缺条件 problems it supplements.
func scopeOf(ctx context.Context, q querier, task int64, s *Step) (checks []string, fix *loopStep, same bool, err error) {
	from, _ := stepFrom(s)
	chain, err := chainOf(ctx, q, task)
	if err != nil {
		return nil, nil, false, err
	}
	var src *loopStep
	for i := range chain {
		if chain[i].ID == from {
			src = &chain[i]
		}
	}
	if src == nil {
		return nil, nil, false, Invalid("找不到要复验的那一步了。")
	}
	kinds := map[string]bool{"missing": true}
	check := src.ID
	if src.Kind == StepFix {
		fix = src
		check, _ = stepFrom(&Step{Input: src.Input})
		kinds = map[string]bool{"fix": true}
	} else {
		same = true
	}
	issues, err := issuesOf(ctx, q, task, check)
	if err != nil {
		return nil, nil, false, err
	}
	seen := map[string]bool{}
	for _, is := range issues {
		if kinds[is.Kind] {
			for _, c := range is.Checks {
				if !seen[c] {
					seen[c] = true
					checks = append(checks, c)
				}
			}
		}
	}
	return checks, fix, same, nil
}

// versionName is how the console names the version of digest in task.
func versionName(ctx context.Context, q querier, task int64, sum string) string {
	var n int
	if q.QueryRowContext(ctx, "SELECT n FROM team_product WHERE task_id=? AND digest=? ORDER BY n DESC LIMIT 1", task, sum).Scan(&n) == nil {
		return fmt.Sprintf("成品第 %d 版", n)
	}
	var round int
	var input string
	rows, err := q.QueryContext(ctx, "SELECT round,input_version FROM team_step WHERE task_id=? AND kind=? ORDER BY id", task, StepRecheck)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			if rows.Scan(&round, &input) == nil {
				from, d := stepFrom(&Step{Input: input})
				if d == sum {
					var k int
					if q.QueryRowContext(ctx, "SELECT round FROM team_step WHERE id=? AND kind=?", from, StepFix).Scan(&k) == nil {
						return fmt.Sprintf("修复第 %d 轮", k)
					}
				}
			}
		}
	}
	return "版本 " + short(sum)
}

// AssessCheck is one check of the latest version as the assessment counts
// it.
type AssessCheck struct {
	Item    string `json:"item"`
	Result  string `json:"result"`
	Record  string `json:"record"`
	Version string `json:"version"` // where the result comes from
	Self    bool   `json:"self,omitempty"`
	Manual  bool   `json:"manual,omitempty"`
	Carried string `json:"carried,omitempty"` // the reason an older result still holds
	Note    string `json:"note,omitempty"`
	// Waiting: a 缺条件 problem holds it (补验).
	Waiting bool `json:"waiting,omitempty"`
}

// Round is one fix round with its recheck, for the page.
type Round struct {
	N         int      `json:"n"`
	Fix       int64    `json:"fix"`
	Member    string   `json:"member"`
	Session   string   `json:"session,omitempty"`
	Verdict   string   `json:"verdict"`
	Summary   []string `json:"summary"`
	Important string   `json:"important,omitempty"`
	Copy      string   `json:"copy,omitempty"`
	Report    string   `json:"report,omitempty"`
	SelfTest  []Check  `json:"self_test"`
	Recheck   int64    `json:"recheck,omitempty"`
	Reviewer  string   `json:"reviewer,omitempty"`
	Self      bool     `json:"self"`
	Result    []Check  `json:"result"`
	Passed    bool     `json:"passed"`
}

// Assessment is the release assessment of a need, from the evidence of
// its latest version. Verdict: release (建议上线), hold (暂缓上线), decide
// (需要决定) or "" while a step of the loop runs.
type Assessment struct {
	Verdict string `json:"verdict"`
	Label   string `json:"label"`
	Head    string `json:"head"`
	Reason  string `json:"reason"`
	Next    string `json:"next"`
	Owner   string `json:"owner,omitempty"`
	// The version assessed and the version the owner experienced, and the
	// files that differ between their copies.
	Target          string        `json:"target"`
	TargetName      string        `json:"target_name"`
	Experienced     string        `json:"experienced"`
	ExperiencedName string        `json:"experienced_name"`
	Diff            []string      `json:"diff"`
	Checks          []AssessCheck `json:"checks"`
	Measured        int           `json:"measured"`
	Total           int           `json:"total"`
	Blockers        []string      `json:"blockers"`
	Missing         []string      `json:"missing"`
	Uncovered       []string      `json:"uncovered"`
	Issues          []Issue       `json:"issues"`
	Problems        []Problem     `json:"problems"` // each problem once, with its status now
	Rounds          []Round       `json:"rounds"`
	MaxRounds       int           `json:"max_rounds"`
	Stop            *Stop         `json:"stop,omitempty"`
	Step            int64         `json:"step"` // the step the page acts on
	StepKind        string        `json:"step_kind"`
	Metered         bool          `json:"metered"`
}

// Assess computes the assessment of a need's latest test loop (nil before
// a test step).
func Assess(ctx context.Context, q querier, w *Work, handoff string) (*Assessment, error) {
	if w.SourceKind != "need" || handoff == "" {
		return nil, nil
	}
	if solo(w) {
		return assessSolo(ctx, q, w, handoff)
	}
	chain, err := chainOf(ctx, q, w.ID)
	if err != nil || len(chain) == 0 {
		return nil, err
	}
	a := &Assessment{MaxRounds: MaxFixRounds, Checks: []AssessCheck{}, Blockers: []string{}, Missing: []string{}, Uncovered: []string{}, Rounds: []Round{}, Diff: []string{}}
	last := chain[len(chain)-1]
	a.Step, a.StepKind = last.ID, last.Kind
	if a.Issues, err = chainIssues(ctx, q, w.ID, chain); err != nil {
		return nil, err
	}
	stops, err := stopsOf(ctx, q, w.ID)
	if err != nil {
		return nil, err
	}
	a.Stop = stopIn(stops, chain)
	// The experienced version.
	n, sum := testOf(&Step{Input: chain[0].Input})
	a.Experienced, a.ExperiencedName = sum, fmt.Sprintf("成品第 %d 版", n)
	var expCopy string
	_ = q.QueryRowContext(ctx, "SELECT copy FROM team_product WHERE task_id=? AND n=? AND digest=?", w.ID, n, sum).Scan(&expCopy)
	// The checks, version by version.
	byItem := map[string]int{}
	var target loopStep
	fixer := map[int64]int64{} // recheck id → fixer member
	for _, s := range chain {
		if s.Kind == StepFix {
			r := Round{N: s.Round, Fix: s.ID, Member: s.Member.Name, Session: s.Session, Summary: []string{}, SelfTest: []Check{}, Result: []Check{}}
			if b := readReport(handoff, s); b != nil {
				fr := parseFix(string(b))
				r.Verdict, r.Summary, r.Important = fr.verdict, fr.summary, fr.important
				r.SelfTest, _, _ = ParseEvidence(string(b))
				r.Report = filepath.Join(handoff, s.Report)
			}
			if rel, ok := snapshotOf(handoff, stepWork(w, &Step{ID: s.ID, Kind: s.Kind, Round: s.Round, Input: s.Input})); ok {
				r.Copy = filepath.Join(handoff, rel)
			}
			a.Rounds = append(a.Rounds, r)
			continue
		}
		b := readReport(handoff, s)
		if b == nil {
			continue
		}
		target = s
		checks, _, _ := ParseEvidence(string(b))
		if _, err := manualChecks(ctx, q, w.ID, s.ID, checks); err != nil {
			return nil, err
		}
		ver := versionName(ctx, q, w.ID, versionOf(&Step{Kind: s.Kind, Input: s.Input}))
		self := false
		if s.Kind == StepRecheck {
			from, _ := stepFrom(&Step{Input: s.Input})
			for i := range a.Rounds {
				if a.Rounds[i].Fix == from {
					rr := &a.Rounds[i]
					rr.Recheck, rr.Reviewer = s.ID, s.Member.Name
					var fm int64
					for _, c := range chain {
						if c.ID == from {
							fm = c.MemberID
						}
					}
					fixer[s.ID] = fm
					self = fm == s.MemberID
					rr.Self, rr.Result = self, checks
					rr.Passed = len(checks) > 0
					for _, c := range checks {
						rr.Passed = rr.Passed && c.Result == Measured
					}
				}
			}
			scope, fix, same, err := scopeOf(ctx, q, w.ID, &Step{Input: s.Input})
			if err != nil {
				return nil, err
			}
			_ = scope
			if fix != nil && !same {
				// A new version: the results before it hold only when
				// carried with a reason.
				carried := map[string]Carried{}
				for _, c := range parseCarried(string(b)) {
					carried[c.Item] = c
				}
				for i := range a.Checks {
					c := &a.Checks[i]
					cr, ok := carried[c.Item]
					switch {
					case ok && cr.Reason != "":
						c.Carried, c.Note = cr.Reason, "沿用"+orWord(cr.From, c.Version)+"的结果"
					case ok:
						c.Result, c.Note, c.Carried, c.Manual = Unverified, "写了沿用但缺不受影响的理由，不能沿用", "", false
					default:
						// An older version's result (and evidence handed in
						// for it) does not hold for the new one.
						c.Result, c.Note, c.Carried, c.Manual = Unverified, "版本变了，没有重新核对，也没有写明沿用理由", "", false
					}
				}
			}
		}
		for _, c := range checks {
			ac := AssessCheck{Item: c.Item, Result: c.Result, Record: c.Record, Version: ver, Self: self, Manual: c.Manual}
			if i, ok := byItem[c.Item]; ok {
				a.Checks[i] = ac
			} else {
				byItem[c.Item] = len(a.Checks)
				a.Checks = append(a.Checks, ac)
			}
		}
	}
	if target.ID == 0 {
		a.Label, a.Head, a.Reason = "测试中", "质量成员正在测试", "先按验收依据列检查清单，再看研发自测；每项分实测通过、失败、仅模拟和未测。原验收会话只读。"
		return a, nil
	}
	a.Target = versionOf(&Step{Kind: target.Kind, Input: target.Input})
	a.TargetName = versionName(ctx, q, w.ID, a.Target)
	if a.Target != a.Experienced && expCopy != "" {
		if rel, ok := snapshotOf(handoff, stepWork(w, &Step{ID: target.ID, Kind: target.Kind, Round: target.Round, Input: target.Input})); ok {
			a.Diff = copyDiff(handoff, expCopy, rel)
		}
	}
	var lastTool string
	for _, s := range chain {
		if s.Kind == StepFix {
			lastTool = s.Member.Tool
		}
	}
	a.Metered = lastTool == "" || lastTool == "kiro"
	// Open problems of the latest check step (a fix problem solved by a
	// later recheck is not open: it is not in the later report).
	targetIssues := []Issue{}
	for _, is := range a.Issues {
		if is.Step == target.ID {
			targetIssues = append(targetIssues, is)
		}
	}
	markStaleDecides(a, chain, target)
	a.Problems = problemStates(a, chain, target)
	waiting := map[string]bool{}
	var decideOpen, fixOpen, devOpen, missingOpen []Issue
	for _, is := range a.Issues {
		if is.Kind == "decide" && is.Choice == "" && !is.Stale {
			decideOpen = append(decideOpen, is)
		}
	}
	for _, is := range targetIssues {
		switch is.Kind {
		case "fix":
			fixOpen = append(fixOpen, is)
		case "dev":
			devOpen = append(devOpen, is)
		case "missing":
			missingOpen = append(missingOpen, is)
			for _, c := range is.Checks {
				waiting[c] = true
			}
		}
	}
	failed, notMeasured := 0, 0
	for i := range a.Checks {
		c := &a.Checks[i]
		c.Waiting = waiting[c.Item]
		a.Total++
		switch {
		case c.Result == Failed:
			failed++
		case c.Result == Measured && !c.Manual:
			a.Measured++
		default:
			notMeasured++
			if c.Manual {
				a.Missing = append(a.Missing, c.Item+"（你手动提交的证据，不自动算实测通过）")
			} else {
				a.Missing = append(a.Missing, c.Item+"（"+ResultNames[c.Result]+"）")
			}
			if c.Result == Unverified || c.Result == Unknown {
				a.Uncovered = append(a.Uncovered, c.Item)
			}
		}
	}
	a.Uncovered = append(a.Uncovered, "生产环境与正式发布（本阶段到上线建议为止）")
	// The copy assessed must still be what was tested.
	if rel, ok := snapshotOf(handoff, stepWork(w, &Step{ID: target.ID, Kind: target.Kind, Round: target.Round, Input: target.Input})); ok {
		if _, now, ok := changesOf(handoff, rel); !ok || now != a.Target {
			a.Blockers = append(a.Blockers, "评估版本的副本在测试后改过，和测试的版本对不上")
		}
	} else {
		a.Blockers = append(a.Blockers, "找不到评估版本的副本，版本没法核对")
	}
	for _, is := range fixOpen {
		a.Blockers = append(a.Blockers, "问题 "+is.Code+"「"+is.Title+"」还没修好")
	}
	for _, is := range devOpen {
		a.Blockers = append(a.Blockers, "问题 "+is.Code+"「"+is.Title+"」要交研发处理")
	}
	if failed > 0 {
		a.Blockers = append(a.Blockers, fmt.Sprintf("%d 项检查失败", failed))
	}
	if target.Verdict == "退回" {
		a.Blockers = append(a.Blockers, "质量成员的结论是「退回」")
	}
	if b := readReport(handoff, target); b != nil && reportFields(string(b))["结论"] == "退回" && len(a.Blockers) == 0 {
		a.Blockers = append(a.Blockers, "质量成员的结论是「退回」")
	}
	a.Verdict, a.Label = verdictOf2(w, a, last, target, decideOpen, missingOpen, notMeasured)
	if a.Verdict == "decide" && (a.Label == "需要补验" || a.Label == "需要决定") && lastRoundFixed(a) {
		// 02A: the fix closed its problem; what is still missing comes next.
		r := a.Rounds[len(a.Rounds)-1]
		who := "独立复验"
		if r.Self {
			who = "修复者自测"
		}
		a.Label, a.Head = "复验通过", "问题已修复，相关用例通过（"+who+"）"
		a.Reason = strings.Join(r.Summary, "；") + "。还缺：" + strings.Join(a.Missing, "、") + "。"
	}
	return a, nil
}

// markStaleDecides marks the decide problems the owner has not chosen on
// that the latest report no longer lists. A report lists a decide problem
// again each round while it stands (T-1: the same question five rounds in
// a row), so only the latest test's problems are open: those of the
// target step, and those of the full test a fix and its rechecks came
// from (a recheck only retests what the fix touched). Older ones stayed
// open for ever, came first in the list and hid the question being asked.
func markStaleDecides(a *Assessment, chain []loopStep, target loopStep) {
	live := map[int64]bool{target.ID: true}
	for i := len(chain) - 1; i >= 0; i-- {
		if chain[i].ID <= target.ID && chain[i].Kind == StepTest {
			live[chain[i].ID] = true
			break
		}
	}
	for i := range a.Issues {
		if is := &a.Issues[i]; is.Kind == "decide" && is.Choice == "" && !live[is.Step] {
			is.Stale = true
		}
	}
}

// openDecides are the decide problems of a still waiting for a choice.
func openDecides(a *Assessment) []Issue {
	out := []Issue{}
	for _, is := range a.Issues {
		if is.Kind == "decide" && is.Choice == "" && !is.Stale {
			out = append(out, is)
		}
	}
	return out
}

func orWord(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// verdictOf2 is the assessment's single recommendation with its words.
func verdictOf2(w *Work, a *Assessment, last, target loopStep, decideOpen, missingOpen []Issue, notMeasured int) (string, string) {
	running := w.State != "pending" || last.ID != target.ID
	if a.Stop != nil && a.Stop.Step == last.ID {
		running = false
	}
	if running && a.Stop == nil {
		switch last.Kind {
		case StepFix:
			a.Head = fmt.Sprintf("正在做第 %d 轮隔离修复", last.Round)
			a.Reason = "只改本轮修复副本，原测试报告和证据保持不变。"
			return "", "修复中"
		case StepRecheck:
			a.Head, a.Reason = "正在复验受影响的检查项", "复验的是修复副本这一版，其他检查项的结果保留。"
			return "", "复验中"
		}
		a.Head, a.Reason = "正在测试", "质量成员先按验收依据列检查清单，再看研发自测。"
		return "", "测试中"
	}
	switch {
	case a.Stop != nil && a.Stop.Code == "reviewer":
		a.Head, a.Reason, a.Next, a.Owner = "复核挂起：缺一位没参与修改的质量成员", a.Stop.Text, "在「成员与会话」里添加一位质量成员后点「重新核对」，或交研发处理。", "你"
		return "hold", "暂缓上线"
	case a.Stop != nil && a.Stop.Code == "isolation":
		a.Head, a.Reason, a.Next, a.Owner = "执行器隔离未验证，交研发处理", a.Stop.Text, "点「交给研发处理」，或在「连接」里完成真实运行检查后点「重新核对」。", "研发"
		return "hold", "暂缓上线"
	case a.Stop != nil:
		a.Head = "已停止自动修复，建议转给研发"
		a.Reason, a.Next, a.Owner = a.Stop.Text+"每一轮的失败证据和修复副本都保留着。", "点「交给研发处理」：研发在原需求下出新版，带上每一轮的证据。", "研发"
		a.Blockers = append(a.Blockers, StopNames[a.Stop.Code])
		return "hold", "暂缓上线"
	case len(a.Blockers) > 0:
		a.Head = "暂缓上线：" + a.Blockers[0]
		a.Reason, a.Next, a.Owner = strings.Join(a.Blockers, "；")+"。", "交给研发处理，研发出新版后重新体验和测试。", "研发"
		return "hold", "暂缓上线"
	case len(decideOpen) > 0:
		is := decideOpen[0]
		a.Head = is.Title
		a.Reason = "这个问题要你决定，团队已暂停相关修改；与它无关的检查照常进行。"
		if is.Advice != "" {
			a.Reason += "质量成员的建议：" + is.Advice
		}
		a.Next, a.Owner = "选一个选项。你的选择只写进验收要求，不改系统权限；确认后交研发出新版，再由独立成员复核。", "你"
		return "decide", "等你决定"
	case len(missingOpen) > 0:
		a.Head = fmt.Sprintf("建议暂缓 · 还缺 %d 项关键实测", len(a.Missing))
		a.Reason = "缺条件的检查项暂停，其他检查项照常完成：" + strings.Join(a.Missing, "、") + "。模拟结果不计入实测通过。"
		a.Next, a.Owner = "安排补验：在隔离环境补验（推荐），或你来提交实测证据。只补验同一版本的缺项。", "质量成员"
		return "decide", "需要补验"
	case notMeasured > 0:
		a.Head = fmt.Sprintf("需要决定：还缺 %d 项关键实测", notMeasured)
		a.Reason = strings.Join(a.Missing, "、") + "。模拟结果、手动证据和接受风险都不算实测通过。"
		a.Next, a.Owner = "安排补验，或交研发处理。", "你"
		return "decide", "需要决定"
	}
	a.Head = fmt.Sprintf("建议上线 · %d 项实测全部通过", a.Measured)
	a.Reason = "版本可核对，关键实测齐全，阻塞清零，必要的复核已完成。这只是建议：当前版本尚未合并或发布，发布需要你另行授权。"
	a.Next = "在「准备发布」里选已验收的提交生成发布计划，由你批准后才会合并和部署。"
	if target.Kind == StepRecheck {
		return "release", "评估完成"
	}
	return "release", "评估完成"
}

// copyDiff are the files that differ between two copies of the same
// export (relative to the handoff folder).
func copyDiff(handoff, a, b string) []string {
	sa, sb := copySums(handoff, a), copySums(handoff, b)
	var out []string
	for name, s := range sb {
		if old, ok := sa[name]; !ok {
			out = append(out, "新增 "+name)
		} else if old != s {
			out = append(out, "修改 "+name)
		}
	}
	for name := range sa {
		if _, ok := sb[name]; !ok {
			out = append(out, "删除 "+name)
		}
	}
	sort.Strings(out)
	if len(out) > 50 {
		out = out[:50]
	}
	return out
}

func copySums(handoff, rel string) map[string]string {
	out := map[string]string{}
	root := filepath.Join(handoff, rel)
	_ = walkCopy(root, func(name string) {
		if s, _, err := streamSum(root, name, maxSnapshotBytes); err == nil {
			out[name] = s
		}
	})
	return out
}

// loopLabel is how the console names the state of a need at a step of the
// loop when its assessment is not read (the list).
func loopLabel(w *Work) string {
	switch w.Step.Kind {
	case StepFix:
		switch w.State {
		case "ready":
			if w.Step.Attempt != nil && w.Step.Attempt.Mode == "manual" {
				return "待你发送"
			}
			return "等修复开始"
		case "running", "waiting", "review":
			return "修复中"
		case "unclear", "pending":
			return "暂缓上线"
		}
	case StepRecheck:
		switch w.State {
		case "ready":
			if w.Step.Attempt != nil && w.Step.Attempt.Mode == "manual" {
				return "待你发送"
			}
			return "等复验开始"
		case "running", "waiting", "review":
			return "复验中"
		case "unclear":
			return "暂缓上线"
		case "pending":
			return "复验有结论"
		}
	}
	return stateNames[w.State]
}

// walkCopy calls f with each regular file of a copy (relative to root),
// skipping folders that are not delivered content.
func walkCopy(root string, f func(name string)) error {
	files := 0
	return filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.IsDir() {
			if path != root && skipDir(e.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if files++; files > maxSnapshotFiles || !e.Type().IsRegular() {
			return nil
		}
		name, _ := filepath.Rel(root, path)
		f(name)
		return nil
	})
}

// IsLoopStep reports whether kind is a step of the test loop (the test,
// a fix or a recheck).
func IsLoopStep(kind string) bool { return checkKind(kind) || kind == StepFix }

// Problem is one problem of the loop with its current status.
type Problem struct {
	Code   string   `json:"code"`
	Title  string   `json:"title"`
	Kind   string   `json:"kind"`
	Checks []string `json:"checks"`
	Repro  string   `json:"repro"`
	Status string   `json:"status"`
	// Tone: ok (closed), wa (waits for someone), bad (still open).
	Tone string `json:"tone"`
	// Times is how many check reports listed it.
	Times int `json:"times"`
}

// problemStates is each problem of the chain once, by code, as it stands
// at the latest check step (target): one the latest report still lists is
// open; one a later report no longer lists was closed by the fix round in
// between (or the supplement).
func problemStates(a *Assessment, chain []loopStep, target loopStep) []Problem {
	round := map[int64]int{} // check step → the fix round it rechecked
	byID := map[int64]loopStep{}
	for _, s := range chain {
		byID[s.ID] = s
	}
	for _, s := range chain {
		if s.Kind == StepRecheck {
			from, _ := stepFrom(&Step{Input: s.Input})
			if f, ok := byID[from]; ok && f.Kind == StepFix {
				round[s.ID] = f.Round
			}
		}
	}
	order := []string{}
	last := map[string]Issue{}
	times := map[string]int{}
	for _, is := range a.Issues {
		if _, ok := last[is.Code]; !ok {
			order = append(order, is.Code)
		}
		last[is.Code] = is
		times[is.Code]++
	}
	out := []Problem{}
	for _, code := range order {
		is := last[code]
		p := Problem{Code: is.Code, Title: is.Title, Kind: is.Kind, Checks: is.Checks, Repro: is.Repro, Times: times[code]}
		// Closed only when a later report no longer lists it and every
		// check it affects passes, measured, on the latest version (a
		// report that simply did not retest it does not close it).
		open := is.Step == target.ID || !measuredNow(a, is.Checks)
		switch {
		case is.Kind == "decide" && is.Choice != "" && is.Handed != 0:
			p.Status, p.Tone = "已决定「"+is.Choice+"」 · 已交研发", "ok"
		case is.Kind == "decide" && is.Choice != "":
			p.Status, p.Tone = "已决定「"+is.Choice+"」 · 等交研发", "wa"
		case is.Kind == "decide" && is.Stale:
			p.Status, p.Tone = "已关闭", "ok"
		case is.Kind == "decide":
			p.Status, p.Tone = "等你决定", "wa"
		case !open && is.Kind == "fix":
			n := 0
			for _, s := range chain {
				if s.ID > is.Step && checkKind(s.Kind) && s.ID <= target.ID {
					if r, ok := round[s.ID]; ok {
						n = r
						break
					}
				}
			}
			p.Status, p.Tone = fmt.Sprintf("已修复 · 第 %d 轮", n), "ok"
			if n == 0 {
				p.Status = "已修复"
			}
		case !open && is.Kind == "missing":
			p.Status, p.Tone = "已补验", "ok"
		case !open:
			p.Status, p.Tone = "已关闭", "ok"
		case is.Kind == "fix" && a.Stop != nil && !a.Stop.Held:
			p.Status, p.Tone = fmt.Sprintf("未修复 · 已修 %d 轮，转给研发", len(a.Rounds)), "bad"
		case is.Kind == "fix" && a.Stop != nil:
			p.Status, p.Tone = "待修复 · "+StopNames[a.Stop.Code], "bad"
		case is.Kind == "fix" && times[code] > 1:
			p.Status, p.Tone = fmt.Sprintf("仍未修好 · 第 %d 轮后", len(a.Rounds)), "bad"
		case is.Kind == "fix":
			p.Status, p.Tone = "待修复", "bad"
		case is.Kind == "missing":
			p.Status, p.Tone = "等补验", "wa"
		default:
			p.Status, p.Tone = "交研发处理", "bad"
		}
		out = append(out, p)
	}
	return out
}

// measuredNow reports whether every check of items passes, measured (not
// by hand), on the latest version.
func measuredNow(a *Assessment, items []string) bool {
	for _, it := range items {
		ok := false
		for _, c := range a.Checks {
			if c.Item == it {
				ok = c.Result == Measured && !c.Manual
			}
		}
		if !ok {
			return false
		}
	}
	return true
}
