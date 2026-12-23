package team

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// needFx is a team with a product, a dev and a qa member on synthetic
// data; Head is the synthetic commit the export knows.
type needFx struct {
	*workFx
	product, dev Member
}

func newNeedFx(t *testing.T, visible bool) *needFx {
	t.Helper()
	f := newWorkFx(t)
	product := Member{Name: "产品与设计", Role: "product", Tool: "codex", Deliverable: "设计稿", Prompt: "整理需求"}
	if _, err := Apply(f.ctx, f.db, Change{Action: "save", TeamID: f.team.ID, ModuleID: f.team.Modules[0].ID, Revision: f.team.Revision, Member: product}, f.ok); err != nil {
		t.Fatal(err)
	}
	// The tests before 方案这一关 start at the designs (plan gate off);
	// gates_test.go covers the plan gate.
	if _, err := f.db.Exec("UPDATE ai_team SET gate_plan=0 WHERE id=?", f.team.ID); err != nil {
		t.Fatal(err)
	}
	if visible {
		if _, err := f.db.Exec("UPDATE ai_team SET ide_visible=1 WHERE id=?", f.team.ID); err != nil {
			t.Fatal(err)
		}
	}
	f.reload()
	n := &needFx{workFx: f}
	for _, a := range f.team.Modules[0].Members {
		switch a.Role {
		case "product":
			n.product = a
		case "dev":
			n.dev = a
		}
	}
	f.exporting(t.TempDir())
	f.env.Head = func(context.Context) (string, error) { return pickCommit, nil }
	return n
}

func (n *needFx) need(goal string, mod ...func(*NeedIntake)) int64 {
	n.t.Helper()
	in := NeedIntake{TeamID: n.team.ID, ModuleID: n.team.Modules[0].ID, MemberID: n.product.ID, Goal: goal, Request: n.request()}
	for _, m := range mod {
		m(&in)
	}
	id, existing, err := CreateNeed(n.ctx, n.db, n.env, in)
	if err != nil || existing {
		n.t.Fatalf("need %v %v", err, existing)
	}
	return id
}

// deliver pastes the report of the need's current step (the screens it
// names written into the step's folder first).
func (n *needFx) deliver(id int64, body string, screens ...string) {
	n.t.Helper()
	w := n.get(id)
	dir := filepath.Join(n.env.Handoff, needDir(w))
	mkdirs(n.t, dir)
	for _, s := range screens {
		if err := os.WriteFile(filepath.Join(dir, s), []byte("PNG "+s+fmt.Sprint(w.Step.Round)), 0o600); err != nil {
			n.t.Fatal(err)
		}
	}
	want, _ := needWant(w)
	var head strings.Builder
	head.WriteString("# 报告\n\n")
	for _, f := range want {
		head.WriteString(f.key + "：" + f.value + "\n")
	}
	if err := n.act(id, "report", func(a *Action) { a.Text = head.String() + body }); err != nil {
		n.t.Fatal(err)
	}
}

func (n *needFx) decide(id int64, d Decide) Decided {
	n.t.Helper()
	d.Task = id
	if d.Request == "" {
		d.Request = n.request()
	}
	r, err := DecideDesign(n.ctx, n.db, n.env, n.team.ID, d)
	if err != nil {
		n.t.Fatal(err)
	}
	return r
}

const designV1 = "结论：设计完成\n需求名称：邀请家人一起记账\n\n## 方案要点\n- 邀请人可决定家人是否一起记账。\n\n## 研发验收要点\n- 成员页可以发起邀请\n- 受邀人默认只能查看账本\n\n## 设计稿\n| 编号 | 画面 | 文件 |\n|---|---|---|\n| 01 | 成员页入口 | 01-members.png |\n| 02 | 邀请权限 | 02-invite.png |\n"

