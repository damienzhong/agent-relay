package team

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The test loop (P2.3.4) on synthetic data, the reports handed in as the
// members would write them. No AI runs: every step is either handed in
// here or checked for not being dispatched.

// The checks of the synthetic test, in order.
var loopChecks = []string{"邀请入口与链接", "成员权限与跨账号访问", "大字号与小屏适配", "已有记账功能回归"}

// row is one check row: name and result word.
type row struct{ item, result string }

func rows(results ...string) []row {
	var out []row
	for i, r := range results {
		out = append(out, row{loopChecks[i], r})
	}
	return out
}

// loopReport is a test or recheck report body: the checks, the problems
// (each "code|title|kind|checks|repro"), the options of decide problems
// and the carried checks ("item|from|reason").
func loopReport(verdict string, checks []row, problems []string, options map[string][]string, carried []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "结论：%s\n\n## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n", verdict)
	for _, c := range checks {
		fmt.Fprintf(&b, "| %s | %s | 在合成环境里跑了 |\n", c.item, c.result)
	}
	b.WriteString("\n## 发现的问题\n\n| 编号 | 问题 | 类型 | 影响的检查项 | 复现步骤 |\n|---|---|---|---|---|\n")
	if len(problems) == 0 {
		b.WriteString("| 无 | | | | |\n")
	}
	for _, p := range problems {
		fmt.Fprintf(&b, "| %s |\n", strings.ReplaceAll(p, "|", " | "))
	}
	if len(options) > 0 {
		b.WriteString("\n## 需要决定的选项\n")
		for code, opts := range options {
			fmt.Fprintf(&b, "\n### %s\n", code)
			for _, o := range opts {
				fmt.Fprintf(&b, "- %s\n", o)
			}
		}
	}
	if len(carried) > 0 {
		b.WriteString("\n## 沿用的旧证据\n\n| 检查项 | 来源版本 | 不受影响的理由 |\n|---|---|---|\n")
		for _, c := range carried {
			fmt.Fprintf(&b, "| %s |\n", strings.ReplaceAll(c, "|", " | "))
		}
	}
	return b.String()
}

const smallScreen = "Q1|大字号下有效期提示显示不全|可修复|大字号与小屏适配|320pt 宽、150% 字号打开邀请页"

// fixText is a fix report body.
func fixText(verdict, fixed, important string) string {
	return fmt.Sprintf("结论：%s\n修复的问题：%s\n重要变更：%s\n\n## 改动摘要\n- 有效期提示改成自动换行\n\n## 修复者自测\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 大字号与小屏适配 | 实测通过 | 320pt、150%% 字号下完整显示 |\n", verdict, fixed, important)
}

// tested has the owner pass product version 1 and the tester's step
// ready; the executor's isolation is verified.
func (n *needFx) tested(goal string) (int64, *Work) {
	n.t.Helper()
	n.env.Isolation = func(context.Context, Member) string { return "" }
	id, w := n.delivered(goal)
	n.decideProduct(id, Decide{Step: w.Products[0].Step, Kind: "approve"})
	return id, n.state(id, "ready")
}

// fixInCopy writes the fix into the fix step's copy.
func (n *needFx) fixInCopy(id int64, body string) *Work {
	n.t.Helper()
	w := n.get(id)
	if w.Step.Kind != StepFix || w.Snapshot == "" {
		n.t.Fatalf("not a fix step: %+v %q", w.Step, w.Snapshot)
	}
	if err := os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte(body), 0o600); err != nil {
		n.t.Fatal(err)
	}
	return w
}

func fileSHA(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return Digest(b)
}

func (n *needFx) runs() int {
	var c int
	n.db.QueryRow("SELECT COUNT(*) FROM team_run").Scan(&c)
	return c
}

