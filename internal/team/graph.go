package team

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// 任务图 (team-v10 10b ②③): a need as the steps of its flow, who does each
// and how far it got, with the test ↔ fix loop beside the test. Computed
// from the records only; no model is called.

// Graph node states.
const (
	NodeDone = "done"
	NodeRun  = "run"
	NodeWait = "wait"
	NodeTodo = "todo"
	NodeBad  = "bad"
	NodeSkip = "skip"
)

// GraphStep is one step of a node as the side panel lists it.
type GraphStep struct {
	ID       int64   `json:"id"`
	Round    int     `json:"round"`
	MemberID int64   `json:"member_id"`
	Member   string  `json:"member"`
	Tool     string  `json:"tool"`
	State    string  `json:"state"` // the node states, for this step
	Result   string  `json:"result"`
	Started  int64   `json:"started,omitempty"`
	Ended    int64   `json:"ended,omitempty"`
	Credits  float64 `json:"credits,omitempty"`
	Attempts int     `json:"attempts"`
	// Doing is what its running dispatch last said it does.
	Doing string `json:"doing,omitempty"`
}

// GraphNode is one step of the flow.
type GraphNode struct {
	Key   string      `json:"key"`
	Name  string      `json:"name"`
	State string      `json:"state"`
	Who   string      `json:"who"`
	Line  string      `json:"line"`
	Gate  bool        `json:"gate,omitempty"` // the owner looks here (关口)
	Side  bool        `json:"side,omitempty"` // drawn beside the node before it (修复)
	Steps []GraphStep `json:"steps"`
}

// TaskGraph is a need's 任务图. Loop names the test ↔ fix arrows.
type TaskGraph struct {
	Nodes []GraphNode `json:"nodes"`
	Loop  [2]string   `json:"loop"`
	// Current is the node to show first: the one running or waiting, or
	// the last one done.
	Current string `json:"current"`
}

// graphStep is a step row with what its attempts and runs add up to.
type graphStep struct {
	GraphStep
	kind, input, decision string
	issues                int
}