// 一句话 → 设计第 1 版 → 提出修改 → 第 2 版 → 两端同时批准 → 一个研发步骤，在
// 独立副本里；旧版按钮不再生效；批准前没有研发步骤，项目工作区没被动过。
func TestNeedDesignApproveOnce(t *testing.T) {
	n := newNeedFx(t, false)
	marker := filepath.Join(n.env.Places.Project, "uncommitted.txt")
	if err := os.WriteFile(marker, []byte("WIP"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := n.need("在家庭账本里加一个邀请家人的入口，让家人也能一起记账。先给我看设计稿。")
	w := n.state(id, "ready")
	if w.SourceKind != "need" || w.Step.Kind != StepDesign || w.Step.Round != 1 || w.Step.MemberID != n.product.ID || w.Step.Attempt.Mode != "auto" || w.Label != "等产品开始" {
		t.Fatalf("need %+v %+v", w, w.Step)
	}
	if j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0); err != nil || problem != "" || j == nil || j.WriteDir != filepath.Join(n.env.Handoff, needDir(w)) ||
		!strings.Contains(j.Prompt, "产品与设计") || strings.Contains(j.Prompt, "独立验收") {
		t.Fatalf("prepare %+v %q %v", j, problem, err)
	}
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w = n.state(id, "pending")
	if w.Title != "邀请家人一起记账" || w.Label != "等你审核" || len(w.Designs) != 1 || w.Next == nil || w.Next.ID != n.dev.ID {
		t.Fatalf("v1 %+v", w)
	}
	d1 := w.Designs[0]
	if d1.Kind != "design" || len(d1.Checks) != 2 || len(d1.Screens) != 2 || d1.Screens[1].N != "02" || d1.Screens[1].Name != "邀请权限" || d1.Screens[1].SHA == "" {
		t.Fatalf("design v1 %+v", d1)
	}
	r := n.decide(id, Decide{Step: d1.Step, Kind: "revise", Text: "请把权限说明放到生成链接按钮上方。", Screen: "02"})
	if !r.Done || r.Latest != 2 || !strings.Contains(r.Text, "画面 02 邀请权限") {
		t.Fatalf("revise %+v", r)
	}
	w = n.state(id, "ready")
	if w.Step.Kind != StepDesign || w.Step.Round != 2 {
		t.Fatalf("v2 step %+v", w.Step)
	}
	src, err := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if err != nil || !strings.Contains(string(src), "请把权限说明放到生成链接按钮上方") || !strings.Contains(string(src), "画面 02 邀请权限") {
		t.Fatalf("v2 source %v %s", err, src)
	}
	// The v1 card's 批准 does nothing now.
	if r := n.decide(id, Decide{Step: d1.Step, Kind: "approve", Channel: "lark"}); r.Done || !strings.Contains(r.Text, "第 1 版") {
		t.Fatalf("old approve %+v", r)
	}
	n.deliver(id, strings.Replace(designV1, "## 方案要点", "## 本轮变化\n- 已把权限说明移到邀请按钮上方。\n\n## 方案要点", 1), "01-members.png", "02-invite.png")
	w = n.state(id, "pending")
	d2 := w.Designs[1]
	if d2.Version != 2 || d2.Changes == "" || w.Designs[0].Decision == nil || w.Designs[0].Decision.Kind != "revise" {
		t.Fatalf("v2 %+v", w.Designs)
	}
	// Phone and console approve v2 at the same time: one develop step.
	var wg sync.WaitGroup
	results := make([]Decided, 4)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ch := []string{"lark", "console", "dingtalk", "console"}[i]
			r, err := DecideDesign(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: d2.Step, Kind: "approve", Channel: ch, Request: fmt.Sprintf("approve-req-%d", i)})
			if err != nil {
				t.Error(err)
			}
			results[i] = r
		}(i)
	}
	wg.Wait()
	done, winner := 0, 0
	for i, r := range results {
		if r.Done {
			done, winner = done+1, i
		}
	}
	var devSteps int
	n.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind='develop'", id).Scan(&devSteps)
	if done != 1 || devSteps != 1 {
		t.Fatalf("approvals done %d, develop steps %d: %+v", done, devSteps, results)
	}
	// A replayed request is the same decision, nothing more.
	if r := n.decide(id, Decide{Step: d2.Step, Kind: "approve", Request: fmt.Sprintf("approve-req-%d", winner)}); !r.Done {
		t.Fatalf("replay %+v", r)
	}
	n.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind='develop'", id).Scan(&devSteps)
	if devSteps != 1 {
		t.Fatalf("develop steps after replay %d", devSteps)
	}
	w = n.state(id, "ready")
	if w.Step.Kind != StepDevelop || w.Step.MemberID != n.dev.ID || w.Snapshot == "" || w.Label != "等研发开始" {
		t.Fatalf("develop %+v %q", w.Step, w.Snapshot)
	}
	if b, err := os.ReadFile(filepath.Join(w.Snapshot, "src", "export.go")); err != nil || !strings.Contains(string(b), "MARK_COMMITTED") {
		t.Fatalf("copy %v %s", err, b)
	}
	if b, _ := os.ReadFile(marker); string(b) != "WIP" {
		t.Fatal("the work tree changed")
	}
	src, _ = os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if !strings.Contains(string(src), "受邀人默认只能查看账本") || strings.Contains(string(src), "请把权限说明放到生成链接按钮上方") || strings.Contains(string(src), "主人的需求") {
		t.Fatalf("develop source carries the discussion:\n%s", src)
	}
	j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0)
	if err != nil || problem != "" || j == nil || len(j.Writable) != 1 || j.Snapshot != "" || !strings.Contains(j.Prompt, w.Snapshot) || j.WriteDir == n.env.Places.Project {
		t.Fatalf("develop prepare %+v %q %v", j, problem, err)
	}
	// The developer changes the copy and delivers.
	if err := os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n.deliver(id, "结论：已完成\n\n## 改动摘要\n- 新增邀请入口\n\n## 自测检查项\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 成员页可以发起邀请 | 实测通过 | 点了按钮 |\n")
	w = n.state(id, "pending")
	if w.Label != "等你体验" || w.Delivery == nil || len(w.Delivery.Changed) != 1 || w.Delivery.Changed[0] != "新增 src/invite.go" || w.Evidence == nil || w.Evidence.Passed != 1 {
		t.Fatalf("delivered %+v %+v", w.Delivery, w.Evidence)
	}
	if b, _ := os.ReadFile(marker); string(b) != "WIP" {
		t.Fatal("the work tree changed")
	}
}

