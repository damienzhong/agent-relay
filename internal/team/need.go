package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Needs (P2.3.2): the owner writes one sentence, the product member turns
// it into a plan, acceptance points and static designs (design steps, one
// per version), the owner asks for changes, answers the product member's
// questions or approves one version, and only the approved version goes to
// the dev member, who works in an isolated copy of the project (a develop
// step). A need is a team_task (source_kind 'need') whose current step is
// its latest one. Deciding is shared by the phone and the console
// (team_decision, one per design version). Nothing here starts an AI: the
// team runner dispatches a ready auto attempt as for an acceptance.

// FlowNeed is the flow of a need's packages.
const FlowNeed = 3

// Step kinds of a need.
const (
	StepDesign  = "design"
	StepDevelop = "develop"
)

// NeedIntake is a need the owner hands to the team (交给 AI 团队).
type NeedIntake struct {
	TeamID   int64  `json:"team"`
	ModuleID int64  `json:"module"`
	MemberID int64  `json:"member"` // the member who takes it first: product (feature), dev (small, fix)
	Goal     string `json:"goal"`
	// Flow (v25): feature (default), small, fix or solo. small, fix and
	// solo start at the dev member with no design (design version 0). For
	// small and fix the owner's experience is passed by itself: dev → test
	// → release; for solo (一个人干) there is no tester: dev → the owner
	// looks → release, the developer's self-test is the evidence.
	Flow string `json:"flow,omitempty"`
	// Guess: the flow the console picked from the words (before the owner
	// changed it); kept so that a change made twice is remembered
	// (FlowPrefs). Anything but feature, small or fix is dropped.
	Guess string `json:"guess,omitempty"`
	// Manual: the owner starts each step in the IDE (only instructions).
	Manual bool `json:"manual"`
	// Models (v27 17a): the model and effort picked for this task's members,
	// by role, as the butler recommended them or the owner changed them;
	// only this task uses them (team_task.member_models).
	Models    map[string]RoleModel `json:"models,omitempty"`
	Draft     bool                 `json:"draft"`
	Request   string               `json:"request"`
	Materials []Material           `json:"materials"`
}

// needTitle is the first sentence of goal, short enough for a title.
func needTitle(goal string) string {
	t := oneLine(goal)
	if i := strings.IndexAny(t, "。！？!?；;"); i > 0 {
		t = t[:i]
	}
	t = strings.TrimSpace(strings.TrimRight(t, "，,、 "))
	if t == "" {
		t = "新需求"
	}
	return clipRunes(t, 30)
}

// CreateNeed records a need for the module's product member and, unless
// it is a draft, publishes the first design package. The same goal again
// (not cancelled) opens the original need.
func CreateNeed(ctx context.Context, db *sql.DB, env Env, n NeedIntake) (int64, bool, error) {
	if !requestRE.MatchString(n.Request) {
		return 0, false, Invalid("请求无效，请刷新页面后重试。")
	}
	if id, ok, err := requested(ctx, db, n.Request); ok || err != nil {
		return id, ok, err
	}
	n.Goal = strings.TrimSpace(strings.ReplaceAll(n.Goal, "\r\n", "\n"))
	if n.Goal == "" || utf8.RuneCountInString(n.Goal) > MaxGoal {
		return 0, false, Invalid(fmt.Sprintf("请写一句想让团队完成什么，最多 %d 个字。", MaxGoal))
	}
	if !printable(strings.NewReplacer("\n", " ", "\t", " ").Replace(n.Goal)) {
		return 0, false, Invalid("需求里有看不见的控制字符，请删掉后再试。")
	}
	if len(n.Materials) > maxMaterials {
		return 0, false, Invalid(fmt.Sprintf("附件最多 %d 个。", maxMaterials))
	}
	if err := env.Folder(); err != nil {
		return 0, false, err
	}
	for _, m := range n.Materials {
		if err := checkMaterial(env, n.Request, m); err != nil {
			return 0, false, err
		}
	}
	models, err := modelsJSON(n.Models)
	if err != nil {
		return 0, false, err
	}
	in := Intake{TeamID: n.TeamID, ModuleID: n.ModuleID, MemberID: n.MemberID, Title: needTitle(n.Goal), Source: "需求",
		Version: "sha256:" + digest([]byte(n.Goal)), Basis: clipRunes(oneLine(n.Goal), 200), Round: 1,
		Deliverables: []string{"方案与研发验收要点", "静态设计稿"}, Draft: n.Draft, Request: n.Request, Manual: n.Manual}
	if !label(in.Title) {
		in.Title = "新需求"
	}
	if n.Guess != NeedFeature && n.Guess != NeedSmall && n.Guess != NeedFix {
		n.Guess = ""
	}
	switch n.Flow {
	case "", NeedFeature:
	case NeedSmall, NeedFix, NeedSolo, NeedResearch:
		return createDirect(ctx, db, env, n, in, models)
	default:
		return 0, false, Invalid("请选新功能、小改动、修问题、一个人干或调研整理。")
	}
	g, err := GatesOf(ctx, db, n.TeamID)
	if err != nil {
		return 0, false, err
	}
	first := "design-v1"
	if g.Plan {
		first = "plan-v1"
	}
	t := newTask{in: in, kind: "digest", check: "pending", sourceKind: "need", goal: n.Goal, roundAuto: true, basisKey: n.Goal,
		materials: n.Materials, role: "product", stepKind: StepDesign, stepInput: first, flow: FlowNeed, needGuess: n.Guess, models: models}
	t.sum = digest([]byte(n.Goal))
	t.text = "提出需求「" + clipRunes(oneLine(n.Goal), 80) + "」，交给产品成员整理方案、研发验收要点和静态设计稿。批准设计之前不会开始研发"
	if g.Plan {
		t.text = "提出需求「" + clipRunes(oneLine(n.Goal), 80) + "」，交给产品成员先出方案（做什么、不做什么、交互流程）。你批准方案后才画设计稿，批准设计之前不会开始研发"
	}
	return create(ctx, db, env, t)
}

// Flows of a need (v25 15a).
const (
	NeedFeature = "feature"
	NeedSmall   = "small"
	NeedFix     = "fix"
	NeedSolo    = "solo"
	// NeedResearch (调研整理, v27 17a): a research member reads and
	// delivers a report; the owner reads its conclusion. Read-only: no
	// tester, nothing merged into main.
	NeedResearch = "research"
)

// NeedFlowNames are the flows in the owner's words.
var NeedFlowNames = map[string]string{NeedFeature: "新功能", NeedSmall: "小改动", NeedFix: "修问题", NeedSolo: "一个人干", NeedResearch: "调研整理", FlowAnswer: "管家直接答"}

func needFlowOr(f string) string {
	if f == "" {
		return NeedFeature
	}
	return f
}

// flowLine is the line of a phone card naming the need's flow.
func flowLine(w *Work) string { return "按「" + NeedFlowNames[needFlowOr(w.NeedFlow)] + "」走" }

// noDesign is what stands for the approved design of a need with none
// (design version 0 of a small change or a fix): the owner's words are
// what is checked. nil for any other need or version.
func noDesign(w *Work, version int) *Design {
	if version != 0 || !direct(w) {
		return nil
	}
	check := "做到用户说的：" + oneLine(w.Goal)
	if w.NeedFlow == NeedFix {
		check = "用户报的问题不再出现：" + oneLine(w.Goal)
	}
	if research(w) {
		return &Design{Version: 0, Kind: "design", Checks: []string{"回答用户问的：" + oneLine(w.Goal), "只读：没有改项目里的任何文件"}, Screens: []Screen{}, Points: []string{}, Decision: &Decision{Kind: "approve", Channel: "auto"}}
	}
	return &Design{Version: 0, Kind: "design", Checks: []string{check, "原来能用的功能没有被改坏"}, Screens: []Screen{}, Points: []string{}, Decision: &Decision{Kind: "approve", Channel: "auto"}}
}

// designWord is a report's 设计版本 line.
func designWord(w *Work, version int) string {
	if version == 0 && direct(w) {
		return "无"
	}
	return fmt.Sprintf("第 %d 版", version)
}

// direct: a need with no design (小改动, 修问题, 一个人干): its develop
// steps work from design version 0.
func direct(w *Work) bool {
	return w.NeedFlow == NeedSmall || w.NeedFlow == NeedFix || w.NeedFlow == NeedSolo || w.NeedFlow == NeedResearch
}

// solo: a need the developer does alone (一个人干): no tester, the owner
// looks at the result and the developer's self-test is the evidence.
func solo(w *Work) bool { return w.NeedFlow == NeedSolo }

// createDirect records a small change or a fix for the module's dev
// member: the first step is a develop step on the project's current
// commit, with no design (design version 0).
func createDirect(ctx context.Context, db *sql.DB, env Env, n NeedIntake, in Intake, models string) (int64, bool, error) {
	if env.Head == nil {
		return 0, false, Invalid("读不到项目的 git，AgentRelay 没法为研发准备独立副本。请确认项目是 git 仓库。")
	}
	head, err := env.Head(ctx)
	if err != nil || !fullCommitRE.MatchString(head) {
		return 0, false, Invalid("读不到项目当前的提交，AgentRelay 没法为研发准备独立副本。请确认项目是有提交记录的 git 仓库。")
	}
	name := NeedFlowNames[n.Flow]
	in.Source = name
	in.Deliverables = []string{"改动和自测结果"}
	if n.Flow == NeedFix {
		in.Deliverables = []string{"复现步骤、修复和回归测试"}
	}
	if n.Flow == NeedSolo {
		in.Deliverables = []string{"改动和完整的自测结果"}
	}
	role := "dev"
	if n.Flow == NeedResearch {
		in.Deliverables, role = []string{"调研报告（docs/调研/）"}, "research"
	}
	t := newTask{in: in, kind: "digest", check: "pending", sourceKind: "need", goal: n.Goal, roundAuto: true, basisKey: n.Goal,
		materials: n.Materials, role: role, stepKind: StepDevelop, stepInput: devInput(0, head, 0), flow: FlowNeed, needFlow: n.Flow, needGuess: n.Guess, models: models}
	t.sum = digest([]byte(n.Goal))
	t.text = "按「" + name + "」交给研发成员：「" + clipRunes(oneLine(n.Goal), 80) + "」。不出设计稿，研发在独立副本里改、自测，做完交给验收测试"
	if n.Flow == NeedFix {
		t.text = "按「修问题」交给研发成员：「" + clipRunes(oneLine(n.Goal), 80) + "」。研发先复现，再在独立副本里修、补回归测试，做完交给验收复验"
	}
	if n.Flow == NeedSolo {
		t.text = "按「一个人干」交给研发成员：「" + clipRunes(oneLine(n.Goal), 80) + "」。不出设计稿，研发在独立副本里改、自测，做完给你看结果；没有单独验收，你同意了才合进 main"
	}
	if n.Flow == NeedResearch {
		t.text = "按「调研整理」交给调研成员：「" + clipRunes(oneLine(n.Goal), 80) + "」。只读：调研成员读代码、文档和资料，交一份报告给你看结论；不改项目文件，不测试，也不合进 main"
	}
	return create(ctx, db, env, t)
}

// GatesOf are the team's checkpoints (both on when the team is gone).
func GatesOf(ctx context.Context, q querier, teamID int64) (Gates, error) {
	g := Gates{Plan: true, Design: true, Release: true}
	err := q.QueryRowContext(ctx, "SELECT gate_plan,gate_design,gate_release FROM ai_team WHERE id=?", teamID).Scan(&g.Plan, &g.Design, &g.Release)
	if errors.Is(err, sql.ErrNoRows) {
		return Gates{Plan: true, Design: true, Release: true}, nil
	}
	return g, err
}