// 场景 1 普通修复成功：只有「可修复」问题进修复步骤；修复在新的独立会话里、只写
// 本轮修复副本；原测试报告和证据不变；修好后复验修复副本这一版、只测受影响的
// 检查项（修复者自测）；沿用的检查项写明理由；评估建议上线，没有发布入口。
func TestLoopFixSucceeds(t *testing.T) {
	n := newNeedFx(t, false)
	marker := filepath.Join(n.env.Places.Project, "uncommitted.txt")
	os.WriteFile(marker, []byte("WIP"), 0o600)
	id, w := n.tested("加一个邀请家人的入口")
	testStep := w.Step.ID
	n.deliver(id, loopReport("退回", rows("实测通过", "实测通过", "失败", "实测通过"), []string{smallScreen}, nil, nil))
	w = n.state(id, "ready")
	if w.Step.Kind != StepFix || w.Step.Round != 1 || w.Step.MemberID != n.qa.ID || w.Label != "等修复开始" {
		t.Fatalf("fix step %+v %q", w.Step, w.Label)
	}
	testReport := filepath.Join(n.env.Handoff, "agentrelay", Code(id), "test-r1", fmt.Sprintf("report-a%d.md", w.Step.Attempt.ID-1))
	before := fileSHA(t, testReport)
	if b, _ := os.ReadFile(filepath.Join(w.Snapshot, "src", "invite.go")); !strings.Contains(string(b), "V1") {
		t.Fatalf("fix copy is not the tested version: %s", b)
	}
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if !strings.Contains(string(src), "Q1 大字号下有效期提示显示不全") || !strings.Contains(string(src), "不能删改或放宽") {
		t.Fatalf("fix source:\n%s", src)
	}
	j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0)
	if err != nil || problem != "" || j == nil || j.Session != "" || j.Own || len(j.Writable) != 1 || j.Writable[0] != filepath.Join(n.env.Handoff, needDir(w)) ||
		!strings.Contains(j.Prompt, "隔离修复") || !strings.Contains(j.Prompt, w.Snapshot) {
		t.Fatalf("fix prepare %+v %q %v", j, problem, err)
	}
	n.fixInCopy(id, "package export // V1 fixed\n")
	n.deliver(id, fixText("已修复", "Q1", "否"))
	w = n.state(id, "ready")
	if w.Step.Kind != StepRecheck || w.Step.MemberID != n.qa.ID || w.Label != "等复验开始" {
		t.Fatalf("recheck %+v %q", w.Step, w.Label)
	}
	_, sum := stepFrom(w.Step)
	if p := n.get(id).Assessment; p == nil || sum == p.Experienced {
		t.Fatalf("recheck version is the experienced one: %s", sum)
	}
	src, _ = os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	scope := string(src)[strings.Index(string(src), "只复测这些检查项"):strings.Index(string(src), "原始失败")]
	if !strings.Contains(scope, "大字号与小屏适配") || strings.Contains(scope, "已有记账功能回归") || !strings.Contains(string(src), "修复者自测实测通过") {
		t.Fatalf("recheck source:\n%s", src)
	}
	if fileSHA(t, testReport) != before {
		t.Fatal("the test report changed during the fix")
	}
	n.deliver(id, loopReport("通过", rows("", "", "实测通过")[2:3], nil, nil, []string{
		"邀请入口与链接|成品第 1 版|这次只改了有效期提示的排版，没碰邀请入口",
		"成员权限与跨账号访问|成品第 1 版|权限代码没有改动",
		"已有记账功能回归|成品第 1 版|记账模块没有改动"}))
	w = n.state(id, "pending")
	a := w.Assessment
	if a == nil || a.Verdict != "release" || w.Label != "评估完成" || a.Measured != 4 || len(a.Rounds) != 1 || !a.Rounds[0].Passed || !a.Rounds[0].Self ||
		a.Target == a.Experienced || len(a.Diff) != 1 || a.Diff[0] != "修改 src/invite.go" || !strings.Contains(a.Reason, "另行授权") {
		t.Fatalf("assessment %+v label %q", a, w.Label)
	}
	for _, c := range a.Checks {
		if c.Item != "大字号与小屏适配" && c.Carried == "" {
			t.Fatalf("carried without reason %+v", c)
		}
	}
	if fileSHA(t, testReport) != before {
		t.Fatal("the test report changed")
	}
	if b, _ := os.ReadFile(marker); string(b) != "WIP" {
		t.Fatal("the work tree changed")
	}
	var steps int
	n.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND id>?", id, testStep).Scan(&steps)
	if steps != 2 || n.runs() != 0 {
		t.Fatalf("steps after the test %d, runs %d", steps, n.runs())
	}
	c, ok, err := AssessCard(n.ctx, n.db, n.env, id)
	if err != nil || !ok || c.Variant != AssessRelease || strings.Contains(c.Body, n.env.Handoff) || !strings.Contains(c.Body, "另行授权") || c.Step != w.Step.ID {
		t.Fatalf("card %+v %v", c, err)
	}
}