// A question first: the owner answers, the answer goes into the next
// version's source; no develop step until a design is approved.
func TestNeedQuestionAnswer(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	n.deliver(id, "结论：需要你决定\n\n## 需要你决定\n### 家人加入后，默认可以做什么？\n- 仅查看账本（推荐）：由邀请人决定是否开启记账权限。\n- 可以查看和记账：加入后可以新增账目。\n")
	w := n.state(id, "pending")
	q := w.Designs[0]
	if q.Kind != "question" || len(q.Questions) != 1 || len(q.Questions[0].Options) != 2 || !q.Questions[0].Options[0].Recommended || q.Questions[0].Options[0].Label != "仅查看账本" {
		t.Fatalf("question %+v", q)
	}
	if _, err := DecideDesign(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: q.Step, Kind: "approve", Request: n.request()}); err == nil {
		t.Fatal("approved a question")
	}
	r := n.decide(id, Decide{Step: q.Step, Kind: "answer", Answers: map[string]string{q.Questions[0].Q: "仅查看账本"}})
	if !r.Done {
		t.Fatalf("answer %+v", r)
	}
	w = n.state(id, "ready")
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if w.Step.Round != 2 || !strings.Contains(string(src), "→ 仅查看账本") {
		t.Fatalf("v2 %+v %s", w.Step, src)
	}
}