// planStep says whether a design step asks for the plan alone (方案这一关):
// its input is plan-v<n> instead of design-v<n>.
func planStep(s *Step) bool {
	return s != nil && s.Kind == StepDesign && strings.HasPrefix(s.Input, "plan-v")
}

// needDir is where a need's step keeps its files, relative to the handoff
// folder: design-v<n> for a design version, develop-r<n> for a develop
// step.
func needDir(w *Work) string {
	name := fmt.Sprintf("design-v%d", w.Step.Round)
	switch w.Step.Kind {
	case StepDevelop:
		name = fmt.Sprintf("develop-r%d", w.Step.Round)
	case StepTest:
		name = fmt.Sprintf("test-r%d", w.Step.Round)
	case StepFix, StepRecheck:
		return loopDir(w)
	}
	return filepath.Join("agentrelay", Code(w.ID), name)
}

// devBase is the approved design version and the commit the develop step
// works from (its input_version is design-v<n>@<commit>, then @r<m> when
// it goes on from product version m: devFrom).
func devBase(s *Step) (int, string) {
	parts := strings.Split(s.Input, "@")
	n, _ := strconv.Atoi(strings.TrimPrefix(parts[0], "design-v"))
	if len(parts) < 2 {
		return n, ""
	}
	return n, parts[1]
}

// copyNames are the folders the develop step's isolated copy may use.
func copyNames(w *Work) []string {
	base := filepath.Join(needDir(w), "work")
	out := []string{base}
	for i := 2; i <= 9; i++ {
		out = append(out, fmt.Sprintf("%s-%d", base, i))
	}
	return out
}

// needWant are the header lines of a need step's report and its
// conclusions.
func needWant(w *Work) ([]struct{ key, value string }, []string) {
	who, verdicts := "设计人", []string{"设计完成", "需要你决定"}
	if planStep(w.Step) {
		verdicts = []string{"方案完成", "需要你决定"}
	}
	version := w.Step.Round
	switch w.Step.Kind {
	case StepFix, StepRecheck:
		return loopWant(w)
	case StepDevelop:
		who, verdicts = "研发人", []string{"已完成", "未完成", "超出设计"}
		if research(w) {
			who, verdicts = "调研人", []string{"已完成", "未完成"}
		}
		version, _ = devBase(w.Step)
	case StepTest:
		n, _ := testOf(w.Step)
		return []struct{ key, value string }{
			{"任务", Code(w.ID)}, {"步骤", fmt.Sprintf("S-%d", w.Step.ID)}, {"尝试", fmt.Sprintf("A-%d", w.Step.Attempt.ID)},
			{"验收人", w.Step.Member.Name}, {"送验版本", fmt.Sprintf("成品第 %d 版", n)},
		}, []string{"通过", "退回", "需要产品决策"}
	}
	return []struct{ key, value string }{
		{"任务", Code(w.ID)}, {"步骤", fmt.Sprintf("S-%d", w.Step.ID)}, {"尝试", fmt.Sprintf("A-%d", w.Step.Attempt.ID)},
		{who, w.Step.Member.Name}, {"设计版本", designWord(w, version)},
	}, verdicts
}

// checkNeedReport is checkReport for a need step: the header, then what a
// design (acceptance points, the screens it names) or a question needs.
func checkNeedReport(w *Work, text string) headerCheck {
	var c headerCheck
	fields := reportFields(text)
	want, verdicts := needWant(w)
	squash := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }
	for _, f := range want {
		got := fields[f.key]
		switch {
		case got == "":
			c.bad = append(c.bad, "缺少「"+f.key+"」")
		case squash(got) != squash(f.value) && squash(strings.Fields(got)[0]) != squash(f.value):
			c.bad = append(c.bad, "「"+f.key+"」是 "+clip(got, 80)+"，应为 "+f.value)
			c.mismatch = true
		default:
			c.matched++
		}
	}
	for _, v := range verdicts {
		if fields["结论"] == v {
			c.verdict = v
		}
	}
	if c.verdict == "" {
		c.bad = append(c.bad, "「结论」只能写「"+strings.Join(verdicts, "」「")+"」中的一个，不要加别的字")
		return c
	}
	if len(c.bad) == 0 && w.SourceKind == "need" {
		// The loop's tables: their form only (asked once to be fixed).
		c.bad = append(c.bad, checkLoopReport(w, text)...)
	}
	if w.Step.Kind != StepDesign || len(c.bad) > 0 {
		return c
	}
	d := parseDesign(text)
	switch c.verdict {
	case "方案完成":
		if len(d.Points) == 0 {
			c.bad, c.content = append(c.bad, "「方案要点」是空的，至少写一条做什么"), true
		}
		if len(d.Checks) == 0 {
			c.bad, c.content = append(c.bad, "「研发验收要点」是空的，至少写一条研发做完后要核对的点"), true
		}
	case "设计完成":
		if len(d.Checks) == 0 {
			c.bad, c.content = append(c.bad, "「研发验收要点」是空的，至少写一条研发做完后要核对的点"), true
		}
	case "需要你决定":
		if len(d.Questions) == 0 {
			c.bad, c.content = append(c.bad, "结论是「需要你决定」，但「需要你决定」一节没有问题和选项"), true
		}
		for _, q := range d.Questions {
			if len(q.Options) < 2 {
				c.bad, c.content = append(c.bad, "问题「"+clip(q.Q, 40)+"」至少要有两个选项"), true
			}
		}
	}
	return c
}

// reportFields are a report's 「键：值」 lines, the first of each key.
func reportFields(text string) map[string]string {
	fields := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if m := fieldRE.FindStringSubmatch(line); m != nil {
			k := bare(m[1])
			if _, seen := fields[k]; !seen {
				fields[k] = bare(m[2])
			}
		}
	}
	return fields
}

// Design is one design version as the product member delivered it.
type Design struct {
	Version int    `json:"version"`
	Step    int64  `json:"step"`
	Attempt int64  `json:"attempt"`
	Member  string `json:"member"`
	Tool    string `json:"tool"`
	Model   string `json:"model"`
	// Kind: design (a plan and screens), plan (the plan alone, 方案这一关)
	// or question (需要你决定 first).
	Kind    string   `json:"kind"`
	Title   string   `json:"title,omitempty"`
	Changes string   `json:"changes"`
	Points  []string `json:"points"`
	// Excludes (不做什么) and Flow (交互流程): a plan's other sections.
	Excludes  []string   `json:"excludes,omitempty"`
	Flow      []string   `json:"flow,omitempty"`
	Checks    []string   `json:"checks"`
	Screens   []Screen   `json:"screens"`
	Questions []Question `json:"questions"`
	Note      string     `json:"note,omitempty"`
	Path      string     `json:"path"`
	SHA       string     `json:"sha256"`
	At        int64      `json:"at"`
	Origin    string     `json:"origin"`
	// Changed: the report file is not the one accepted.
	Changed  bool      `json:"changed,omitempty"`
	Text     string    `json:"text,omitempty"`
	Decision *Decision `json:"decision,omitempty"`
}

// Screen is one static design of a version.
type Screen struct {
	N    string `json:"n"`
	Name string `json:"name"`
	File string `json:"file"` // relative to the handoff folder ("" when missing)
	// SHA: as delivered (recorded in team_screen); the file's own when
	// not recorded.
	SHA string `json:"sha256,omitempty"`
	// Problem: why the screen cannot be approved as delivered (replaced
	// after delivery, or not recorded); Found is the file's SHA-256 now.
	Problem string `json:"problem,omitempty"`
	Found   string `json:"found,omitempty"`
}

// Question is one thing the product member asks before designing.
type Question struct {
	Q       string   `json:"q"`
	Options []Option `json:"options"`
}

// Option is one answer to a question.
type Option struct {
	Label       string `json:"label"`
	Desc        string `json:"desc"`
	Recommended bool   `json:"recommended"`
}

// Decision is the owner's decision on a design version.
type Decision struct {
	Kind    string   `json:"kind"`
	Channel string   `json:"channel"`
	Text    string   `json:"text,omitempty"`
	Screen  string   `json:"screen,omitempty"`
	Answers []Answer `json:"answers,omitempty"`
	// Pinned: the screens approved (their SHA-256), for the developer.
	Pinned []Screen `json:"pinned,omitempty"`
	At     int64    `json:"at"`
}

// Answer is the owner's choice for one question.
type Answer struct {
	Q string `json:"q"`
	A string `json:"a"`
}

var (
	screenFileRE = regexp.MustCompile(`(?i)([\p{L}\p{N}._-]+\.(png|jpe?g|webp|gif|svg))`)
	screenExts   = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif", ".svg": "image/svg+xml"}
	linkOnlyRE   = regexp.MustCompile(`^\[[^\]]*\]\([^)]*\)$`)
	numberRE     = regexp.MustCompile(`^\d{1,2}[.、)）]\s*`)
	recommendRE  = regexp.MustCompile(`[（(]\s*推荐\s*[)）]|【推荐】|\s+推荐$`)
)

// ScreenType is the content type of a design screen file ("" when it is
// not one).
func ScreenType(name string) string { return screenExts[strings.ToLower(filepath.Ext(name))] }

const maxScreens = 8

// parseDesign reads a design report's sections: 本轮变化, 方案要点, 研发验收
// 要点, 设计稿 (a table or list naming the screen files) and 需要你决定
// (questions, each with options).
func parseDesign(text string) Design {
	var d Design
	fields := reportFields(text)
	d.Title = clipRunes(oneLine(fields["需求名称"]), 30)
	d.Note = clipRunes(oneLine(fields["补充"]), 200)
	if fields["结论"] == "需要你决定" {
		d.Kind = "question"
	} else if fields["结论"] == "方案完成" {
		d.Kind = "plan"
	} else {
		d.Kind = "design"
	}
	section := ""
	var q *Question
	var changes []string
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "## ") || line == "##" {
			h := strings.TrimSpace(strings.TrimLeft(line, "#"))
			switch {
			case strings.Contains(h, "变化") || strings.Contains(h, "改了什么"):
				section = "changes"
			case strings.Contains(h, "不做"):
				section = "excludes"
			case strings.Contains(h, "交互") || strings.Contains(h, "流程"):
				section = "flow"
			case strings.Contains(h, "验收"):
				section = "checks"
			case strings.Contains(h, "设计稿") || strings.Contains(h, "画面"):
				section = "screens"
			case strings.Contains(h, "决定") || strings.Contains(h, "确认") || strings.Contains(h, "问题"):
				section = "questions"
			case strings.Contains(h, "方案") || strings.Contains(h, "要点"):
				section = "points"
			default:
				section = ""
			}
			q = nil
			continue
		}
		if line == "" {
			continue
		}
		item := strings.TrimSpace(strings.TrimLeft(line, "-*•·"))
		if section != "screens" {
			item = numberRE.ReplaceAllString(item, "")
		}
		item = clipRunes(bare(item), 300)
		switch section {
		case "changes":
			changes = append(changes, item)
		case "excludes":
			if len(d.Excludes) < 12 && !strings.HasPrefix(line, "|") {
				d.Excludes = append(d.Excludes, item)
			}
		case "flow":
			if len(d.Flow) < 12 && !strings.HasPrefix(line, "|") {
				d.Flow = append(d.Flow, item)
			}
		case "points":
			if len(d.Points) < 12 && !strings.HasPrefix(line, "|") {
				d.Points = append(d.Points, item)
			}
		case "checks":
			if len(d.Checks) < 20 && !strings.HasPrefix(line, "|") {
				d.Checks = append(d.Checks, item)
			}
		case "screens":
			if s, ok := screenLine(line); ok && len(d.Screens) < maxScreens {
				d.Screens = append(d.Screens, s)
			}
		case "questions":
			if strings.HasPrefix(line, "###") || (!strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "*")) {
				t := strings.TrimSpace(strings.TrimLeft(line, "#"))
				t = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(t, "问题："), "问题:"))
				if t != "" && len(d.Questions) < 3 {
					d.Questions = append(d.Questions, Question{Q: clipRunes(bare(t), 120)})
					q = &d.Questions[len(d.Questions)-1]
				}
				continue
			}
			if q != nil && len(q.Options) < 4 {
				o := Option{}
				label, desc, _ := strings.Cut(item, "：")
				if desc == "" {
					label, desc, _ = strings.Cut(item, ":")
				}
				if recommendRE.MatchString(label) {
					o.Recommended = true
					label = recommendRE.ReplaceAllString(label, "")
				}
				o.Label, o.Desc = clipRunes(bare(label), 40), clipRunes(strings.TrimSpace(desc), 120)
				if o.Label != "" {
					q.Options = append(q.Options, o)
				}
			}
		}
	}
	d.Changes = clipRunes(strings.Join(changes, "\n"), 600)
	if d.Kind == "question" || d.Kind == "plan" {
		d.Screens = nil
	}
	return d
}