// 场景 2 第二轮仍失败：两轮之后同一问题仍在，停止自动修复，暂缓上线、建议转给研
// 发；每一轮的修复副本都保留；重启后轮次照样从记录里数（第 2 轮不会从 1 开始）；
// 交研发后研发的交接带上两轮证据。
func TestLoopSecondRoundFails(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	failing := loopReport("退回", rows("实测通过", "实测通过", "失败", "实测通过"), []string{smallScreen}, nil, nil)
	n.deliver(id, failing)
	n.fixInCopy(id, "package export // try 1\n")
	n.deliver(id, fixText("已修复", "Q1", "否"))
	n.deliver(id, loopReport("退回", rows("", "", "失败")[2:3], []string{smallScreen}, nil, nil))
	// A restart here: the next round is still the second.
	if _, _, err := Recover(n.ctx, n.db, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := AdvanceAll(n.ctx, n.db, func(context.Context, int64) (Env, error) { return n.env, nil }); err != nil {
		t.Fatal(err)
	}
	w := n.state(id, "ready")
	if w.Step.Kind != StepFix || w.Step.Round != 2 || n.steps(id, StepFix) != 2 {
		t.Fatalf("second round %+v", w.Step)
	}
	if a := n.get(id).Assessment; a == nil || a.Label != "修复中" || !strings.Contains(a.Head, "第 2 轮") {
		t.Fatalf("round 2 head %+v", a)
	}
	n.fixInCopy(id, "package export // try 2\n")
	n.deliver(id, fixText("已修复", "Q1", "否"))
	n.deliver(id, loopReport("退回", rows("", "", "失败")[2:3], []string{smallScreen}, nil, nil))
	w = n.state(id, "pending")
	a := w.Assessment
	if a == nil || a.Verdict != "hold" || w.Label != "暂缓上线" || a.Stop == nil || a.Stop.Code != "same" || len(a.Rounds) != 2 || a.Rounds[0].Copy == "" || a.Rounds[1].Copy == "" {
		t.Fatalf("stopped %+v %q", a, w.Label)
	}
	for _, r := range a.Rounds {
		if _, err := os.Stat(r.Copy); err != nil {
			t.Fatalf("round %d copy gone: %v", r.N, err)
		}
	}
	// Advancing again (a replay, a restart) makes no third round.
	if made, _ := Advance(n.ctx, n.db, n.env, id); made || n.steps(id, StepFix) != 2 {
		t.Fatal("a third round")
	}
	c, ok, _ := AssessCard(n.ctx, n.db, n.env, id)
	if !ok || c.Variant != AssessHold || !strings.Contains(c.Body, "已用 2 轮 / 上限 2 轮") {
		t.Fatalf("hold card %+v", c)
	}
	r, err := ActLoop(n.ctx, n.db, n.env, n.team.ID, LoopAct{Task: id, Step: a.Step, Kind: "handoff", Request: n.request()})
	if err != nil || !r.Done {
		t.Fatalf("handoff %+v %v", r, err)
	}
	// The same tap again, and another tap on the old step: one develop step.
	if r, _ := ActLoop(n.ctx, n.db, n.env, n.team.ID, LoopAct{Task: id, Step: a.Step, Kind: "handoff", Request: n.request()}); r.Done {
		t.Fatalf("second handoff %+v", r)
	}
	w = n.state(id, "ready")
	if w.Step.Kind != StepDevelop || w.Step.Round != 2 || n.steps(id, StepDevelop) != 2 {
		t.Fatalf("develop %+v", w.Step)
	}
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if !strings.Contains(string(src), "测试发现的问题") || !strings.Contains(string(src), "第 1 轮修复说明") || !strings.Contains(string(src), "第 2 轮修复说明") || !strings.Contains(string(src), "同一问题连续两轮没解决") {
		t.Fatalf("develop source:\n%s", src)
	}
}

// 场景 3 隔离不可用：执行器写目录隔离没验证，不派发修复，显示交研发处理，零调用；
// 验证之后重新核对才开始修复。
func TestLoopIsolationUnverified(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	n.env.Isolation = func(context.Context, Member) string {
		return "Kiro 的写目录隔离还没有经过真实运行检查"
	}
	n.deliver(id, loopReport("退回", rows("实测通过", "实测通过", "失败", "实测通过"), []string{smallScreen}, nil, nil))
	w := n.state(id, "pending")
	a := w.Assessment
	if n.steps(id, StepFix) != 0 || a.Stop == nil || a.Stop.Code != "isolation" || w.Label != "暂缓上线" || !strings.Contains(a.Head, "交研发处理") {
		t.Fatalf("isolation %+v %q", a, w.Label)
	}
	if ids, _ := Ready(n.ctx, n.db); len(ids) != 0 || n.runs() != 0 {
		t.Fatal("dispatched without isolation")
	}
	if c, ok, _ := AssessCard(n.ctx, n.db, n.env, id); !ok || c.Variant != AssessHold || !strings.Contains(c.Body, "交研发处理") {
		t.Fatalf("card %+v", c)
	}
	// Still unverified: 重新核对 changes nothing.
	if r, _ := ActLoop(n.ctx, n.db, n.env, n.team.ID, LoopAct{Task: id, Step: w.Step.ID, Kind: "recheck", Request: n.request()}); r.Done || n.steps(id, StepFix) != 0 {
		t.Fatalf("recheck while unverified %+v", r)
	}
	n.env.Isolation = func(context.Context, Member) string { return "" }
	w = n.get(id)
	if r, _ := ActLoop(n.ctx, n.db, n.env, n.team.ID, LoopAct{Task: id, Step: w.Step.ID, Kind: "recheck", Request: n.request()}); !r.Done || n.steps(id, StepFix) != 1 {
		t.Fatalf("recheck after verification %+v", r)
	}
}

// 场景 4 权限争议：「需要决定」生成待办，选项与报告一致；电脑和手机同时点、重复点、
// 点旧卡都只生效一次；选择只写进验收要求，权限和策略前后一致；与决定无关的修复
// 照常进行；修复链结束后交研发出新版。
func TestLoopDecision(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	snapshot := func() string {
		var b strings.Builder
		for _, q := range []string{"SELECT id,name,role,tool,session_id,model,effort,per_task,daily FROM team_member ORDER BY id", "SELECT id,project,handoff,ide_visible FROM ai_team", "SELECT COUNT(*) FROM owner_permission"} {
			rs, _ := n.db.Query(q)
			cols, _ := rs.Columns()
			for rs.Next() {
				vals := make([]any, len(cols))
				ptrs := make([]any, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				rs.Scan(ptrs...)
				fmt.Fprintln(&b, vals...)
			}
			rs.Close()
		}
		return b.String()
	}
	before := snapshot()
	n.deliver(id, loopReport("需要产品决策", rows("实测通过", "实测通过", "失败", "实测通过"), []string{
		"Q2|新成员能否查看加入前的账目|需要决定|成员权限与跨账号访问|用只读账号打开历史账本",
		smallScreen,
	}, map[string][]string{"Q2": {"仅可查看加入后的账目（推荐）：历史账目保持私密", "可查看全部历史账目：要在邀请前明确提示", "建议：先只开放加入后的账目"}}, nil))
	// The fix goes on while the decision waits.
	w := n.state(id, "ready")
	if w.Step.Kind != StepFix {
		t.Fatalf("fix did not go on %+v", w.Step)
	}
	a := w.Assessment
	var q2 Issue
	for _, is := range a.Issues {
		if is.Code == "Q2" {
			q2 = is
		}
	}
	if q2.Kind != "decide" || len(q2.Options) != 2 || !q2.Options[0].Recommended || q2.Advice != "先只开放加入后的账目" {
		t.Fatalf("decide issue %+v", q2)
	}
	// Both ends at once, then replays: one choice.
	var wg sync.WaitGroup
	results := make([]Decided, 4)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			opt := q2.Options[i%2].Label
			r, err := DecideIssue(n.ctx, n.db, n.env, 0, Choose{Task: id, Issue: q2.ID, Option: opt, Request: fmt.Sprintf("rule-req-%d", i), Channel: []string{"console", "lark"}[i%2]})
			if err != nil {
				t.Error(err)
			}
			results[i] = r
		}(i)
	}
	wg.Wait()
	done := 0
	for _, r := range results {
		if r.Done {
			done++
		}
	}
	var chosen int
	n.db.QueryRow("SELECT COUNT(*) FROM team_issue WHERE id=? AND choice<>''", q2.ID).Scan(&chosen)
	if done != 1 || chosen != 1 {
		t.Fatalf("choices done %d recorded %d: %+v", done, chosen, results)
	}
	if !strings.Contains(results[0].Text+results[1].Text+results[2].Text+results[3].Text, "结束后再交研发") {
		t.Fatalf("handed while fixing: %+v", results)
	}
	if snapshot() != before {
		t.Fatal("a decision changed a permission or a member")
	}
	// The fix chain ends; the decision then goes to the developer.
	n.fixInCopy(id, "package export // fixed\n")
	n.deliver(id, fixText("已修复", "Q1", "否"))
	n.deliver(id, loopReport("通过", rows("", "", "实测通过")[2:3], nil, nil, []string{"邀请入口与链接|成品第 1 版|没改", "成员权限与跨账号访问|成品第 1 版|没改", "已有记账功能回归|成品第 1 版|没改"}))
	w = n.state(id, "ready")
	if w.Step.Kind != StepDevelop || w.Step.Round != 2 {
		t.Fatalf("decision not handed %+v", w.Step)
	}
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	var choice string
	n.db.QueryRow("SELECT choice FROM team_issue WHERE id=?", q2.ID).Scan(&choice)
	if !strings.Contains(string(src), "用户的决定（已写进验收要求）") || !strings.Contains(string(src), choice) || !strings.Contains(string(src), "不改任何系统权限") {
		t.Fatalf("develop source:\n%s", src)
	}
	if snapshot() != before {
		t.Fatal("a decision changed a permission or a member")
	}
}