// A team that wants it seen in the IDE: every step is manual, nothing is
// prepared for the background (zero background starts), and approving
// gives an instruction to copy.
func TestNeedVisibleTeamManual(t *testing.T) {
	n := newNeedFx(t, true)
	id := n.need("加一个邀请家人的入口")
	w := n.state(id, "ready")
	if w.Step.Attempt.Mode != "manual" || w.Instruction == "" || w.Label != "待你发送" {
		t.Fatalf("manual %+v %q", w.Step.Attempt, w.Label)
	}
	if j, _, err := Prepare(n.ctx, n.db, n.env, id, 0); j != nil || err != nil {
		t.Fatalf("prepared for the background %+v %v", j, err)
	}
	if err := n.act(id, "start"); err != nil {
		t.Fatal(err)
	}
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w = n.state(id, "pending")
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "approve"})
	w = n.state(id, "ready")
	if w.Step.Kind != StepDevelop || w.Step.Attempt.Mode != "manual" || !strings.Contains(w.Instruction, w.Snapshot) {
		t.Fatalf("develop %+v %q", w.Step.Attempt, w.Instruction)
	}
	if ids, _ := Ready(n.ctx, n.db); len(ids) != 0 {
		t.Fatalf("ready for the background: %v", ids)
	}
}

// A design that names a screen it did not draw, or has no acceptance
// points, is not accepted.
func TestNeedDesignChecked(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	w := n.get(id)
	want, _ := needWant(w)
	var head strings.Builder
	for _, f := range want {
		head.WriteString(f.key + "：" + f.value + "\n")
	}
	for _, body := range []string{
		"结论：设计完成\n\n## 方案要点\n- 一条\n",
		"结论：需要你决定\n\n## 需要你决定\n### 问题？\n- 只有一个选项\n",
		"结论：通过\n",
	} {
		if err := n.act(id, "report", func(a *Action) { a.Text = head.String() + body }); err == nil {
			t.Fatalf("accepted %q", body)
		}
	}
	// A screen that is not there: the report is accepted, approving is not.
	if err := n.act(id, "report", func(a *Action) { a.Text = head.String() + designV1 }); err != nil {
		t.Fatal(err)
	}
	w = n.state(id, "pending")
	if _, err := DecideDesign(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Designs[0].Step, Kind: "approve", Request: n.request()}); err == nil || !strings.Contains(err.Error(), "的文件不见了") {
		t.Fatalf("approved without screens: %v", err)
	}
}

// The phone's design card: 查看设计稿 lists the screens, 提出修改 points to the
// console, 批准 on an old card changes nothing, a repeated delivery of the
// same tap is one approval, and the card names the version and the cost.
func TestNeedPhone(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	c, err := DesignCard(n.ctx, n.db, n.env, id)
	if err != nil || c.Kind != "design" || c.Version != 1 || c.Manual || !strings.Contains(c.Body, "设计稿**：2 张（成员页入口、邀请权限）") || !strings.Contains(c.Body, "批准后将自动开始研发") ||
		!strings.Contains(c.Plain, "这个渠道用不了按钮") {
		t.Fatalf("card %v %+v", err, c)
	}
	if _, text, _, err := PhoneAction(n.ctx, n.db, n.env, id, "design-v1", "lark:a"); err != nil || !strings.Contains(text, "02 邀请权限") || !strings.Contains(text, "受邀人默认只能查看账本") {
		t.Fatalf("design %v %q", err, text)
	}
	if _, text, _, _ := PhoneAction(n.ctx, n.db, n.env, id, "revise-v1", "lark:b"); !strings.Contains(text, "控制台") {
		t.Fatalf("revise %q", text)
	}
	w := n.get(id)
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "revise", Text: "改一下"})
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	if _, text, _, _ := PhoneAction(n.ctx, n.db, n.env, id, "approve-v1", "lark:c"); !strings.Contains(text, "设计稿已更新") || !strings.Contains(text, "没有启动研发") {
		t.Fatalf("old approve %q", text)
	}
	for i := 0; i < 2; i++ {
		if _, text, _, err := PhoneAction(n.ctx, n.db, n.env, id, "approve-v2", "lark:d"); err != nil || !strings.Contains(text, "批准") {
			t.Fatalf("approve %v %q", err, text)
		}
	}
	var dev int
	n.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind='develop'", id).Scan(&dev)
	if dev != 1 {
		t.Fatalf("%d develop steps", dev)
	}
	if _, _, _, err := PhoneAction(n.ctx, n.db, n.env, id, "approve-v9", "lark:e"); err != nil {
		t.Fatal(err)
	}
}