// screenLine reads one screen of the 设计稿 section: a table row
// (| 01 | 成员页入口 | 01-members.png |) or a list item naming the file.
func screenLine(line string) (Screen, bool) {
	var cs []string
	if strings.HasPrefix(line, "|") {
		cs = cells(line)
		if separator(cs) {
			return Screen{}, false
		}
	} else {
		cs = []string{strings.TrimSpace(strings.TrimLeft(line, "-*•·"))}
	}
	var s Screen
	var rest []string
	for _, c := range cs {
		c = bare(strings.Trim(c, "`"))
		if f := screenFileRE.FindString(c); f != "" && s.File == "" {
			s.File = f
			if c = strings.TrimSpace(strings.Replace(c, f, "", 1)); c != "" {
				rest = append(rest, strings.Trim(c, "：:（）() "))
			}
			continue
		}
		// A column that is only a link (the source of the screen, say a
		// design file's node) is not a name.
		if c != "" && !linkOnlyRE.MatchString(c) {
			rest = append(rest, c)
		}
	}
	if s.File == "" {
		return Screen{}, false
	}
	if len(rest) > 0 && len([]rune(rest[0])) <= 3 && strings.Trim(rest[0], "0123456789") == "" {
		s.N, rest = rest[0], rest[1:]
	}
	s.Name = clipRunes(strings.Join(rest, " "), 40)
	if s.Name == "" {
		s.Name = strings.TrimSuffix(s.File, filepath.Ext(s.File))
	}
	return s, true
}

// designScreens resolves the screens of a design version in its folder:
// each must be an image file directly in it. It returns them with their
// path relative to the handoff folder and their SHA-256, and what is
// wrong.
func designScreens(handoff, dir string, screens []Screen) ([]Screen, []string) {
	var out []Screen
	var bad []string
	for i, s := range screens {
		if s.N == "" {
			s.N = fmt.Sprintf("%02d", i+1)
		}
		rel := filepath.Join(dir, filepath.Base(s.File))
		if ScreenType(rel) == "" {
			bad = append(bad, "设计稿 "+s.File+" 不是图片")
			continue
		}
		sum, _, err := fileSum(handoff, rel)
		if err != nil {
			bad = append(bad, "找不到设计稿 "+s.File+"（要放在 "+dir+" 里）")
			s.File = ""
			out = append(out, s)
			continue
		}
		s.File, s.SHA = rel, sum
		out = append(out, s)
	}
	return out, bad
}