// 「需要决定」的手机卡：一个选项一个按钮，按钮带步骤号；点旧卡不推进。
func TestLoopDecisionPhone(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	n.deliver(id, loopReport("需要产品决策", rows("实测通过", "实测通过", "实测通过", "实测通过"), []string{"Q2|新成员能否查看加入前的账目|需要决定|成员权限与跨账号访问|用只读账号打开"},
		map[string][]string{"Q2": {"仅可查看加入后的账目（推荐）：历史账目保持私密", "可查看全部历史账目：需要明确提示"}}, nil))
	w := n.state(id, "pending")
	if w.Label != "等你决定" {
		t.Fatalf("label %q", w.Label)
	}
	c, ok, err := AssessCard(n.ctx, n.db, n.env, id)
	if err != nil || !ok || c.Variant != AssessDecide || c.Options != 2 || !strings.Contains(c.Body, "选项 1：仅可查看加入后的账目（推荐）") || strings.Contains(c.Body, n.env.Handoff) {
		t.Fatalf("card %+v %v", c, err)
	}
	// An old step's button.
	_, text, _, err := PhoneAction(n.ctx, n.db, n.env, id, RuleOption(w.Step.ID-1, 1), "lark:evt-old")
	if err != nil || !strings.Contains(text, "结果已更新") {
		t.Fatalf("old card %q %v", text, err)
	}
	_, text, _, err = PhoneAction(n.ctx, n.db, n.env, id, RuleOption(w.Step.ID, 1), "lark:evt-1")
	if err != nil || !strings.Contains(text, "仅可查看加入后的账目") {
		t.Fatalf("choose %q %v", text, err)
	}
	// The same delivery again, and the other option on the same card.
	PhoneAction(n.ctx, n.db, n.env, id, RuleOption(w.Step.ID, 1), "lark:evt-1")
	PhoneAction(n.ctx, n.db, n.env, id, RuleOption(w.Step.ID, 2), "lark:evt-2")
	var choice string
	n.db.QueryRow("SELECT choice FROM team_issue WHERE task_id=?", id).Scan(&choice)
	if choice != "仅可查看加入后的账目" || n.steps(id, StepDevelop) != 2 {
		t.Fatalf("choice %q develop steps %d", choice, n.steps(id, StepDevelop))
	}
}

// 场景 5 缺账号：缺条件只暂停受影响的检查项，其他照常；补验只针对同一版本的缺
// 项；用户提交的实测证据标为手动来源，不自动判为通过。
func TestLoopMissingAccount(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	n.deliver(id, loopReport("通过", rows("实测通过", "模拟通过", "实测通过", "实测通过"), []string{"Q3|缺第二个临时测试账号|缺条件|成员权限与跨账号访问|需要两个账号互相访问"}, nil, nil))
	w := n.state(id, "pending")
	a := w.Assessment
	if w.Label != "需要补验" || a.Verdict != "decide" || a.Measured != 3 || n.steps(id, StepFix) != 0 {
		t.Fatalf("missing %q %+v", w.Label, a)
	}
	for _, c := range a.Checks {
		if (c.Item == "成员权限与跨账号访问") != c.Waiting {
			t.Fatalf("waiting %+v", c)
		}
	}
	if c, ok, _ := AssessCard(n.ctx, n.db, n.env, id); !ok || c.Variant != AssessMissing || !strings.Contains(c.Body, "模拟结果不计入通过项") {
		t.Fatalf("card %+v", c)
	}
	// The owner's own evidence: kept as handed in, never a pass by itself.
	if err := n.act(id, "evidence", func(x *Action) {
		x.Checks = []ManualCheck{{Item: "成员权限与跨账号访问", Result: Measured, Record: "我用两个账号试过"}}
	}); err != nil {
		t.Fatal(err)
	}
	a = n.get(id).Assessment
	if a.Verdict == "release" || a.Measured != 3 || !strings.Contains(strings.Join(a.Missing, ""), "手动提交") {
		t.Fatalf("manual evidence counted as a pass %+v", a)
	}
	// The isolated supplement of the same version.
	w = n.get(id)
	r, err := ActLoop(n.ctx, n.db, n.env, n.team.ID, LoopAct{Task: id, Step: w.Step.ID, Kind: "supplement", Request: n.request()})
	if err != nil || !r.Done {
		t.Fatalf("supplement %+v %v", r, err)
	}
	w = n.state(id, "ready")
	_, sum := stepFrom(w.Step)
	if w.Step.Kind != StepRecheck || sum != a.Target {
		t.Fatalf("supplement step %+v", w.Step)
	}
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if !strings.Contains(string(src), "同一版本的补验") || !strings.Contains(string(src), "不连生产") {
		t.Fatalf("supplement source:\n%s", src)
	}
	n.deliver(id, loopReport("通过", rows("", "实测通过")[1:2], nil, nil, nil))
	w = n.state(id, "pending")
	if a := w.Assessment; a.Verdict != "release" || a.Measured != 4 {
		t.Fatalf("after supplement %+v", a)
	}
}