// The design files replaced: before the approval the version cannot be
// approved; after it the developer's package is not made from them. A
// product member changed meanwhile pauses the design step.
func TestNeedReplacedAndChanged(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	report := filepath.Join(n.env.Handoff, reportOf(w))
	b, _ := os.ReadFile(report)
	os.WriteFile(report, append(b, []byte("\n多写了一行\n")...), 0o600)
	if _, err := DecideDesign(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Designs[0].Step, Kind: "approve", Request: n.request()}); err == nil || !strings.Contains(err.Error(), "改过") {
		t.Fatalf("approved a changed report: %v", err)
	}
	os.WriteFile(report, b, 0o600)
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "approve"})
	w = n.state(id, "ready")
	screen := filepath.Join(n.env.Handoff, needDir(&Work{ID: id, SourceKind: "need", Step: &Step{Kind: StepDesign, Round: 1}}), "02-invite.png")
	os.WriteFile(screen, []byte("换过的图"), 0o600)
	if err := n.act(id, "retry"); err != nil {
		t.Fatal(err)
	}
	w = n.state(id, "review")
	if !strings.Contains(w.Reason, "邀请权限") || !strings.Contains(w.Reason, "改过") {
		t.Fatalf("reason %q", w.Reason)
	}
	// Another need: its product member changes tool while it waits.
	id2 := n.need("另一个需求")
	m := n.product
	m.Tool = "kiro"
	n.reload()
	if _, err := Apply(n.ctx, n.db, Change{Action: "save", TeamID: n.team.ID, ModuleID: n.team.Modules[0].ID, Revision: n.team.Revision, Member: m}, n.ok); err != nil {
		t.Fatal(err)
	}
	if w := n.state(id2, "paused"); !strings.Contains(w.Reason, "产品成员换了 AI 工具") {
		t.Fatalf("paused %q", w.Reason)
	}
}