// GraphOf is the 任务图 of w (a need with its detail: assessment and
// releases read), nil for anything else.
func GraphOf(ctx context.Context, q querier, w *Work) (*TaskGraph, error) {
	if w.SourceKind != "need" {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT s.id,s.kind,s.round,s.input_version,s.state,s.member_id,s.member,
 (SELECT COUNT(*) FROM team_attempt a WHERE a.step_id=s.id),
 COALESCE((SELECT MIN(NULLIF(u.started_at,0)) FROM team_run u JOIN team_attempt a ON a.id=u.attempt_id WHERE a.step_id=s.id),0),
 COALESCE((SELECT MAX(u.ended_at) FROM team_run u JOIN team_attempt a ON a.id=u.attempt_id WHERE a.step_id=s.id),0),
 COALESCE((SELECT SUM(u.credits) FROM team_run u JOIN team_attempt a ON a.id=u.attempt_id WHERE a.step_id=s.id),0),
 COALESCE((SELECT u.last_step FROM team_run u JOIN team_attempt a ON a.id=u.attempt_id WHERE a.step_id=s.id AND u.state IN ('recorded','sent') ORDER BY u.id DESC LIMIT 1),''),
 COALESCE((SELECT MIN(a.created_at) FROM team_attempt a WHERE a.step_id=s.id),0),
 COALESCE((SELECT d.kind FROM team_decision d WHERE d.step_id=s.id),''),
 (SELECT COUNT(*) FROM team_issue i WHERE i.step_id=s.id)
 FROM team_step s WHERE s.task_id=? ORDER BY s.id`, w.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var steps []graphStep
	for rows.Next() {
		var s graphStep
		var snap, state string
		var created int64
		if err := rows.Scan(&s.ID, &s.kind, &s.Round, &s.input, &state, &s.MemberID, &snap, &s.Attempts, &s.Started, &s.Ended, &s.Credits, &s.Doing, &created, &s.decision, &s.issues); err != nil {
			return nil, err
		}
		var m Member
		_ = json.Unmarshal([]byte(snap), &m)
		s.Member, s.Tool = m.Name, Assistant(m.Tool, m.Model)
		if s.Started == 0 {
			s.Started = created
		}
		s.Doing = clipRunes(oneLine(s.Doing), 120)
		s.State, s.Result = stepWords(w, s.ID, s.kind, state, s.decision, s.issues)
		steps = append(steps, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	g, err := GatesOf(ctx, q, w.TeamID)
	if err != nil {
		return nil, err
	}
	flow := needFlowOr(w.NeedFlow)
	byKey := map[string][]graphStep{}
	for _, s := range steps {
		k := map[string]string{StepDevelop: "develop", StepTest: "test", StepRecheck: "test", StepFix: "fix"}[s.kind]
		if s.kind == StepDesign {
			k = "design"
			if strings.HasPrefix(s.input, "plan-v") {
				k = "plan"
			}
		}
		byKey[k] = append(byKey[k], s)
	}
	type def struct {
		key, name string
		gate      bool
	}
	var defs []def
	switch flow {
	case NeedResearch:
		defs = []def{{"develop", "调研出报告", false}, {"look", "你看结论", true}}
	case NeedSolo:
		defs = []def{{"develop", "做完自测", false}, {"look", "你看结果", true}, {"assess", "评估", false}, {"release", "合进 main", g.Release}}
	case NeedSmall, NeedFix:
		dev, test := "开发", "测试"
		if flow == NeedFix {
			dev, test = "复现和修", "复验"
		}
		defs = []def{{"develop", dev, false}, {"test", test, false}, {"fix", "修复", false}, {"assess", "评估", false}, {"release", "发布", g.Release}}
	default:
		defs = []def{{"plan", "方案", true}, {"design", "设计稿", true}, {"develop", "开发", false}, {"look", "体验", true}, {"test", "测试", false}, {"fix", "修复", false}, {"assess", "评估", false}, {"release", "发布", g.Release}}
	}
	var cur string
	if w.Step != nil {
		for k, ss := range byKey {
			for _, s := range ss {
				if s.ID == w.Step.ID {
					cur = k
				}
			}
		}
	}
	out := &TaskGraph{Nodes: []GraphNode{}}
	passed := false // the owner passed a product version (体验, 你看结果)
	for _, s := range byKey["develop"] {
		passed = passed || s.decision == "approve"
	}
	for _, d := range defs {
		n := GraphNode{Key: d.key, Name: d.name, Gate: d.gate, Side: d.key == "fix", Steps: []GraphStep{}}
		for _, s := range byKey[d.key] {
			n.Steps = append(n.Steps, s.GraphStep)
		}
		if len(n.Steps) > 0 {
			last := n.Steps[len(n.Steps)-1]
			n.Who = last.Member
			if last.Tool != "" {
				n.Who += " · " + last.Tool
			}
		}
		switch d.key {
		case "look":
			n.Who = "你"
			n.State, n.Line = lookNode(w, cur, passed, flow)
		case "assess":
			n.State, n.Line = assessNode(w)
			if a := w.Assessment; a != nil && n.State != NodeTodo {
				n.Who = "AgentRelay 按证据算"
			}
		case "release":
			n.Who = "你"
			if !g.Release {
				n.Who = "AgentRelay"
			}
			n.State, n.Line = releaseNode(w, g.Release)
		default:
			n.State, n.Line = stepNode(w, d.key, cur, n.Steps, g)
			if d.key == "fix" && len(n.Steps) == 0 {
				continue // no fix round: nothing beside the test
			}
		}
		out.Nodes = append(out.Nodes, n)
	}
	if fixes := len(byKey["fix"]); fixes > 0 {
		problems := 0
		for _, s := range byKey["test"] {
			if s.kind == StepTest {
				problems += s.issues
			}
		}
		out.Loop = [2]string{fmt.Sprintf("测出 %d 个问题", problems), fmt.Sprintf("修了 %d 轮，再测", fixes)}
		if problems == 0 {
			out.Loop[0] = "测出问题"
		}
	}
	for _, n := range out.Nodes {
		if n.State == NodeRun || n.State == NodeWait || n.State == NodeBad {
			out.Current = n.Key
		}
	}
	if out.Current == "" {
		for _, n := range out.Nodes {
			if n.State == NodeDone {
				out.Current = n.Key
			}
		}
	}
	if out.Current == "" && len(out.Nodes) > 0 {
		out.Current = out.Nodes[0].Key
	}
	return out, nil
}

// stepWords are a step's state and its result in a few words.
func stepWords(w *Work, id int64, kind, state, decision string, issues int) (string, string) {
	current := w.Step != nil && w.Step.ID == id
	if current {
		switch w.State {
		case "running", "waiting":
			return NodeRun, "在做"
		case "ready", "review", "draft":
			return NodeRun, "排队等开始"
		case "paused":
			return NodeWait, "暂停了"
		case "unclear":
			return NodeBad, "结果不明，要你看一下"
		case "cancelled":
			return NodeBad, "取消了"
		}
	}
	if state == "stopped" {
		return NodeBad, "停下了"
	}
	if state != "reported" {
		return NodeTodo, "还没交"
	}
	switch kind {
	case StepDesign, StepDevelop:
		switch decision {
		case "approve":
			return NodeDone, "你通过了"
		case "revise":
			return NodeDone, "你提了修改"
		case "redesign", "handoff":
			return NodeDone, "交回重做"
		case "answer":
			return NodeDone, "你回答了问题"
		}
		if current && w.State == "pending" && (kind == StepDesign || direct(w) && !alone(w)) {
			return NodeWait, "交了，等你看" // a develop step of 新功能, 一个人干: 体验, 你看结果 waits
		}
		return NodeDone, "交了"
	case StepFix:
		return NodeDone, "交了修复说明"
	}
	if issues > 0 {
		return NodeDone, fmt.Sprintf("测出 %d 个问题", issues)
	}
	return NodeDone, "没测出问题"
}

// stepNode is the state and line of a node made of steps.
func stepNode(w *Work, key, cur string, steps []GraphStep, g Gates) (string, string) {
	if len(steps) == 0 {
		if key == "plan" && (!g.Plan || cur != "") {
			return NodeSkip, "方案这一关没开，直接画设计稿"
		}
		return NodeTodo, map[string]string{"plan": "做什么、不做什么、交互流程", "design": "照方案画静态稿", "develop": "在独立副本里做，自测", "test": "做完自动开始"}[key]
	}
	last := steps[len(steps)-1]
	round := fmt.Sprintf("第 %d 版", last.Round)
	if key == "test" || key == "fix" {
		round = fmt.Sprintf("第 %d 轮", len(steps))
	}
	if key == cur {
		switch last.State {
		case NodeRun:
			if last.Result == "在做" && last.Started > 0 {
				return NodeRun, round + " · 已做 " + since(time.Now(), last.Started)
			}
			return NodeRun, round + " · " + last.Result
		case NodeWait, NodeBad:
			return last.State, round + " · " + last.Result
		}
		if w.State == "pending" && (key == "plan" || key == "design") {
			return NodeWait, round + " · 等你看"
		}
		if w.State == "pending" && key == "develop" && direct(w) && !alone(w) {
			return NodeWait, round + " · " + last.Result + "，等你处理"
		}
	}
	line := round + " · " + last.Result
	if last.Ended > 0 {
		line = time.UnixMilli(last.Ended).Format("01-02 15:04") + " · " + line
	}
	if n := len(steps); n > 1 && key != "test" && key != "fix" {
		line += fmt.Sprintf(" · 共 %d 版", n)
	}
	return NodeDone, line
}

// lookNode is 体验 (新功能) or 你看结果 (一个人干).
func lookNode(w *Work, cur string, passed bool, flow string) (string, string) {
	switch {
	case passed:
		return NodeDone, "你通过了"
	case cur == "develop" && w.State == "pending" && flow == NeedResearch:
		return NodeWait, "报告交了，等你看结论"
	case cur == "develop" && w.State == "pending":
		return NodeWait, "研发交了，等你看"
	}
	if flow == NeedResearch {
		return NodeTodo, "只读，你看结论，不合进 main"
	}
	if flow == NeedSolo {
		return NodeTodo, "没有单独验收，你同意了才往下"
	}
	return NodeTodo, "研发交了给你看"
}

// assessNode is the release assessment of the latest version.
func assessNode(w *Work) (string, string) {
	a := w.Assessment
	if a == nil || a.Verdict == "" {
		if solo(w) {
			return NodeTodo, "你同意后按研发自测算"
		}
		return NodeTodo, "测完自动算"
	}
	if len(w.Releases) > 0 {
		return NodeDone, a.Label
	}
	if w.State == "pending" || w.State == "unclear" {
		if a.Verdict == "hold" {
			return NodeBad, a.Label + " · " + clipRunes(a.Head, 40)
		}
		return NodeWait, a.Label + " · " + clipRunes(a.Head, 40)
	}
	return NodeDone, a.Label
}

// releaseNode is the latest release plan of the need.
func releaseNode(w *Work, gate bool) (string, string) {
	if len(w.Releases) == 0 {
		if gate {
			return NodeTodo, "合进 main，你点了才做"
		}
		return NodeTodo, "评估通过后自动合进 main"
	}
	r := w.Releases[0]
	switch r.State {
	case "live", "rolled_back":
		return NodeDone, r.Label
	case "plan", "reconfirm", "manual", "paused", "unclear":
		return NodeWait, r.Label
	case "failed", "verify_failed", "blocked":
		return NodeBad, r.Label
	case "void", "cancelled":
		return NodeTodo, r.Label
	}
	return NodeRun, r.Label
}

// since is how long ago at was, in minutes or hours.
func since(now time.Time, at int64) string {
	d := now.Sub(time.UnixMilli(at))
	switch {
	case d < time.Minute:
		return "不到 1 分钟"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	return fmt.Sprintf("%.1f 小时", d.Hours())
}