// 场景 6 独立成员不可用：修复说明标了重要变更，必须由没参与修改的成员复核；没有
// 这样的成员时挂起，写明缺谁；加了成员后重新核对，复验交给他。
func TestLoopReviewerMissing(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	n.deliver(id, loopReport("退回", rows("实测通过", "失败", "实测通过", "实测通过"), []string{"Q1|只读成员能新增账目|可修复|成员权限与跨账号访问|只读账号点新增"}, nil, nil))
	n.fixInCopy(id, "package export // permission fixed\n")
	n.deliver(id, fixText("已修复", "Q1", "是（权限）"))
	w := n.state(id, "pending")
	a := w.Assessment
	if n.steps(id, StepRecheck) != 0 || a.Stop == nil || a.Stop.Code != "reviewer" || !strings.Contains(a.Head, "复核挂起") || !strings.Contains(a.Reason, "独立验收") {
		t.Fatalf("held %+v", a)
	}
	other := Member{Name: "独立复核", Role: "qa", Tool: "codex", Deliverable: "复核", Prompt: "复核"}
	n.reload()
	if _, err := Apply(n.ctx, n.db, Change{Action: "save", TeamID: n.team.ID, ModuleID: n.team.Modules[0].ID, Revision: n.team.Revision, Member: other}, n.ok); err != nil {
		t.Fatal(err)
	}
	r, err := ActLoop(n.ctx, n.db, n.env, n.team.ID, LoopAct{Task: id, Step: w.Step.ID, Kind: "recheck", Request: n.request()})
	if err != nil || !r.Done {
		t.Fatalf("recheck %+v %v", r, err)
	}
	w = n.state(id, "ready")
	if w.Step.Kind != StepRecheck || w.Step.Member.Name != "独立复核" || w.Step.MemberID == n.qa.ID {
		t.Fatalf("reviewer %+v", w.Step)
	}
}

// 场景 7 版本变化：复验的是新版本，没重测的检查项只有写明来源和理由才沿用；缺理
// 由或没写的记成未验证；旧版本上手动提交的证据不套到新版本上。
func TestLoopVersionChange(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	n.deliver(id, loopReport("退回", rows("实测通过", "未验证", "失败", "实测通过"), []string{smallScreen}, nil, nil))
	// The owner hands in evidence on the tested version (the fix runs).
	w := n.get(id)
	if _, err := n.db.Exec(`INSERT INTO team_evidence(task_id,attempt_id,item,result,record,at) VALUES(?,(SELECT MAX(a.id) FROM team_attempt a JOIN team_step s ON s.id=a.step_id WHERE s.task_id=? AND s.kind='acceptance'),'成员权限与跨账号访问','measured','我试过',0)`, id, id); err != nil {
		t.Fatal(err)
	}
	_ = w
	n.fixInCopy(id, "package export // fixed\n")
	n.deliver(id, fixText("已修复", "Q1", "否"))
	n.deliver(id, loopReport("通过", rows("", "", "实测通过")[2:3], nil, nil, []string{"邀请入口与链接|成品第 1 版|没改", "已有记账功能回归|成品第 1 版|"}))
	a := n.state(id, "pending").Assessment
	got := map[string]AssessCheck{}
	for _, c := range a.Checks {
		got[c.Item] = c
	}
	if got["邀请入口与链接"].Carried == "" || got["已有记账功能回归"].Result != Unverified || !strings.Contains(got["已有记账功能回归"].Note, "缺不受影响的理由") ||
		got["成员权限与跨账号访问"].Result != Unverified || got["成员权限与跨账号访问"].Manual || a.Verdict == "release" {
		t.Fatalf("version change %+v", got)
	}
}

// 场景 9 断线重启：修复发出后结果不明，重启后不重派，停止自动修复。
func TestLoopRestartUnclear(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	n.deliver(id, loopReport("退回", rows("实测通过", "实测通过", "失败", "实测通过"), []string{smallScreen}, nil, nil))
	j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0)
	if err != nil || problem != "" || j == nil {
		t.Fatalf("prepare %v %q %v", j, problem, err)
	}
	run, _, err := Claim(n.ctx, n.db, n.env, j, Plan{Tool: j.Member.Tool, WriteDir: j.WriteDir})
	if err != nil || run == 0 {
		t.Fatal(err)
	}
	if err := Sent(n.ctx, n.db, run, 4242, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, unclear, err := Recover(n.ctx, n.db, time.Now()); err != nil || unclear != 1 {
		t.Fatalf("recover %d %v", unclear, err)
	}
	for i := 0; i < 2; i++ {
		if _, err := AdvanceAll(n.ctx, n.db, func(context.Context, int64) (Env, error) { return n.env, nil }); err != nil {
			t.Fatal(err)
		}
	}
	w := n.state(id, "unclear")
	if w.Label != "暂缓上线" || w.Assessment.Stop == nil || w.Assessment.Stop.Code != "unclear" {
		t.Fatalf("unclear %q %+v", w.Label, w.Assessment)
	}
	if ids, _ := Ready(n.ctx, n.db); len(ids) != 0 || n.runs() != 1 || n.steps(id, StepFix) != 1 {
		t.Fatal("dispatched again after an unclear end")
	}
}

// 场景 10 预算耗尽：质量成员的额度用完，不再自动修复，也不换别的收费工具。
func TestLoopBudget(t *testing.T) {
	n := newNeedFx(t, false)
	qa := n.qa
	qa.PerTask = 3
	n.reload()
	if _, err := Apply(n.ctx, n.db, Change{Action: "save", TeamID: n.team.ID, ModuleID: n.team.Modules[0].ID, Revision: n.team.Revision, Member: qa}, n.ok); err != nil {
		t.Fatal(err)
	}
	n.reload()
	id, _ := n.tested("加一个邀请家人的入口")
	var attempt int64
	n.db.QueryRow("SELECT MAX(a.id) FROM team_attempt a JOIN team_step s ON s.id=a.step_id WHERE s.task_id=?", id).Scan(&attempt)
	n.db.Exec(`INSERT INTO team_run(task_id,attempt_id,member_id,tool,session_id,session_key,write_dir,auto,state,created_at,credits) VALUES(?,?,?,'kiro','s1','kiro:s1','/x',0,'ended',?,3)`, id, attempt, n.qa.ID, n.env.Now().UnixMilli())
	n.deliver(id, loopReport("退回", rows("实测通过", "实测通过", "失败", "实测通过"), []string{smallScreen}, nil, nil))
	w := n.state(id, "pending")
	if n.steps(id, StepFix) != 0 || w.Assessment.Stop == nil || w.Assessment.Stop.Code != "budget" || !strings.Contains(w.Assessment.Stop.Text, "不会换成别的收费工具") {
		t.Fatalf("budget %+v", w.Assessment)
	}
	var tool string
	n.db.QueryRow("SELECT tool FROM team_member WHERE id=?", n.qa.ID).Scan(&tool)
	if tool != "kiro" {
		t.Fatalf("tool changed to %s", tool)
	}
}