// A screen replaced after delivery (same name, report and version), gone,
// or never recorded: neither the console nor the phone approves the
// version, nothing is decided and no develop step exists; asking for a new
// version still works.
func TestNeedScreenReplacedBeforeApprove(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	step := w.Designs[0].Step
	dir := filepath.Join(n.env.Handoff, needDir(w))
	screen := filepath.Join(dir, "02-invite.png")
	if err := os.WriteFile(screen, []byte("另一张图"), 0o600); err != nil {
		t.Fatal(err)
	}
	nothing := func(what string) {
		t.Helper()
		var dev, dec int
		n.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind='develop'", id).Scan(&dev)
		n.db.QueryRow("SELECT COUNT(*) FROM team_decision WHERE task_id=?", id).Scan(&dec)
		if dev != 0 || dec != 0 {
			t.Fatalf("%s: %d develop steps, %d decisions", what, dev, dec)
		}
		if ids, _ := Ready(n.ctx, n.db); len(ids) != 0 {
			t.Fatalf("%s: ready %v", what, ids)
		}
		n.state(id, "pending")
	}
	approve := func(want string) {
		t.Helper()
		_, err := DecideDesign(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: step, Kind: "approve", Request: n.request()})
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "没有启动研发") {
			t.Fatalf("console approved: %v", err)
		}
		nothing("console " + want)
	}
	approve("「邀请权限」在交付后被替换了")
	w = n.get(id)
	if s := w.Designs[0].Screens[1]; s.Problem != "replaced" || s.SHA == s.Found || s.Found != Digest([]byte("另一张图")) {
		t.Fatalf("screen %+v", s)
	}
	_, text, _, err := PhoneAction(n.ctx, n.db, n.env, id, "approve-v1", "lark:replaced")
	if err != nil || !strings.Contains(text, "被替换") || !strings.Contains(text, "没有启动研发") || !strings.Contains(text, "控制台") {
		t.Fatalf("phone approve %v %q", err, text)
	}
	nothing("phone")
	if _, text, _, _ := PhoneAction(n.ctx, n.db, n.env, id, "design-v1", "lark:look"); !strings.Contains(text, "02 邀请权限（交付后被替换了") {
		t.Fatalf("phone design %q", text)
	}
	os.Remove(screen)
	approve("「邀请权限」的文件不见了")
	os.WriteFile(screen, []byte("PNG 02-invite.png1"), 0o600) // as delivered
	n.db.Exec("UPDATE team_screen SET path=path||'.x' WHERE step_id=? AND path LIKE '%01-members.png'", step)
	approve("「成员页入口」没有交付记录，无法核对")
	if r := n.decide(id, Decide{Step: step, Kind: "revise", Text: "图被换过，请重新交一版"}); !r.Done || r.Latest != 2 {
		t.Fatalf("revise %+v", r)
	}
	var dev int
	n.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind='develop'", id).Scan(&dev)
	if dev != 0 {
		t.Fatalf("%d develop steps", dev)
	}
}

// A new version keeps a screen unchanged (same content, new folder) and
// has two screens with the same content: each version and screen keeps its
// own record, so all of them show and the version is approved once.
func TestNeedScreenKeptInNewVersion(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	v1dir := filepath.Join(n.env.Handoff, needDir(w))
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "revise", Text: "只改第 02 张"})
	n.act(id, "start")
	w = n.get(id)
	dir := filepath.Join(n.env.Handoff, needDir(w))
	mkdirs(t, dir)
	same, _ := os.ReadFile(filepath.Join(v1dir, "01-members.png"))
	for name, b := range map[string][]byte{"01-members.png": same, "02-invite.png": []byte("改过的邀请权限"), "03-copy.png": same} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	n.deliver(id, designV1+"| 03 | 同一张图 | 03-copy.png |\n")
	w = n.state(id, "pending")
	var rows int
	n.db.QueryRow("SELECT COUNT(*) FROM team_screen WHERE task_id=?", id).Scan(&rows)
	if rows != 5 || len(w.Designs) != 2 || len(w.Designs[0].Screens) != 2 || len(w.Designs[1].Screens) != 3 {
		t.Fatalf("%d screens recorded, designs %+v", rows, w.Designs)
	}
	for _, d := range w.Designs {
		for _, s := range d.Screens {
			var sum string
			if err := n.db.QueryRow("SELECT sha256 FROM team_screen WHERE task_id=? AND path=?", id, s.File).Scan(&sum); err != nil || sum != s.SHA || s.Problem != "" {
				t.Fatalf("v%d %+v: %q %v", d.Version, s, sum, err)
			}
		}
	}
	if a, b := w.Designs[0].Screens[0], w.Designs[1].Screens[0]; a.SHA != b.SHA || a.File == b.File {
		t.Fatalf("kept screen %+v %+v", a, b)
	}
	for i := 0; i < 2; i++ {
		n.decide(id, Decide{Step: w.Designs[1].Step, Kind: "approve", Request: "page-approve-kept"})
	}
	var dev int
	n.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind='develop'", id).Scan(&dev)
	if dev != 1 {
		t.Fatalf("%d develop steps", dev)
	}
	if w = n.state(id, "ready"); len(w.Designs[1].Decision.Pinned) != 3 {
		t.Fatalf("pinned %+v", w.Designs[1].Decision)
	}
}