// designsOf are the design versions of a need, oldest first, with the
// owner's decision on each.
func designsOf(ctx context.Context, q querier, w *Work, handoff string) ([]Design, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.id,s.round,s.member,COALESCE(r.attempt_id,0),COALESCE(r.path,''),COALESCE(r.sha256,''),COALESCE(r.at,0),COALESCE(r.origin,'')
 FROM team_step s LEFT JOIN team_artifact r ON r.id=(SELECT MAX(id) FROM team_artifact WHERE step_id=s.id AND kind='report' AND late=0)
 WHERE s.task_id=? AND s.kind='design' ORDER BY s.round`, w.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Design
	for rows.Next() {
		var d Design
		var snap string
		if err := rows.Scan(&d.Step, &d.Version, &snap, &d.Attempt, &d.Path, &d.SHA, &d.At, &d.Origin); err != nil {
			return nil, err
		}
		var m Member
		_ = json.Unmarshal([]byte(snap), &m)
		d.Member, d.Tool, d.Model = m.Name, m.Tool, m.Model
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		d := &out[i]
		var dec Decision
		var answers string
		err := q.QueryRowContext(ctx, "SELECT kind,channel,text,screen,answers,at FROM team_decision WHERE step_id=?", d.Step).Scan(&dec.Kind, &dec.Channel, &dec.Text, &dec.Screen, &answers, &dec.At)
		if err == nil {
			if dec.Kind == "approve" {
				_ = json.Unmarshal([]byte(answers), &dec.Pinned)
			} else {
				_ = json.Unmarshal([]byte(answers), &dec.Answers)
			}
			d.Decision = &dec
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if d.Path == "" || handoff == "" {
			continue
		}
		rel, b, sum, rerr := ReadFile(handoff, d.Path)
		if rerr != nil {
			d.Changed = true
			continue
		}
		if sum != d.SHA {
			d.Changed = true
		}
		text := string(b)
		p := parseDesign(text)
		p.Version, p.Step, p.Attempt, p.Member, p.Tool, p.Model = d.Version, d.Step, d.Attempt, d.Member, d.Tool, d.Model
		p.Path, p.SHA, p.At, p.Origin, p.Changed, p.Decision = filepath.Join(handoff, rel), d.SHA, d.At, d.Origin, d.Changed, d.Decision
		p.Screens, _ = designScreens(handoff, filepath.Dir(rel), p.Screens)
		if p.Screens, err = deliveredScreens(ctx, q, p.Step, p.Screens); err != nil {
			return nil, err
		}
		if len(text) > maxText {
			text = strings.ToValidUTF8(text[:maxText], "") + "\n…（后面还有，打开报告文件看全文）"
		}
		p.Text = text
		*d = p
	}
	return out, nil
}

// deliveredScreens checks the screens of a design version, as read now,
// against those recorded when it was delivered: each keeps its delivered
// SHA-256, and one replaced since or never recorded says so (Problem).
// A missing file (File "") is left as it is.
func deliveredScreens(ctx context.Context, q querier, step int64, screens []Screen) ([]Screen, error) {
	if len(screens) == 0 {
		return screens, nil
	}
	rows, err := q.QueryContext(ctx, "SELECT path,sha256 FROM team_screen WHERE step_id=?", step)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	at := map[string]string{}
	for rows.Next() {
		var path, sum string
		if err := rows.Scan(&path, &sum); err != nil {
			return nil, err
		}
		at[path] = sum
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range screens {
		s := &screens[i]
		if s.File == "" {
			continue
		}
		sum, ok := at[s.File]
		switch {
		case !ok:
			s.Problem, s.Found = "unrecorded", s.SHA
		case sum != s.SHA:
			s.Problem, s.Found, s.SHA = "replaced", s.SHA, sum
		}
	}
	return screens, nil
}

// screenProblem says why a screen cannot be approved ("" when it can).
func screenProblem(round int, s Screen) string {
	switch {
	case s.File == "":
		return fmt.Sprintf("第 %d 版设计稿「%s」的文件不见了", round, s.Name)
	case s.Problem == "replaced":
		return fmt.Sprintf("第 %d 版设计稿「%s」在交付后被替换了（交付时 SHA-256 %s，现在 %s）", round, s.Name, short(s.SHA), short(s.Found))
	case s.Problem != "":
		return fmt.Sprintf("第 %d 版设计稿「%s」没有交付记录，无法核对", round, s.Name)
	}
	return ""
}

// Channels a decision comes from.
var channelNames = map[string]string{"console": "控制台", "phone": "手机", "lark": "飞书", "dingtalk": "钉钉", "auto": "自动"}

// Decide is the owner's decision on a design version, from the console or
// the phone.
type Decide struct {
	Task    int64             `json:"task"`
	Step    int64             `json:"step"` // the design version's step
	Kind    string            `json:"kind"` // approve, revise or answer
	Request string            `json:"request"`
	Text    string            `json:"text"`   // revise: the feedback; answer: anything else
	Screen  string            `json:"screen"` // revise: the screen it is about
	Answers map[string]string `json:"answers"`
	Channel string            `json:"-"`
}

// Decided is what a decision did. Done is false when it did nothing: the
// version was decided on before, is an old one, or the need moved on;
// Text says what happened and Latest is the current design version.
type Decided struct {
	Done   bool   `json:"done"`
	Text   string `json:"text"`
	Latest int    `json:"latest"`
}

func decisionWord(kind string) string {
	return map[string]string{"approve": "批准", "revise": "提出修改", "answer": "回答问题"}[kind]
}

// DecideDesign records the owner's decision on a design version and
// starts what follows: the develop step (approve) or the next design
// version (revise, answer). Each design version takes one decision: an old
// version, a repeated tap or the other end deciding first does nothing
// and says so. Approving authorises developing that version only, never
// pushing, merging or releasing.
func DecideDesign(ctx context.Context, db *sql.DB, env Env, teamID int64, d Decide) (Decided, error) {
	if !requestRE.MatchString(d.Request) {
		return Decided{}, Invalid("请求无效，请刷新页面后重试。")
	}
	if channelNames[d.Channel] == "" {
		d.Channel = "console"
	}
	if d.Kind != "approve" && d.Kind != "revise" && d.Kind != "answer" {
		return Decided{}, Invalid("无法识别这项操作。")
	}
	w, err := load(ctx, db, d.Task)
	if err != nil {
		return Decided{}, err
	}
	if teamID != 0 && w.TeamID != teamID {
		return Decided{}, Invalid("找不到这个协作任务，请刷新。")
	}
	if w.SourceKind != "need" {
		return Decided{}, Invalid("这个任务没有设计稿可以审核。")
	}
	latest, err := latestDesign(ctx, db, w.ID)
	if err != nil {
		return Decided{}, err
	}
	var seen int64
	if err := db.QueryRowContext(ctx, "SELECT step_id FROM team_decision WHERE request=?", d.Request).Scan(&seen); err == nil {
		// The same request again (a repeated delivery, a second click):
		// what it did then.
		var round int
		_ = db.QueryRowContext(ctx, "SELECT round FROM team_step WHERE id=?", seen).Scan(&round)
		t, _, err := decidedBefore(ctx, db, seen, round, latest)
		return Decided{Done: true, Text: strings.Replace(t, "，这次没有再做", "", 1), Latest: latest}, err
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Decided{}, err
	}
	var round int
	var kind string
	err = db.QueryRowContext(ctx, "SELECT round,kind FROM team_step WHERE id=? AND task_id=?", d.Step, w.ID).Scan(&round, &kind)
	if errors.Is(err, sql.ErrNoRows) || kind != StepDesign {
		return Decided{}, Invalid("找不到这一版设计稿，请刷新。")
	}
	if err != nil {
		return Decided{}, err
	}
	if t, ok, err := decidedBefore(ctx, db, d.Step, round, latest); ok || err != nil {
		return Decided{Text: t, Latest: latest}, err
	}
	if d.Step != w.Step.ID || round != latest {
		return Decided{Text: fmt.Sprintf("这是第 %d 版，已经有第 %d 版了。旧版不能再批准，本次操作没有启动研发。", round, latest), Latest: latest}, nil
	}
	if w.State != "pending" || w.Step.State != "reported" {
		return Decided{Text: fmt.Sprintf("第 %d 版现在是「%s」，还不能做这一步。", round, needStateName(w)), Latest: latest}, nil
	}
	if err := env.Folder(); err != nil {
		return Decided{}, err
	}
	designs, err := designsOf(ctx, db, w, env.Handoff)
	if err != nil {
		return Decided{}, err
	}
	var cur *Design
	for i := range designs {
		if designs[i].Step == d.Step {
			cur = &designs[i]
		}
	}
	if cur == nil || cur.SHA == "" {
		return Decided{}, Invalid("读不到这一版的设计报告，请刷新。")
	}
	if cur.Changed {
		return Decided{}, Invalid("第 " + strconv.Itoa(round) + " 版的设计报告在交付后改过或不见了，不能按它批准。请提出修改，让产品成员重新交一版。")
	}
	var nextMember *Member
	var base, text, answers string
	plan := planStep(w.Step)
	switch {
	case d.Kind == "approve" && plan:
		if cur.Kind != "plan" {
			return Decided{}, Invalid("产品成员还在等你回答问题，这一版还没有方案可以批准。")
		}
		if nextMember, err = sameMember(ctx, db, w); err != nil {
			return Decided{}, err
		}
		text = fmt.Sprintf("你在%s批准了方案第 %d 版，交给「%s」按这个方案画静态设计稿（第 %d 版）。研发还不会开始。", channelNames[d.Channel], round, nextMember.Name, round+1)
	case d.Kind == "approve":
		if cur.Kind != "design" {
			return Decided{}, Invalid("产品成员还在等你回答问题，这一版还没有设计稿可以批准。")
		}
		for _, s := range cur.Screens {
			if p := screenProblem(round, s); p != "" {
				return Decided{}, Invalid(p + "，不能按它批准，本次没有启动研发。请提出修改，让产品成员重新交一版。")
			}
		}
		if nextMember, err = memberOfRole(ctx, db, w.TeamID, w.ModuleID, "dev"); err != nil {
			return Decided{}, err
		}
		if nextMember == nil {
			return Decided{}, Invalid("这个模块还没有研发成员，没法交给研发。请先在「成员与会话」里添加研发成员，再批准。")
		}
		if p := memberCheck(ctx, db, env, w.ID, *nextMember); p != "" {
			return Decided{}, Invalid("研发成员现在用不了：" + p)
		}
		if env.Head == nil {
			return Decided{}, Invalid("读不到项目的 git，AgentRelay 没法为研发准备独立副本，所以不能交给研发。请确认项目是 git 仓库。")
		}
		head, err := env.Head(ctx)
		if err != nil || !fullCommitRE.MatchString(head) {
			return Decided{}, Invalid("读不到项目当前的提交，AgentRelay 没法为研发准备独立副本。请确认项目是有提交记录的 git 仓库。")
		}
		base = head
		b, _ := json.Marshal(cur.Screens)
		answers = string(b)
		text = fmt.Sprintf("你在%s批准了设计第 %d 版，交给「%s」在独立副本里实现。本次只授权按这一版开发，推送、合并和发布仍需另行授权。", channelNames[d.Channel], round, nextMember.Name)
		if d.Channel == "auto" {
			text = fmt.Sprintf("设计稿关口关着，设计第 %d 版交上来后自动批准，交给「%s」在独立副本里实现。只授权按这一版开发，推送、合并和发布仍需另行授权。", round, nextMember.Name)
		}
	case d.Kind == "revise":
		d.Text = strings.TrimSpace(d.Text)
		if d.Text == "" || utf8.RuneCountInString(d.Text) > 1000 || !printable(strings.ReplaceAll(d.Text, "\n", " ")) {
			return Decided{}, Invalid("请写清楚要改什么，最多 1000 个字。")
		}
		screen := ""
		if d.Screen != "" {
			for _, s := range cur.Screens {
				if s.N == d.Screen {
					screen = s.N + " " + s.Name
				}
			}
			if screen == "" {
				return Decided{}, Invalid("找不到这个画面，请重新选择反馈位置。")
			}
		}
		d.Screen = screen
		if nextMember, err = sameMember(ctx, db, w); err != nil {
			return Decided{}, err
		}
		where := ""
		if screen != "" {
			where = "（画面 " + screen + "）"
		}
		text = fmt.Sprintf("你在%s对第 %d 版提出了修改%s：%s。产品成员会交第 %d 版，下一版仍由你审核，研发不会开始。", channelNames[d.Channel], round, where, clipRunes(oneLine(d.Text), 200), round+1)
	case d.Kind == "answer":
		if cur.Kind != "question" {
			return Decided{}, Invalid("这一版没有要你回答的问题。")
		}
		var list []Answer
		var said []string
		for _, q := range cur.Questions {
			a := strings.TrimSpace(d.Answers[q.Q])
			ok := false
			for _, o := range q.Options {
				ok = ok || o.Label == a
			}
			if !ok {
				return Decided{}, Invalid("请为「" + clip(q.Q, 40) + "」选一个选项。")
			}
			list = append(list, Answer{Q: q.Q, A: a})
			said = append(said, "「"+clip(q.Q, 40)+"」选了「"+a+"」")
		}
		d.Text = strings.TrimSpace(d.Text)
		if utf8.RuneCountInString(d.Text) > 1000 || !printable(strings.ReplaceAll(d.Text, "\n", " ")) {
			return Decided{}, Invalid("补充要求最多 1000 个字。")
		}
		b, _ := json.Marshal(list)
		answers = string(b)
		if nextMember, err = sameMember(ctx, db, w); err != nil {
			return Decided{}, err
		}
		text = "你在" + channelNames[d.Channel] + "回答了产品成员的问题：" + strings.Join(said, "，") + "。"
		if d.Channel == "auto" {
			text = "按你的习惯（交给它定的事：有推荐就按推荐选）回答了产品成员的问题：" + strings.Join(said, "，") + "。"
		}
		if d.Text != "" {
			text += "补充：" + clipRunes(oneLine(d.Text), 200) + "。"
		}
		if plan {
			text += "你的选择会写进验收要求，产品成员接着出方案。"
		} else {
			text += "你的选择会写进验收要求，产品成员接着出设计稿。"
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Decided{}, err
	}
	defer tx.Rollback()
	now := env.now()
	if _, err := tx.ExecContext(ctx, "INSERT INTO team_decision(task_id,step_id,kind,channel,request,report_sha,text,screen,answers,at) VALUES(?,?,?,?,?,?,?,?,?,?)",
		w.ID, d.Step, d.Kind, d.Channel, d.Request, cur.SHA, d.Text, d.Screen, answers, now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			tx.Rollback()
			t, _, err := decidedBefore(ctx, db, d.Step, round, latest)
			return Decided{Text: t, Latest: latest}, err
		}
		return Decided{}, err
	}
	r, err := tx.ExecContext(ctx, "UPDATE team_task SET state='review',reason='',hold=0,revision=revision+1,updated_at=? WHERE id=? AND state='pending'", now, w.ID)
	if err != nil {
		return Decided{}, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Decided{}, Conflict
	}
	snap, _ := json.Marshal(nextMember)
	stepKind, stepRound, input := StepDesign, round+1, fmt.Sprintf("design-v%d", round+1)
	if plan && d.Kind != "approve" {
		input = fmt.Sprintf("plan-v%d", round+1)
	}
	if d.Kind == "approve" && !plan {
		stepKind, input = StepDevelop, fmt.Sprintf("design-v%d@%s", round, base)
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*)+1 FROM team_step WHERE task_id=? AND kind='develop'", w.ID).Scan(&stepRound); err != nil {
			return Decided{}, err
		}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO team_step(task_id,kind,member_id,member,round,input_version,state) VALUES(?,?,?,?,?,?,'waiting_start')`,
		w.ID, stepKind, nextMember.ID, string(snap), stepRound, input)
	if err != nil {
		return Decided{}, err
	}
	step, _ := res.LastInsertId()
	if err := newAttempt(ctx, tx, w.ID, step, now); err != nil {
		return Decided{}, err
	}
	kind = map[string]string{"approve": "approved", "revise": "revise", "answer": "answered"}[d.Kind]
	if err := event(ctx, tx, w.ID, d.Step, 0, kind, d.Request, text, now); err != nil {
		return Decided{}, err
	}
	if d.Kind == "answer" && d.Channel != "auto" {
		// The owner's own answers: what 交给它定 learns from.
		if err := noteHabit(ctx, tx, w, d.Step, cur.Questions, d.Answers, now); err != nil {
			return Decided{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Decided{}, err
	}
	if d.Kind == "answer" && d.Channel != "auto" {
		postProposals(ctx, db)
	}
	prepare(ctx, db, env, w.ID)
	if d.Kind != "approve" || plan {
		latest = round + 1
	}
	return Decided{Done: true, Text: text, Latest: latest}, nil
}

// AutoApprove approves a design version that just came in by itself when
// the team's design gate is off (设计稿要我看 关着): only a finished design
// (not a plan, not questions) of the need's current step, and only once
// (the decision's request is derived from the step). It says nothing when
// the gate is on or there is nothing to approve; a problem that stops the
// approval (no dev member, no git) leaves the version waiting for the
// owner, with the reason in the handoff log.
func AutoApprove(ctx context.Context, db *sql.DB, env Env, task int64) error {
	w, err := load(ctx, db, task)
	if err != nil || w.SourceKind != "need" || w.Step == nil || w.Step.Kind != StepDesign || planStep(w.Step) {
		return err
	}
	if w.State != "pending" || w.Step.State != "reported" {
		return nil
	}
	g, err := GatesOf(ctx, db, w.TeamID)
	if err != nil || g.Design {
		return err
	}
	if err := env.Folder(); err != nil {
		return nil
	}
	designs, err := designsOf(ctx, db, w, env.Handoff)
	if err != nil {
		return err
	}
	for _, d := range designs {
		if d.Step == w.Step.ID && d.Kind != "design" {
			return nil
		}
	}
	_, err = DecideDesign(ctx, db, env, w.TeamID, Decide{Task: w.ID, Step: w.Step.ID, Kind: "approve", Request: fmt.Sprintf("auto-design-%d", w.Step.ID), Channel: "auto"})
	var bad Invalid
	if errors.As(err, &bad) {
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		defer tx.Rollback()
		if e := event(ctx, tx, w.ID, w.Step.ID, 0, "auto_hold", "", "设计稿关口关着，但这一版没能自动批准："+string(bad)+"这一版等你审核。", env.now()); e != nil {
			return e
		}
		return tx.Commit()
	}
	return err
}

// decidedBefore says how a design version was decided on before, ok false
// when it was not.
func decidedBefore(ctx context.Context, db *sql.DB, step int64, round, latest int) (string, bool, error) {
	var kind, channel string
	var at int64
	err := db.QueryRowContext(ctx, "SELECT kind,channel,at FROM team_decision WHERE step_id=?", step).Scan(&kind, &channel, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	t := fmt.Sprintf("第 %d 版已经在%s%s过了（%s），这次没有再做。", round, channelNames[channel], decisionWord(kind), time.UnixMilli(at).Format("01-02 15:04"))
	if kind == "approve" {
		t += "研发只按那次批准开始一次。"
	} else if latest > round {
		t += fmt.Sprintf("请看第 %d 版。", latest)
	}
	return t, true, nil
}

// latestDesign is the newest design version of a need (0 when none).
func latestDesign(ctx context.Context, q querier, task int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, "SELECT COALESCE(MAX(round),0) FROM team_step WHERE task_id=? AND kind='design'", task).Scan(&n)
	return n, err
}

// memberOfRole is the first member of the module with role (nil when
// none).
func memberOfRole(ctx context.Context, q querier, teamID, moduleID int64, role string) (*Member, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT a.id FROM team_member a JOIN team_module m ON m.id=a.module_id WHERE m.id=? AND m.team_id=? AND a.role=? ORDER BY a.id LIMIT 1`, moduleID, teamID, role).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return memberIn(ctx, q, teamID, moduleID, id)
}

// sameMember is the design step's member as configured now, for the next
// version: it must still be the module's product member.
func sameMember(ctx context.Context, q querier, w *Work) (*Member, error) {
	m, err := memberIn(ctx, q, w.TeamID, w.ModuleID, w.Step.MemberID)
	if err != nil {
		return nil, err
	}
	if m == nil || m.Role != "product" {
		if m, err = memberOfRole(ctx, q, w.TeamID, w.ModuleID, "product"); err != nil {
			return nil, err
		}
		if m == nil {
			return nil, Invalid("这个模块没有产品成员了，没法出下一版。请先在「成员与会话」里添加产品成员。")
		}
	}
	return m, nil
}

// needStateName is how the console names a need's state.
func needStateName(w *Work) string {
	design := w.Step != nil && w.Step.Kind == StepDesign
	if w.Step != nil && (w.Step.Kind == StepFix || w.Step.Kind == StepRecheck) {
		return loopLabel(w)
	}
	if w.Step != nil && w.Step.Kind == StepTest {
		switch w.State {
		case "review":
			return "待核对"
		case "ready":
			if w.Step.Attempt != nil && w.Step.Attempt.Mode == "manual" {
				return "待你发送"
			}
			return "等测试开始"
		case "running", "waiting":
			return "测试中"
		case "pending":
			return "测试有结论"
		}
		return stateNames[w.State]
	}
	if w.State == "pending" && !design && strings.HasPrefix(w.Reason, pastDesign) {
		return "等你审核设计"
	}
	switch w.State {
	case "draft":
		return "草稿"
	case "review":
		return "待核对"
	case "ready":
		if w.Step != nil && w.Step.Attempt != nil && w.Step.Attempt.Mode == "manual" {
			return "待你发送"
		}
		if design {
			return "等产品开始"
		}
		if research(w) {
			return "等调研开始"
		}
		return "等研发开始"
	case "running", "waiting":
		if planStep(w.Step) {
			return "方案中"
		}
		if design {
			return "设计中"
		}
		if research(w) {
			return "调研中"
		}
		return "研发中"
	case "pending":
		if planStep(w.Step) {
			return "等你审核方案"
		}
		if design {
			return "等你审核"
		}
		if research(w) {
			return "等你看结论"
		}
		if readOnly(w) {
			return "等你选下一步"
		}
		return "等你体验"
	}
	return stateNames[w.State]
}

// needSource is the source of a need step, written by AgentRelay: for a
// design version the goal, the attachments and what the owner said about
// the versions before; for the develop step only the approved version,
// its acceptance points, the attachments and the scope (no discussion).
func needSource(ctx context.Context, q querier, w *Work, handoff string) (string, error) {
	materials, err := materialsOf(ctx, q, w.ID)
	if err != nil {
		return "", err
	}
	designs, err := designsOf(ctx, q, w, handoff)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	quote := func(s string) {
		for _, l := range strings.Split(s, "\n") {
			p("> %s", strings.TrimRight(l, " \t"))
		}
	}
	if w.Step.Kind == StepFix || w.Step.Kind == StepRecheck {
		if err := loopSource(ctx, q, w, handoff, p); err != nil {
			return "", err
		}
	} else if w.Step.Kind == StepTest {
		if err := testSource(ctx, q, w, handoff, designs, p); err != nil {
			return "", err
		}
		if err := ownerRules(ctx, q, w.ID, p); err != nil {
			return "", err
		}
	} else if w.Step.Kind == StepDevelop {
		v, base := devBase(w.Step)
		approved, err := approvedDesign(designs, w)
		if err != nil {
			return "", err
		}
		if research(w) {
			p("# 调研交接 · %s · %s", w.Title, NeedFlowNames[w.NeedFlow])
			p("")
			p("> AgentRelay 根据用户的话生成。这件事按「调研整理」走：只读，你读代码、文档和资料，交一份报告给用户看结论。")
			p("")
			p("## 用户的话")
			p("")
			quote(w.Goal)
			p("")
		} else if v == 0 {
			p("# 研发交接 · %s · %s", w.Title, NeedFlowNames[w.NeedFlow])
			p("")
			p("> AgentRelay 根据用户的话生成。这件事按「%s」走：不出设计稿，你直接在独立副本里改。", NeedFlowNames[w.NeedFlow])
			p("")
			p("## 用户的话")
			p("")
			quote(w.Goal)
			p("")
		} else {
			p("# 研发交接 · %s · 设计第 %d 版", w.Title, v)
			p("")
			p("> AgentRelay 根据用户批准的设计生成。只按这一版实现；需求讨论和产品成员的私聊不在这里。")
			p("")
			p("- 批准的设计报告：%s（SHA-256 %s）", approved.Path, short(approved.SHA))
		}
		p("- 项目当时的提交：%s（独立副本从这个提交导出，工作区里没提交的改动不在副本里）", base)
		p("")
		if research(w) {
			p("## 报告要做到")
		} else {
			p("## 研发验收要点")
		}
		p("")
		for _, c := range approved.Checks {
			p("- %s", c)
		}
		if len(approved.Points) > 0 {
			p("")
			p("## 方案要点")
			p("")
			for _, c := range approved.Points {
				p("- %s", c)
			}
		}
		if len(approved.Screens) > 0 {
			p("")
			p("## 静态设计稿")
			p("")
			for _, s := range approved.Screens {
				p("- %s %s：%s（SHA-256 %s）", s.N, s.Name, filepath.Join(handoff, s.File), short(s.SHA))
			}
		}
		if from := devFrom(w.Step); from > 0 {
			var kind string
			_ = q.QueryRowContext(ctx, `SELECT d.kind FROM team_decision d JOIN team_step s ON s.id=d.step_id WHERE s.task_id=? AND s.kind='develop' AND s.round=?`, w.ID, from).Scan(&kind)
			if kind == "approve" {
				// The owner passed that version; what its test found comes back.
				if err := testFeedback(ctx, q, w, handoff, from, p); err != nil {
					return "", err
				}
			} else if err := feedbackSource(ctx, q, w, handoff, from, false, p); err != nil {
				return "", err
			}
		} else if prev := w.Step.Round - 1; prev > 0 {
			// The version before was not finished (no digest), so this round
			// starts from the design's commit in a new copy. The owner's
			// feedback on it (反馈修改) or 让研发继续做 still goes with it;
			// after 交回产品 the design changed and it does not.
			var kind string
			err := q.QueryRowContext(ctx, `SELECT COALESCE(d.kind,'') FROM team_step s LEFT JOIN team_decision d ON d.step_id=s.id WHERE s.task_id=? AND s.kind='develop' AND s.round=?`, w.ID, prev).Scan(&kind)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return "", err
			}
			if err == nil && (kind == "revise" || kind == "") {
				if err := feedbackSource(ctx, q, w, handoff, prev, true, p); err != nil {
					return "", err
				}
			}
		}
		p("")
		p("## 范围")
		p("")
		if research(w) {
			p("- 只读：读独立副本里的代码和文档、跑只读的命令（ls、du、git status、git log 这类），也可以读用户的话里提到的、项目以外的目录。不改、不挪、不删任何文件，不跑会写东西的命令。")
			p("- 用户的话里要挪文件、改代码、删东西的部分不要做：把做法写进报告的「要你定」，每种做法写清楚后果，由用户选。")
			p("- 不推送、不合并、不发布。")
		} else if v == 0 {
			if w.NeedFlow == NeedFix {
				p("- 先按用户说的复现这个问题，复现步骤写进交付说明；复现不了就结论写「未完成」，写清楚试了什么。")
				p("- 修好以后补一条能挡住它再出现的测试（回归测试）。")
			}
			if w.NeedFlow == NeedSolo {
				p("- 这件事没有单独验收：你的自测就是用户决定合不合进 main 的依据。上面的每一条研发验收要点都要实际运行，写进自测检查项；跑不了的标「尚未实测」并写清楚原因。")
			}
			p("- 只做用户说的这件事，改动尽量小。要改的比用户说的多得多、或者要先出设计稿的，不要交成新版：交付说明的结论写「超出设计」，在「补充」里写清楚，由用户决定。")
			p("- 只授权开发：不推送、不合并、不发布，不改项目工作区里的文件。")
		} else {
			p("- 只实现批准的第 %d 版；和设计不一致、或要扩大范围的，写进交付说明，不要自己决定。", v)
			p("- 要做的改动超出了批准的设计时，不要交成新版：交付说明的结论写「超出设计」，在「补充」里写清楚超出在哪里，需求会回到产品设计。")
			p("- 批准只授权开发：不推送、不合并、不发布，不改项目工作区里的文件。")
		}
	} else {
		if planStep(w.Step) {
			p("# 需求 · %s · 方案第 %d 版", w.Title, w.Step.Round)
		} else {
			p("# 需求 · %s · 设计第 %d 版", w.Title, w.Step.Round)
		}
		p("")
		p("> AgentRelay 根据用户的需求生成。")
		p("")
		p("## 用户的需求")
		p("")
		quote(w.Goal)
		for _, d := range designs {
			if d.Decision == nil || d.Version >= w.Step.Round {
				continue
			}
			p("")
			switch d.Decision.Kind {
			case "approve":
				if d.Kind != "plan" {
					continue
				}
				p("## 用户批准的方案（第 %d 版）", d.Version)
				p("")
				p("- 方案报告：%s（SHA-256 %s）", d.Path, short(d.SHA))
				p("- 这一版按批准的方案画静态设计稿：方案要点和研发验收要点沿用，可以补充，改动要写进「本轮变化」。")
				for _, sec := range []struct {
					name  string
					items []string
				}{{"方案要点", d.Points}, {"不做什么", d.Excludes}, {"交互流程", d.Flow}, {"研发验收要点", d.Checks}} {
					if len(sec.items) == 0 {
						continue
					}
					p("")
					p("### %s", sec.name)
					p("")
					for _, it := range sec.items {
						p("- %s", it)
					}
				}
			case "revise":
				p("## 对第 %d 版的修改意见", d.Version)
				p("")
				p("- 上一版报告：%s", d.Path)
				if d.Decision.Screen != "" {
					p("- 反馈位置：画面 %s", d.Decision.Screen)
				}
				p("")
				quote(d.Decision.Text)
			case "answer":
				p("## 用户对第 %d 版问题的回答", d.Version)
				p("")
				for _, a := range d.Decision.Answers {
					p("- %s → %s", a.Q, a.A)
				}
				if d.Decision.Text != "" {
					p("- 补充：%s", oneLine(d.Decision.Text))
				}
			}
		}
		products, err := productsOf(ctx, q, w, handoff)
		if err != nil {
			return "", err
		}
		for _, pr := range products {
			if pr.Decision == nil || pr.Decision.Kind != "redesign" {
				continue
			}
			p("")
			p("## 研发反馈：成品第 %d 版超出了已批准的第 %d 版设计", pr.N, pr.Design)
			p("")
			p("- 研发交付说明：%s", pr.Path)
			if pr.Note != "" {
				p("- 研发的说明：%s", pr.Note)
			}
			for _, c := range pr.Summary {
				p("- 研发想做的改动：%s", c)
			}
			if pr.Decision.Text != "" {
				p("")
				p("用户的补充：")
				p("")
				quote(pr.Decision.Text)
			}
		}
	}
	if len(materials) > 0 {
		p("")
		p("## 用户的附件")
		p("")
		for _, m := range materials {
			p("- %s（%d 字节，SHA-256 %s）", filepath.Join(handoff, m.Path), m.Size, short(m.SHA))
		}
	}
	return b.String(), nil
}

// approvedDesign is the design version a develop step works from, checked
// against what the owner approved: the approval's own record, the report
// as accepted and every screen as pinned at the approval. Anything
// changed or missing since is an Invalid: the developer only works from
// what was approved. It is checked when the package is made and again
// right before each dispatch (the package is made at the approval, the
// dispatch may be much later).
func approvedDesign(designs []Design, w *Work) (*Design, error) {
	v, _ := devBase(w.Step)
	if d := noDesign(w, v); d != nil {
		return d, nil
	}
	var approved *Design
	for i := range designs {
		if designs[i].Version == v {
			approved = &designs[i]
		}
	}
	if approved == nil || approved.Decision == nil || approved.Decision.Kind != "approve" {
		return nil, Invalid(fmt.Sprintf("找不到批准的第 %d 版设计。", v))
	}
	if approved.Changed {
		return nil, Invalid(fmt.Sprintf("批准的第 %d 版设计报告在批准后改过或不见了。研发只按批准时的内容做，请取消这个需求后重新提出，或恢复原文件。", v))
	}
	pinned := map[string]string{}
	for _, s := range approved.Decision.Pinned {
		pinned[s.File] = s.SHA
	}
	for _, s := range approved.Screens {
		if s.File == "" || s.Problem != "" || pinned[s.File] != s.SHA {
			return nil, Invalid(fmt.Sprintf("批准的第 %d 版设计稿「%s」在批准后改过或不见了。研发只按批准时的内容做，请恢复原文件。", v, s.Name))
		}
	}
	return approved, nil
}

// needPackage is a need step's package.
func needPackage(w *Work, handoff, project string) string {
	a := w.Step.Member
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	auto := w.Step.Attempt.Mode != "manual"
	dir := filepath.Join(handoff, needDir(w))
	report := filepath.Join(handoff, reportOf(w))
	if w.Step.Kind == StepFix {
		p("# 修复任务包 · %s · 第 %d 轮", Code(w.ID), w.Step.Round)
	} else if w.Step.Kind == StepRecheck {
		p("# 复验任务包 · %s · 第 %d 次复验", Code(w.ID), w.Step.Round)
	} else if w.Step.Kind == StepTest {
		n, _ := testOf(w.Step)
		p("# 测试任务包 · %s · 成品第 %d 版", Code(w.ID), n)
	} else if w.Step.Kind == StepDevelop && research(w) {
		p("# 调研任务包 · %s · 调研整理", Code(w.ID))
	} else if w.Step.Kind == StepDevelop {
		v, _ := devBase(w.Step)
		if v == 0 {
			p("# 研发任务包 · %s · %s", Code(w.ID), NeedFlowNames[w.NeedFlow])
		} else {
			p("# 研发任务包 · %s · 设计第 %d 版", Code(w.ID), v)
		}
	} else {
		if planStep(w.Step) {
			p("# 方案任务包 · %s · 第 %d 版", Code(w.ID), w.Step.Round)
		} else {
			p("# 设计任务包 · %s · 第 %d 版", Code(w.ID), w.Step.Round)
		}
	}
	p("")
	if auto {
		p("> AgentRelay 生成。AgentRelay 会在成员的会话里自动开始这一步，按团队配置的权限、模型和预算执行。")
	} else {
		p("> AgentRelay 生成。这是手动交接：复制指令不等于已派发，AgentRelay 不会启动或唤醒任何 AI 会话，也无法强制控制用量。")
	}
	p("")
	p("## 任务")
	p("")
	p("- 任务：%s　%s", Code(w.ID), w.Title)
	if w.Step.Kind == StepFix {
		p("- 步骤：S-%d（隔离修复）", w.Step.ID)
	} else if w.Step.Kind == StepRecheck {
		p("- 步骤：S-%d（复验）", w.Step.ID)
	} else if w.Step.Kind == StepTest {
		p("- 步骤：S-%d（独立测试）", w.Step.ID)
	} else if w.Step.Kind == StepDevelop && research(w) {
		p("- 步骤：S-%d（调研）", w.Step.ID)
	} else if w.Step.Kind == StepDevelop {
		p("- 步骤：S-%d（研发实现）", w.Step.ID)
	} else {
		p("- 步骤：S-%d（产品与设计）", w.Step.ID)
	}
	p("- 尝试：A-%d", w.Step.Attempt.ID)
	p("- 成员：%s（%s）", a.Name, memberLine(a))
	p("- 项目：%s", project)
	p("- 流程版本：%d", w.Flow)
	p("")
	p("## 先读")
	p("")
	p("- %s", filepath.Join(handoff, sourceOf(w)))
	p("")
	if w.Step.Kind == StepFix || w.Step.Kind == StepRecheck {
		loopPackage(w, handoff, project, p)
	} else if w.Step.Kind == StepTest {
		n, sum := testOf(w.Step)
		p("## 怎么做")
		p("")
		p("1. 先读测试交接的「一、验收依据」，写下你自己的检查清单，每一项都会写进报告的「检查项与证据」。")
		p("2. 清单写好后，再读「二、研发自测」。研发没有实测的项保持「尚未实测」，你实测了才能写「实测通过」。")
		p("3. 在测试副本 %s 里逐项核对成品第 %d 版（摘要 %s），能实际运行的就实际运行，记录做了什么、看到了什么；做不到的写明缺什么。", w.Snapshot, n, short(sum))
		p("4. 把报告写到 %s。", report)
		p("")
		p("## 权限")
		p("")
		p("- 只在测试副本 %s 里读代码、跑命令。研发的副本和项目 %s 的工作区都不在这次范围：不要在那里跑命令、改文件或切换分支。", w.Snapshot, project)
		p("- 只写这份报告和测试副本里的临时文件；不修改业务代码，不推送，不合并，不发布。")
		p("- 体验通过不等于质量通过；报告的结论只供用户核对，不会自动推进或触发任何授权。")
		p("")
		p("## 报告格式")
		p("")
	} else if w.Step.Kind == StepDevelop && research(w) {
		p("## 怎么做")
		p("")
		p("1. 先读上面的调研交接，看清楚用户要知道什么。一句话里有几件事的，分开答。")
		p("2. 读独立副本 %s 里的代码和文档，需要时读用户提到的其他目录，只读。项目 %s 的工作区可能有用户没提交的改动：不要在那里改文件或切换分支。", w.Snapshot, project)
		p("3. 先写结论，再写正文：能列成表的列成表（Markdown 表格），每个结论写清楚依据。")
		p("4. 把报告写到 %s。用户收下后，AgentRelay 把它存进项目的 docs/调研/ 里。", report)
		p("")
		p("## 权限")
		p("")
		p("- 只写这份报告；不改、不挪、不删项目里和别处的任何文件。")
		p("- 不推送、不合并、不发布。")
		p("")
		p("## 报告格式")
		p("")
	} else if w.Step.Kind == StepDevelop {
		copy := w.Snapshot
		p("## 怎么做")
		p("")
		if direct(w) && w.NeedFlow == NeedFix {
			p("1. 先读上面的研发交接，在独立副本里按用户说的复现问题，记下复现步骤。")
		} else if direct(w) {
			p("1. 先读上面的研发交接，看清楚用户要改什么。这件事没有设计稿。")
		} else {
			p("1. 先读上面的研发交接，逐条看研发验收要点和设计稿。")
		}
		p("2. 在独立副本 %s 里实现，只在那里改文件、跑命令。项目 %s 的工作区可能有用户没提交的改动：不要在那里改文件、跑命令或切换分支。", copy, project)
		if solo(w) {
			p("3. 没有单独验收，自测要做全：每一条研发验收要点都实际运行，记下做了什么、看到了什么；项目已有的相关测试也跑一遍。")
		} else {
			p("3. 能实际运行的自测就实际运行，记下做了什么、看到了什么。")
		}
		p("4. 把交付说明写到 %s。", report)
		p("")
		p("## 权限")
		p("")
		p("- 可以改：独立副本 %s 里的文件，以及交付说明。", copy)
		p("- 不推送、不合并、不发布，不改项目工作区，不删除独立副本本身。")
		p("")
		p("## 交付说明格式")
		p("")
	} else if planStep(w.Step) {
		p("## 怎么做")
		p("")
		p("1. 先读需求和用户的意见。只有影响功能行为或成本、而且你没法自己定的问题才问，所有问题一次问完（最多 3 个），每个问题给 2–4 个选项，标出你推荐的一个。")
		p("2. 没有要问的，就写产品方案：做什么、不做什么、交互流程，再写研发验收要点。这一版只写方案，不画设计稿；用户批准方案后，下一版再画。")
		p("3. 把方案报告写到 %s。", report)
		p("")
		p("## 权限")
		p("")
		p("- 只写 %s 这个文件夹里的方案报告。", dir)
		p("- 不改项目代码，不推送，不合并，不发布，不开始研发。")
		p("")
		p("## 方案报告格式")
		p("")
	} else {
		p("## 怎么做")
		p("")
		p("1. 先读需求和用户的意见。只有影响功能行为或成本、而且你没法自己定的问题才问，所有问题一次问完（最多 3 个），每个问题给 2–4 个选项，标出你推荐的一个。")
		p("2. 没有要问的，就整理方案要点、研发验收要点，画静态设计稿。设计稿是图片（PNG、JPG、WebP 或 SVG），放在 %s 里，最多 %d 张；小改动可以只写文字方案。", dir, maxScreens)
		p("3. 把设计报告写到 %s。", report)
		p("")
		p("## 权限")
		p("")
		p("- 只写 %s 这个文件夹里的设计报告和设计稿。", dir)
		p("- 不改项目代码，不推送，不合并，不发布，不开始研发。")
		p("")
		p("## 设计报告格式")
		p("")
	}
	b.WriteString(needHeaderFormat(w))
	return b.String()
}

// needHeaderFormat is the format part of a need step's package (also the
// request to fix a header).
func needHeaderFormat(w *Work) string {
	want, verdicts := needWant(w)
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p("报告开头保留下面几行（冒号后照填）：")
	p("")
	p("```")
	for _, f := range want {
		p("%s：%s", f.key, f.value)
	}
	p("结论：%s", strings.Join(verdicts, "、")+" 选一个")
	if w.Step.Kind == StepDesign && w.Step.Round == 1 {
		p("需求名称：（可选）十个字左右的名字")
	}
	p("补充：（可选）一句话说明")
	p("```")
	p("")
	if w.Step.Kind == StepFix || w.Step.Kind == StepRecheck {
		loopHeaderFormat(w, p, &b)
		return b.String()
	}
	if w.Step.Kind == StepTest {
		p("「结论」这一行只写「%s」中的一个词，不加括号、标点或别的字。", strings.Join(verdicts, "」「"))
		p("")
		b.WriteString(evidenceFormat)
		p("")
		loopHeaderFormat(w, p, &b)
		return b.String()
	}
	if w.Step.Kind == StepDevelop && research(w) {
		p("然后写这几节：")
		p("")
		p("```")
		p("## 结论")
		p("- 一两句话：用户最想知道的答案")
		p("")
		p("## 正文")
		p("| 列一 | 列二 | 列三 |")
		p("|---|---|---|")
		p("| … | … | … |")
		p("- 每个结论的依据")
		p("")
		p("## 要你定")
		p("- 做法一：做什么；后果（好撤回、要先处理什么）")
		p("- 做法二：…")
		p("")
		p("## 怎么得出的")
		p("- 读了哪些文件、跑了哪些只读命令")
		p("```")
		p("")
		p("「要你定」只在用户的话里有要挪文件、改代码这类你没做的事时写，每种做法一行，最多 3 种；没有就不写这一节。没做完就把结论写「未完成」，说明卡在哪里。")
		return b.String()
	}
	if w.Step.Kind == StepDevelop {
		p("然后写这几节：")
		p("")
		p("```")
		p("## 改动摘要")
		p("- 改了什么，在哪些文件")
		p("")
		p("## 自测检查项")
		p("")
		p("| 检查内容 | 结果 | 验证记录 |")
		p("|---|---|---|")
		p("| 一条研发验收要点 | 实测通过 | 做了什么、看到了什么 |")
		p("")
		p("## 验收要点逐条对照")
		p("- 研发验收要点原文：对应的测试名或证据")
		p("- 另一条研发验收要点：未覆盖（为什么）")
		p("")
		p("## 怎么体验")
		p("- 用户怎么打开、运行或查看成品")
		p("```")
		p("")
		p("「验收要点逐条对照」把上面研发交接里的每一条研发验收要点都写一行，冒号后写对应的测试名、命令或证据；没对上的写「未覆盖」和原因，不要漏条。用户在成品页最先看这一节。")
		p("")
		p("相关测试跑两次：一次在独立副本的隔离环境里，一次在本机默认环境（不改 TMPDIR、HOME）。两次的结果都写进自测检查项，「验证记录」里写明是哪种环境；只在一种环境里跑过的，写清楚为什么。")
		p("")
		p("「结果」只写：实测通过、模拟通过、失败、未验证。没有实际运行过的不要写「实测通过」。没做完就把结论写「未完成」，说明卡在哪里。改动超出批准的设计时，结论写「超出设计」。")
		p("")
		p("有界面的改动，再写这两节（可选，用户在成品页看）：")
		p("")
		p("```")
		p("## 截图与录屏")
		p("| 编号 | 画面 | 文件 | 来源 |")
		p("|---|---|---|---|")
		p("| 01 | 画面名称 | 01-name.png | 真实运行 |")
		p("| 02 | 操作录屏 | 02-flow.mp4 | 模拟 |")
		p("")
		p("## 本机试用")
		p("- 版本：成品第 %d 版", w.Step.Round)
		p("- 设备：哪台模拟器或浏览器")
		p("- 身份：测试账号（不用用户的真实账号）")
		p("- 环境：本地或测试环境（不连生产）")
		p("- 演示数据：合成数据")
		p("- 打开方式：http://127.0.0.1:端口/路径")
		p("```")
		p("")
		p("截图（PNG、JPG、WebP）和录屏（MP4、WebM）和交付说明放在同一个文件夹里（或它下面的子文件夹，写相对路径，例如 shots/01-home.png；不放进独立副本，不用链接或 ..），每个不超过 100 MB；「来源」只写真实运行、模拟或设计示意。本机试用只写已经在这台 Mac 上跑着的测试实例，不要为了它安装、切换账号、连生产或开放公网。纯后端改动写一节「请求与响应样例」，放可复核的请求、响应和验证结果。")
		return b.String()
	}
	if planStep(w.Step) {
		p("结论是「方案完成」时，写这几节：")
		p("")
		p("```")
		if w.Step.Round > 1 {
			p("## 本轮变化")
			p("- 这一版相对上一版改了什么，怎么回应了用户的意见")
			p("")
		}
		p("## 方案要点")
		p("- 做什么，一两句话一条")
		p("")
		p("## 不做什么")
		p("- 这次明确不做的，一条一行")
		p("")
		p("## 交互流程")
		p("- 用户从哪里进、怎么操作、看到什么，一步一行")
		p("")
		p("## 研发验收要点")
		p("- 研发做完后要核对的点，一条一行")
		p("```")
		p("")
		p("结论是「需要你决定」时，只写问题：")
		p("")
		p("```")
		p("## 需要你决定")
		p("### 一个问题？")
		p("- 选项一（推荐）：选了会怎样")
		p("- 选项二：选了会怎样")
		p("```")
		return b.String()
	}
	p("结论是「设计完成」时，写这几节：")
	p("")
	p("```")
	if w.Step.Round > 1 {
		p("## 本轮变化")
		p("- 这一版相对上一版改了什么，怎么回应了用户的意见")
		p("")
	}
	p("## 方案要点")
	p("- 一两句话一条")
	p("")
	p("## 研发验收要点")
	p("- 研发做完后要核对的点，一条一行")
	p("")
	p("## 设计稿")
	p("| 编号 | 画面 | 文件 |")
	p("|---|---|---|")
	p("| 01 | 画面名称 | 01-name.png |")
	p("```")
	p("")
	p("结论是「需要你决定」时，只写问题，不画设计稿：")
	p("")
	p("```")
	p("## 需要你决定")
	p("### 一个问题？")
	p("- 选项一（推荐）：选了会怎样")
	p("- 选项二：选了会怎样")
	p("```")
	return b.String()
}

// needInstruction is the instruction of a need step (copied or sent).
func needInstruction(w *Work, handoff string) string {
	if w.Step.Kind == StepFix || w.Step.Kind == StepRecheck {
		return loopInstruction(w, handoff)
	}
	if w.Step.Kind == StepTest {
		n, _ := testOf(w.Step)
		return fmt.Sprintf("请以独立验收成员「%s」的身份，在这个会话里完成 AgentRelay 协作任务 %s 的独立测试：只测用户通过体验的成品第 %d 版。\n"+
			"先读任务包：%s\n先按验收依据写检查清单，再读研发自测；研发没有实测的项保持「尚未实测」。\n"+
			"在测试副本 %s 里跑命令，不改研发副本和项目工作区。\n"+
			"报告写到：%s，开头按任务包里的格式填写任务、步骤、尝试、验收人、送验版本和结论，再写「检查项与证据」和「发现的问题」。\n"+
			"不改业务代码，不推送、不合并、不发布。",
			w.Step.Member.Name, Code(w.ID), n, filepath.Join(handoff, packageOf(w)), w.Snapshot, filepath.Join(handoff, reportOf(w)))
	}
	if w.Step.Kind == StepDevelop && research(w) {
		return fmt.Sprintf("请以调研成员「%s」的身份，在这个会话里完成 AgentRelay 协作任务 %s 的调研：只读，交一份报告给用户看结论。\n"+
			"先读任务包：%s\n在独立副本 %s 里读代码和文档，只跑只读的命令；不改、不挪、不删任何文件。\n"+
			"报告写到：%s，开头按任务包里的格式填写任务、步骤、尝试、调研人、设计版本和结论，再写结论、正文和怎么得出的。\n"+
			"不推送、不合并、不发布。",
			w.Step.Member.Name, Code(w.ID), filepath.Join(handoff, packageOf(w)), w.Snapshot, filepath.Join(handoff, reportOf(w)))
	}
	if w.Step.Kind == StepDevelop && direct(w) {
		what := "改动：按用户说的直接改，没有设计稿，改动尽量小"
		if w.NeedFlow == NeedFix {
			what = "修问题：先复现用户报的问题，再修，补一条回归测试"
		}
		if solo(w) {
			what = "改动：按用户说的直接改，没有设计稿，也没有单独验收，自测要做全"
		}
		return fmt.Sprintf("请以研发成员「%s」的身份，在这个会话里完成 AgentRelay 协作任务 %s 的%s。\n"+
			"先读任务包：%s\n在独立副本 %s 里改文件、跑命令，不改项目工作区里的文件。\n"+
			"交付说明写到：%s，开头按任务包里的格式填写任务、步骤、尝试、研发人、设计版本和结论，再写改动摘要、自测检查项和怎么体验。\n"+
			"不推送、不合并、不发布。",
			w.Step.Member.Name, Code(w.ID), what, filepath.Join(handoff, packageOf(w)), w.Snapshot, filepath.Join(handoff, reportOf(w)))
	}
	if w.Step.Kind == StepDevelop {
		v, _ := devBase(w.Step)
		return fmt.Sprintf("请以研发成员「%s」的身份，在这个会话里完成 AgentRelay 协作任务 %s 的研发实现：只按用户批准的设计第 %d 版实现。\n"+
			"先读任务包：%s\n在独立副本 %s 里改文件、跑命令，不改项目工作区里的文件。\n"+
			"交付说明写到：%s，开头按任务包里的格式填写任务、步骤、尝试、研发人、设计版本和结论，再写改动摘要、自测检查项和怎么体验。\n"+
			"不推送、不合并、不发布。",
			w.Step.Member.Name, Code(w.ID), v, filepath.Join(handoff, packageOf(w)), w.Snapshot, filepath.Join(handoff, reportOf(w)))
	}
	if planStep(w.Step) {
		return fmt.Sprintf("请以产品成员「%s」的身份，在这个会话里完成 AgentRelay 协作任务 %s 的方案第 %d 版。\n"+
			"先读任务包：%s\n先想清楚有没有必须由用户决定的问题：有就一次问完，没有就写产品方案：做什么、不做什么、交互流程和研发验收要点。这一版不画设计稿。\n"+
			"方案报告写到：%s，开头按任务包里的格式填写任务、步骤、尝试、设计人、设计版本和结论。\n"+
			"只写这个文件夹，不改项目代码，不开始研发。",
			w.Step.Member.Name, Code(w.ID), w.Step.Round, filepath.Join(handoff, packageOf(w)), filepath.Join(handoff, reportOf(w)))
	}
	return fmt.Sprintf("请以产品成员「%s」的身份，在这个会话里完成 AgentRelay 协作任务 %s 的设计第 %d 版。\n"+
		"先读任务包：%s\n先想清楚有没有必须由用户决定的问题：有就一次问完，没有就整理方案、研发验收要点，画静态设计稿（图片放在 %s 里）。\n"+
		"设计报告写到：%s，开头按任务包里的格式填写任务、步骤、尝试、设计人、设计版本和结论。\n"+
		"只写这个文件夹，不改项目代码，不开始研发。",
		w.Step.Member.Name, Code(w.ID), w.Step.Round, filepath.Join(handoff, packageOf(w)), filepath.Join(handoff, needDir(w)), filepath.Join(handoff, reportOf(w)))
}

// needPrompt is what AgentRelay sends into the member's session for a need
// step.
func needPrompt(w *Work, handoff, project string, m Member) string {
	var b strings.Builder
	step := "产品与设计"
	switch w.Step.Kind {
	case StepDevelop:
		step = "研发实现"
		if research(w) {
			step = "调研"
		}
	case StepTest:
		step = "独立测试"
	case StepFix:
		step = "隔离修复"
	case StepRecheck:
		step = "复验"
	}
	fmt.Fprintf(&b, "这是 AgentRelay 自动派发的协作任务 %s（AI 团队「%s」步骤），不是用户在 IDE 里发的消息。\n", Code(w.ID), step)
	if w.Step.Kind == StepFix {
		fmt.Fprintf(&b, "修复副本：%s（从被测版本复制，AgentRelay 已经准备好）。先 cd 到修复副本里，只在那里改文件、跑命令。原测试报告和证据只读，项目 %s 的工作区不在范围：不要在那里改文件、跑命令或切换分支。\n", w.Snapshot, project)
	} else if w.Step.Kind == StepRecheck {
		fmt.Fprintf(&b, "复验副本：%s（要复验的那一版，AgentRelay 已经复制好）。先 cd 到复验副本里，在那里读代码、跑命令。项目 %s 的工作区不在范围：不要在那里改文件、跑命令或切换分支。\n", w.Snapshot, project)
	} else if w.Step.Kind == StepTest {
		fmt.Fprintf(&b, "测试副本：%s（用户体验过的那一版成品，AgentRelay 已经复制好）。先 cd 到测试副本里，在那里读代码、跑命令。项目 %s 的工作区和研发的副本都不在这次范围：不要在那里改文件、跑命令或切换分支。\n", w.Snapshot, project)
	} else if w.Step.Kind == StepDevelop && research(w) {
		fmt.Fprintf(&b, "独立副本：%s（AgentRelay 已经从项目导出好）。先 cd 到独立副本里，在那里读代码、跑只读的命令。这一步只读：不改、不挪、不删任何文件；项目 %s 的工作区不要动。\n", w.Snapshot, project)
	} else if w.Step.Kind == StepDevelop {
		fmt.Fprintf(&b, "独立副本：%s（AgentRelay 已经从项目导出好）。先 cd 到独立副本里，在那里改文件、跑命令。项目 %s 的工作区可能有用户没提交的改动：不要在那里改文件、跑命令或切换分支。\n", w.Snapshot, project)
	} else {
		fmt.Fprintf(&b, "项目：%s。可以读项目里的代码了解现状，但不要改它。\n", project)
	}
	if r := strings.TrimSpace(m.Prompt); r != "" {
		fmt.Fprintf(&b, "\n你的角色（%s）：\n%s\n\n", m.Name, r)
	}
	b.WriteString(needInstruction(w, handoff))
	b.WriteString("\n写不进报告文件时，把报告全文作为这一轮的最后回复。做完就结束这一轮，不要等用户回复。")
	return b.String()
}

// pastDesign starts the reason of a develop step whose change goes past
// the approved design (等你审核设计).
const pastDesign = "研发说这一版超出了已批准的设计"

// needReason is the reason of a need step whose report was accepted.
func needReason(w *Work, verdict, how string) string {
	switch w.Step.Kind {
	case StepFix, StepRecheck:
		return loopReason(w, verdict, how)
	case StepDevelop:
		if research(w) {
			if verdict == "未完成" {
				return "调研报告：未完成（" + how + "）。请看报告里卡在哪里。"
			}
			return fmt.Sprintf("调研成员交了报告（第 %d 版，%s），等你看结论。只读，没有改文件，也不会合进 main。", w.Step.Round, how)
		}
		if readOnly(w) && verdict == "已完成" {
			return fmt.Sprintf("研发交了第 %d 版（%s），没有改任何文件：交上来的是一份只读的回答或梳理。等你看结论、选下一步。", w.Step.Round, how)
		}
		switch verdict {
		case "未完成":
			return "研发交付说明：未完成（" + how + "）。请看交付说明里卡在哪里。"
		case "超出设计":
			return pastDesign + "（" + how + "），不能当成新版体验或送测。请决定交产品改设计，还是让研发按已批准的设计重做。"
		}
		return fmt.Sprintf("研发已交付成品第 %d 版（%s），等你体验。不会自动送测。", w.Step.Round, how)
	case StepTest:
		n, _ := testOf(w.Step)
		return fmt.Sprintf("质量成员的结论：%s（成品第 %d 版，%s）。只供你核对：体验通过和测试结论都不是上线授权。", verdict, n, how)
	}
	if verdict == "需要你决定" {
		return fmt.Sprintf("产品成员有问题要你决定（第 %d 版，%s）。", w.Step.Round, how)
	}
	if verdict == "方案完成" {
		return fmt.Sprintf("方案第 %d 版已交付（%s），等你审核。批准后产品成员再画设计稿。", w.Step.Round, how)
	}
	return fmt.Sprintf("设计第 %d 版已交付（%s），等你审核。", w.Step.Round, how)
}

// needReported is the event text of a need step's accepted report.
func needReported(w *Work, verdict, cost string, executed bool) string {
	by := "手动回填的"
	if executed {
		by = "AgentRelay 执行完了这一步" + cost + "，收到"
	} else {
		by = "收到" + by
	}
	switch {
	case w.Step.Kind == StepFix || w.Step.Kind == StepRecheck:
		return loopReported(w, verdict, by)
	case w.Step.Kind == StepDevelop && verdict == "超出设计":
		return by + "研发交付说明，结论「超出设计」：这一版不当成新版，等你决定交产品改设计还是按已批准的设计重做。没有推送或合并。"
	case w.Step.Kind == StepDevelop && readOnly(w) && verdict == "已完成":
		return by + fmt.Sprintf("研发交付说明（第 %d 版），结论「%s」，已核对任务、步骤、尝试和研发人。没有改任何文件，按只读的回答给你看：不送测，也不合进 main，等你选下一步。", w.Step.Round, verdict)
	case w.Step.Kind == StepDevelop && research(w):
		return by + fmt.Sprintf("调研报告（第 %d 版），结论「%s」，已核对任务、步骤、尝试和调研人。按「调研整理」走：只读，等你看结论；不测试，也不合进 main。", w.Step.Round, verdict)
	case w.Step.Kind == StepDevelop && solo(w):
		return by + fmt.Sprintf("研发交付说明（成品第 %d 版），结论「%s」，已核对任务、步骤、尝试和研发人。按「一个人干」走：没有单独验收，等你看结果；你同意了才合进 main，没有推送或合并。", w.Step.Round, verdict)
	case w.Step.Kind == StepDevelop && direct(w):
		return by + fmt.Sprintf("研发交付说明（成品第 %d 版），结论「%s」，已核对任务、步骤、尝试和研发人。按「%s」走：做完了就自动交给验收测试，没有推送或合并。", w.Step.Round, verdict, NeedFlowNames[w.NeedFlow])
	case w.Step.Kind == StepDevelop:
		return by + fmt.Sprintf("研发交付说明（成品第 %d 版），结论「%s」，已核对任务、步骤、尝试、研发人和设计版本。等你体验，不会自动送测，也没有推送或合并。", w.Step.Round, verdict)
	case w.Step.Kind == StepTest:
		n, _ := testOf(w.Step)
		return by + fmt.Sprintf("质量成员的测试报告（成品第 %d 版），结论「%s」，已核对任务、步骤、尝试、验收人和版本。不含合并、发布或上线授权。", n, verdict)
	case verdict == "需要你决定":
		return by + fmt.Sprintf("产品成员的问题（第 %d 版），等你回答；等待期间不调用模型。", w.Step.Round)
	case verdict == "方案完成":
		return by + fmt.Sprintf("方案第 %d 版，已核对任务、步骤、尝试、设计人和版本。等你审核；批准后才画设计稿，研发不会开始。", w.Step.Round)
	}
	return by + fmt.Sprintf("设计第 %d 版，已核对任务、步骤、尝试、设计人和版本。等你审核；批准前不会开始研发。", w.Step.Round)
}

// designRecords are the screens of an accepted design report to record as
// artifacts (read before the transaction).
func designRecords(env Env, w *Work, text string) []Screen {
	if w.SourceKind != "need" || w.Step.Kind != StepDesign {
		return nil
	}
	d := parseDesign(text)
	screens, _ := designScreens(env.Handoff, needDir(w), d.Screens)
	var out []Screen
	for _, s := range screens {
		if s.File != "" {
			out = append(out, s)
		}
	}
	return out
}

// recordDesign records the screens and, on the first version, the name
// the product member gave the need, in the report's transaction.
func recordDesign(ctx context.Context, tx *sql.Tx, w *Work, text string, screens []Screen, origin string, now int64) error {
	if w.SourceKind != "need" || w.Step.Kind != StepDesign {
		return nil
	}
	for _, s := range screens {
		if err := artifact(ctx, tx, w.ID, w.Step.ID, w.Step.Attempt.ID, "design", s.File, s.SHA, 0, origin, false, now); err != nil {
			return err
		}
		// Per version and path (team_artifact keeps one per content): the
		// basis for showing and approving this version's screens.
		if _, err := tx.ExecContext(ctx, `INSERT INTO team_screen(task_id,step_id,attempt_id,path,sha256,at) VALUES(?,?,?,?,?,?)
 ON CONFLICT(step_id,path) DO UPDATE SET attempt_id=excluded.attempt_id,sha256=excluded.sha256,at=excluded.at`,
			w.ID, w.Step.ID, w.Step.Attempt.ID, s.File, s.SHA, now); err != nil {
			return err
		}
	}
	if t := parseDesign(text).Title; w.Step.Round == 1 && label(t) {
		_, err := tx.ExecContext(ctx, "UPDATE team_task SET title=? WHERE id=?", t, w.ID)
		return err
	}
	return nil
}

// Delivery is what the develop step left in its isolated copy.
type Delivery struct {
	Copy    string   `json:"copy"`
	Base    string   `json:"base"`
	Version int      `json:"version"`
	Changed []string `json:"changed"`
	More    int      `json:"more,omitempty"` // changed files not listed
	// Digest is the content digest of the changes (the product version
	// as it is now); From the product version this copy went on from.
	Digest string `json:"digest,omitempty"`
	From   int    `json:"from,omitempty"`
}

// deliveryOf compares the develop step's copy with what was exported.
func deliveryOf(handoff string, w *Work) *Delivery {
	if w.SourceKind != "need" || w.Step.Kind != StepDevelop || handoff == "" {
		return nil
	}
	v, base := devBase(w.Step)
	rel, ok := copyAt(handoff, copyNames(w), base)
	if !ok {
		return nil
	}
	d := &Delivery{Copy: filepath.Join(handoff, rel), Base: base, Version: v, Changed: []string{}, From: devFrom(w.Step)}
	changed, sum, ok := changesOf(handoff, rel)
	if !ok {
		return d
	}
	d.Digest = sum
	if len(changed) > 50 {
		d.More, changed = len(changed)-50, changed[:50]
	}
	d.Changed = append(d.Changed, changed...)
	return d
}