// 越界：修复这一轮有动作超出修复副本（被拦下），停止自动修复，不复验。
func TestLoopOutside(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	n.deliver(id, loopReport("退回", rows("实测通过", "实测通过", "失败", "实测通过"), []string{smallScreen}, nil, nil))
	j, _, _ := Prepare(n.ctx, n.db, n.env, id, 0)
	run, _, _ := Claim(n.ctx, n.db, n.env, j, Plan{Tool: j.Member.Tool, WriteDir: j.WriteDir})
	Sent(n.ctx, n.db, run, 1, time.Now())
	w := n.fixInCopy(id, "package export // fixed\n")
	want, _ := needWant(w)
	var h strings.Builder
	for _, f := range want {
		h.WriteString(f.key + "：" + f.value + "\n")
	}
	os.WriteFile(filepath.Join(n.env.Handoff, reportOf(w)), []byte(h.String()+fixText("已修复", "Q1", "否")), 0o600)
	if _, err := End(n.ctx, n.db, n.env, run, Ending{Kind: "done", Refused: 2}); err != nil {
		t.Fatal(err)
	}
	Advance(n.ctx, n.db, n.env, id)
	w = n.state(id, "pending")
	if n.steps(id, StepRecheck) != 0 || w.Assessment.Stop == nil || w.Assessment.Stop.Code != "outside" || w.Label != "暂缓上线" {
		t.Fatalf("outside %+v", w.Assessment)
	}
}

// 报告格式不对：同一会话只请修正一次开头和表格，不重测；修正后仍不对，进入等待
// 回填（待核对），不会被当成结果。
func TestLoopReportFormatOnce(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.tested("加一个邀请家人的入口")
	j, _, _ := Prepare(n.ctx, n.db, n.env, id, 0)
	run, _, _ := Claim(n.ctx, n.db, n.env, j, Plan{Tool: j.Member.Tool, WriteDir: j.WriteDir})
	Sent(n.ctx, n.db, run, 1, time.Now())
	w = n.get(id)
	want, _ := needWant(w)
	var h strings.Builder
	for _, f := range want {
		h.WriteString(f.key + "：" + f.value + "\n")
	}
	bad := h.String() + strings.Replace(loopReport("通过", rows("实测通过", "实测通过", "实测通过", "实测通过"), []string{"Q1|小问题|小毛病|大字号与小屏适配|看一下"}, nil, nil), "", "", 1)
	os.WriteFile(filepath.Join(n.env.Handoff, reportOf(w)), []byte(bad), 0o600)
	fix, err := FixRequest(n.ctx, n.db, n.env, run, "")
	if err != nil || !strings.Contains(fix, "只能写可修复、需要决定、缺条件、交研发中的一个") || !strings.Contains(fix, "发现的问题") {
		t.Fatalf("fix request %q %v", fix, err)
	}
	if again, _ := FixRequest(n.ctx, n.db, n.env, run, ""); again != "" {
		t.Fatal("asked twice")
	}
	if _, err := End(n.ctx, n.db, n.env, run, Ending{Kind: "done"}); err != nil {
		t.Fatal(err)
	}
	if w := n.state(id, "waiting"); n.steps(id, StepFix) != 0 || !strings.Contains(w.Reason, "可修复") {
		t.Fatalf("waiting %q", w.Reason)
	}
}

// 只允许可见 IDE：修复只生成交接指令，停在待你发送，没有任何 AI 启动。
func TestLoopManual(t *testing.T) {
	n := newNeedFx(t, true)
	n.env.Isolation = nil // never verified: by hand it is the owner who carries it
	id, w := n.delivered("加一个邀请家人的入口")
	n.decideProduct(id, Decide{Step: w.Products[0].Step, Kind: "approve"})
	n.deliver(id, loopReport("退回", rows("实测通过", "实测通过", "失败", "实测通过"), []string{smallScreen}, nil, nil))
	w = n.state(id, "ready")
	if w.Step.Kind != StepFix || w.Label != "待你发送" || w.Step.Attempt.Mode != "manual" || !strings.Contains(w.Instruction, "隔离修复") {
		t.Fatalf("manual fix %+v %q", w.Step, w.Label)
	}
	if ids, _ := Ready(n.ctx, n.db); len(ids) != 0 || n.runs() != 0 {
		t.Fatal("a manual fix is dispatched")
	}
	if j, _, _ := Prepare(n.ctx, n.db, n.env, id, 0); j != nil {
		t.Fatal("prepared a manual fix")
	}
}

// 零调用：等待决定、等待补验、暂缓上线、修复挂起、无任务五种状态下用模拟时钟跑
// 24 小时（每 15 分钟一次唤醒、恢复、浏览和出卡），没有可派发的任务、没有派发记
// 录、没有额度增量。
func TestLoopIdleDay(t *testing.T) {
	clock := time.Date(2026, 12, 23, 9, 0, 0, 0, time.Local)
	now := func() time.Time { return clock }
	var all []*needFx
	var ids []int64
	mk := func(report string, then func(n *needFx, id int64), unverified ...bool) {
		n := newNeedFx(t, false)
		n.env.Now = now
		id, _ := n.tested("需求")
		if len(unverified) > 0 {
			n.env.Isolation = nil
		}
		n.deliver(id, report)
		if then != nil {
			then(n, id)
		}
		n.state(id, "pending")
		all, ids = append(all, n), append(ids, id)
	}
	// 等待决定
	mk(loopReport("需要产品决策", rows("实测通过", "实测通过", "实测通过", "实测通过"), []string{"Q2|规则|需要决定|成员权限与跨账号访问|看"},
		map[string][]string{"Q2": {"甲（推荐）：影响甲", "乙：影响乙"}}, nil), nil)
	// 等待补验
	mk(loopReport("通过", rows("实测通过", "模拟通过", "实测通过", "实测通过"), []string{"Q3|缺账号|缺条件|成员权限与跨账号访问|两个账号"}, nil, nil), nil)
	// 暂缓上线（隔离不可用）
	mk(loopReport("退回", rows("实测通过", "实测通过", "失败", "实测通过"), []string{smallScreen}, nil, nil), nil, true)
	// 修复挂起（缺独立复核）
	mk(loopReport("退回", rows("实测通过", "失败", "实测通过", "实测通过"), []string{"Q1|权限|可修复|成员权限与跨账号访问|看"}, nil, nil), func(n *needFx, id int64) {
		n.fixInCopy(id, "package export // x\n")
		n.deliver(id, fixText("已修复", "Q1", "是（权限）"))
	})
	// 无任务
	empty := newNeedFx(t, false)
	empty.env.Now = now
	all = append(all, empty)
	ids = append(ids, 0)
	if all[2].get(ids[2]).Assessment.Stop == nil {
		// 暂缓上线 came from isolation in tested(); make it explicit.
		t.Fatal("no stop on the isolation case")
	}
	for step := 0; step < 24*4; step++ {
		clock = clock.Add(15 * time.Minute)
		for i, n := range all {
			if got, _ := Ready(n.ctx, n.db); len(got) != 0 {
				t.Fatalf("case %d dispatchable at %s", i, clock)
			}
			Recover(n.ctx, n.db, clock)
			AdvanceAll(n.ctx, n.db, func(context.Context, int64) (Env, error) { return n.env, nil })
			if ids[i] != 0 {
				if j, _, _ := Prepare(n.ctx, n.db, n.env, ids[i], 0); j != nil {
					t.Fatalf("case %d prepared", i)
				}
				n.get(ids[i])
				AssessCard(n.ctx, n.db, n.env, ids[i])
			}
		}
	}
	for i, n := range all {
		var runs int
		var credits float64
		n.db.QueryRow("SELECT COUNT(*),COALESCE(SUM(credits),0) FROM team_run").Scan(&runs, &credits)
		if runs != 0 || credits != 0 {
			t.Fatalf("case %d: runs %d credits %v", i, runs, credits)
		}
		if ids[i] != 0 {
			steps := n.steps(ids[i], StepFix) + n.steps(ids[i], StepRecheck)
			if i < 3 && steps != 0 || i == 3 && steps != 1 {
				t.Fatalf("case %d: steps %d", i, steps)
			}
		}
	}
}

// 升级：旧的普通任务、P2.3.1 送验、P2.3.2 设计审批、P2.3.3 成品与送测都照常；
// 测试步骤之前的需求不会因为 P2.3.4 被推进。
func TestLoopLeavesOtherStepsAlone(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.delivered("加一个邀请家人的入口")
	if made, err := Advance(n.ctx, n.db, n.env, id); made || err != nil {
		t.Fatalf("advanced a product version %v %v", made, err)
	}
	if made, _ := AdvanceAll(n.ctx, n.db, func(context.Context, int64) (Env, error) { return n.env, nil }); made != 0 || n.get(id).Step.ID != w.Step.ID {
		t.Fatal("advanced at start")
	}
	if a := n.get(id).Assessment; a != nil {
		t.Fatalf("assessment before a test %+v", a)
	}
}

// 补缺口：成品卡记下后没发出（上传途中退出）：重启后补发一次，再重启不重复。
func TestCardOutbox(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.delivered("加一个邀请家人的入口")
	CardPending(n.ctx, n.db, id, w.Step.ID, "product", 0)
	CardPending(n.ctx, n.db, id, w.Step.ID, "product", 0) // replay: one record
	cards, err := UnpostedCards(n.ctx, n.db)
	if err != nil || len(cards) != 1 || cards[0].Kind != "product" || cards[0].Step != w.Step.ID {
		t.Fatalf("unposted %+v %v", cards, err)
	}
	CardPosted(n.ctx, n.db, w.Step.ID, "product")
	if cards, _ := UnpostedCards(n.ctx, n.db); len(cards) != 0 {
		t.Fatalf("posted card again %+v", cards)
	}
	// A card of a step the need moved on from is not posted.
	id2, w2 := n.delivered("另一个需求")
	CardPending(n.ctx, n.db, id2, w2.Step.ID, "product", 0)
	n.decideProduct(id2, Decide{Step: w2.Products[0].Step, Kind: "approve"})
	if cards, _ := UnpostedCards(n.ctx, n.db); len(cards) != 0 {
		t.Fatalf("an old step's card %+v", cards)
	}
}

// 补缺口：附件上传途中进程退出，停在「发送中」。5 分钟内重新出卡不给补发入口
// （不说已送达，也不重发）；超过 5 分钟给「重新发送原件」，点了只补发这一个，
// 重复点只发一次，没有调用模型。
func TestShareStaleSending(t *testing.T) {
	n := newNeedFx(t, false)
	clock := time.Date(2026, 12, 23, 9, 0, 0, 0, time.Local)
	n.env.Now = func() time.Time { return clock }
	id, w := n.deliveredMP4("加一个邀请家人的入口")
	rel := w.Products[0].Media[2].File // the recording
	var sum string
	n.db.QueryRow("SELECT sha256 FROM team_screen WHERE step_id=? AND path=?", w.Step.ID, rel).Scan(&sum)
	// The upload of the recording started, then AgentRelay stopped.
	if _, err := n.db.Exec(`INSERT INTO team_resend(task_id,step_id,path,sha256,request,state,at) VALUES(?,?,?,?,'share-1-1-3','sending',?)`, id, w.Step.ID, rel, sum, clock.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	phone := &fakePhone{}
	card, _ := ProductCard(n.ctx, n.db, n.env, id)
	clock = clock.Add(2 * time.Minute)
	cards, err := ShareProduct(n.ctx, n.db, n.env, card, phone.rcpt(0), "")
	if err != nil || len(cards) != 1 || !strings.Contains(cards[0].Body, "没有确认送达") {
		t.Fatalf("within 5 minutes %v %+v", err, cards)
	}
	sent := phone.count()
	if sent != 2 {
		t.Fatalf("sent %d", sent)
	}
	clock = clock.Add(5 * time.Minute)
	cards, err = ShareProduct(n.ctx, n.db, n.env, card, phone.rcpt(0), "")
	if err != nil || len(cards) != 2 || cards[1].Kind != "resend" || cards[1].File != 3 || !strings.Contains(cards[1].Body, "超过 5 分钟") {
		t.Fatalf("after 5 minutes %v %+v", err, cards)
	}
	env := n.env
	env.Phone = phone.rcpt(0)
	for i := 0; i < 2; i++ {
		if _, _, _, err := PhoneAction(n.ctx, n.db, env, id, ResendOption(1, 3), "lark:evt-resend"); err != nil {
			t.Fatal(err)
		}
	}
	_, text, _, _ := PhoneAction(n.ctx, n.db, env, id, ResendOption(1, 3), "lark:evt-resend-2")
	if phone.count() != sent+1 || !strings.Contains(text, "已经发到手机") || n.runs() != 0 {
		t.Fatalf("resends %d text %q runs %d", phone.count()-sent, text, n.runs())
	}
}

// 手机卡：没有本机路径；看证据只发到已验证的绑定私聊（确认不了收件人就不发）。
func TestAssessEvidenceRecipient(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	n.deliver(id, loopReport("通过", rows("实测通过", "模拟通过", "实测通过", "实测通过"), []string{"Q3|缺账号|缺条件|成员权限与跨账号访问|两个账号"}, nil, nil))
	w := n.get(id)
	_, text, _, _ := PhoneAction(n.ctx, n.db, n.env, id, AssessOption("assess", w.Step.ID), "lark:evt-a")
	if strings.Contains(text, "实测通过 邀请入口与链接") || !strings.Contains(text, "证据只发到已验证的绑定私聊") {
		t.Fatalf("evidence without a recipient %q", text)
	}
	env := n.env
	env.Phone = (&fakePhone{}).rcpt(0)
	_, text, _, _ = PhoneAction(n.ctx, n.db, env, id, AssessOption("assess", w.Step.ID), "lark:evt-b")
	if !strings.Contains(text, "实测通过 邀请入口与链接") || !strings.Contains(text, "需要补验 成员权限与跨账号访问") || strings.Contains(text, n.env.Handoff) {
		t.Fatalf("evidence %q", text)
	}
	// 安排补验 from the phone, twice: one supplementary step.
	PhoneAction(n.ctx, n.db, env, id, AssessOption("supp", w.Step.ID), "lark:evt-s")
	PhoneAction(n.ctx, n.db, env, id, AssessOption("supp", w.Step.ID), "dingtalk:evt-s2")
	if n.steps(id, StepRecheck) != 1 {
		t.Fatalf("supplement steps %d", n.steps(id, StepRecheck))
	}
}

// 测试每轮都会重新列出还没决定的问题。旧一轮留下的、没选过的决定不再算「等你决定」，
// 否则它们排在前面挡住真正在问的那个，永远关不掉（T-1：同一个问题连问 5 轮）。
func TestStaleDecides(t *testing.T) {
	chain := []loopStep{{ID: 14, Kind: StepTest}, {ID: 15, Kind: StepFix}, {ID: 17, Kind: StepTest}, {ID: 18, Kind: StepFix}, {ID: 19, Kind: StepRecheck}}
	mk := func(step int64, choice string) Issue {
		return Issue{ID: step, Step: step, Code: "Q1", Kind: "decide", Choice: choice}
	}
	a := &Assessment{Issues: []Issue{mk(14, ""), mk(17, ""), {ID: 99, Step: 17, Code: "Q2", Kind: "fix"}}}
	// A recheck of the fix: the full test it came from (17) is still the
	// latest report of the question; the one before it (14) is not.
	markStaleDecides(a, chain, chain[4])
	if !a.Issues[0].Stale || a.Issues[1].Stale || a.Issues[2].Stale {
		t.Fatalf("recheck: %+v", a.Issues)
	}
	if open := openDecides(a); len(open) != 1 || open[0].Step != 17 {
		t.Fatalf("open %+v", open)
	}
	// A new full test lists the question again: only that one is open.
	chain = append(chain, loopStep{ID: 20, Kind: StepTest})
	a.Issues = append(a.Issues, mk(20, ""))
	markStaleDecides(a, chain, chain[5])
	if open := openDecides(a); len(open) != 1 || open[0].Step != 20 {
		t.Fatalf("open %+v", open)
	}
	// A choice is never stale.
	a.Issues[0].Choice = "选项一"
	a.Issues[0].Stale = false
	markStaleDecides(a, chain, chain[5])
	if a.Issues[0].Stale {
		t.Fatal("chosen marked stale")
	}
}

// 测试通过、只剩要你决定的问题时，「交给研发处理」不会把一版原样退给研发：
// 研发拿不到没选的决定，只会原样交回（T-1：6 轮代码一行没改）。
func TestHandoffWaitsForDecision(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	n.deliver(id, loopReport("通过", rows("实测通过", "实测通过", "实测通过", "实测通过"), []string{"Q2|新成员能否查看加入前的账目|需要决定|成员权限与跨账号访问|用只读账号打开"},
		map[string][]string{"Q2": {"仅可查看加入后的账目（推荐）：历史账目保持私密", "可查看全部历史账目：需要明确提示"}}, nil))
	w := n.state(id, "pending")
	if w.Label != "等你决定" {
		t.Fatalf("label %q", w.Label)
	}
	steps := n.steps(id, StepDevelop)
	r, err := ActLoop(n.ctx, n.db, n.env, 0, LoopAct{Task: id, Step: w.Step.ID, Kind: "handoff", Request: "handoff-1", Channel: "console"})
	if err != nil || r.Done || !strings.Contains(r.Text, "先在它下面选一个选项") || n.steps(id, StepDevelop) != steps {
		t.Fatalf("handoff %+v %v develop steps %d→%d", r, err, steps, n.steps(id, StepDevelop))
	}
}
