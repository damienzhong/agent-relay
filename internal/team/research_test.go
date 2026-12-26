package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// researchFx is a 调研整理 need handed to a research member, with the
// models the butler picked for it.
func researchFx(t *testing.T) (*needFx, Member, int64) {
	t.Helper()
	n := newNeedFx(t, false)
	r := Member{Name: "调研", Role: "research", Tool: "claude", Deliverable: "调研报告", Prompt: "只读，写报告"}
	if _, err := Apply(n.ctx, n.db, Change{Action: "save", TeamID: n.team.ID, ModuleID: n.team.Modules[0].ID, Revision: n.team.Revision, Member: r}, n.ok); err != nil {
		t.Fatal(err)
	}
	n.reload()
	for _, a := range n.team.Modules[0].Members {
		if a.Role == "research" {
			r = a
		}
	}
	id := n.need("梳理一下 workspace 下面的目录都是干嘛的", func(in *NeedIntake) {
		in.Flow, in.MemberID = NeedResearch, r.ID
		in.Models = map[string]RoleModel{"research": {Model: "sonnet", Effort: "medium"}}
	})
	return n, r, id
}

const researchText = "结论：已完成\n\n## 结论\n- 7 个 huiying-* 目录是 worktree\n\n## 正文\n| 目录 | 是什么 |\n|---|---|\n| huiying/ | 主仓库 |\n\n## 要你定\n- A：只挪产物\n\n## 怎么得出的\n- ls、git worktree list\n"

// 调研整理（v27 17a）：交给调研成员，用交活时挑的模型；只读的任务包和报告格式；
// 交上来等你看结论，不进测试；收下就结束，报告存进项目的 docs/调研/，不盖掉已有的；
// 反馈修改还是交回调研成员。
func TestResearchFlow(t *testing.T) {
	n, r, id := researchFx(t)
	w := n.state(id, "ready")
	if w.NeedFlow != NeedResearch || w.Step.Kind != StepDevelop || w.Step.MemberID != r.ID || w.Source != "调研整理" || w.Label != "等调研开始" {
		t.Fatalf("research %+v %+v %q", w, w.Step, w.Label)
	}
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if s := string(src); !strings.Contains(s, "调研交接") || !strings.Contains(s, "报告要做到") || !strings.Contains(s, "不改、不挪、不删") {
		t.Fatalf("source:\n%s", s)
	}
	pkg, _ := os.ReadFile(filepath.Join(n.env.Handoff, packageOf(w)))
	if s := string(pkg); !strings.Contains(s, "调研任务包 · "+Code(id)) || !strings.Contains(s, "调研人：调研") || !strings.Contains(s, "## 要你定") || strings.Contains(s, "自测检查项") {
		t.Fatalf("package:\n%s", s)
	}
	j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0)
	if err != nil || problem != "" || j == nil {
		t.Fatalf("prepare %+v %q %v", j, problem, err)
	}
	if j.Member.Model != "sonnet" || j.Member.Effort != "medium" || !strings.Contains(j.Prompt, "只读") {
		t.Fatalf("job member %+v", j.Member)
	}
	// The member itself is not changed.
	n.reload()
	for _, a := range n.team.Modules[0].Members {
		if a.ID == r.ID && (a.Model != "" || a.Effort != "") {
			t.Fatalf("member changed %+v", a)
		}
	}
	n.deliver(id, researchText)
	w = n.state(id, "pending")
	if n.steps(id, StepTest) != 0 || w.Label != "等你看结论" || !strings.Contains(w.Reason, "等你看结论") {
		t.Fatalf("delivered %q %q", w.Label, w.Reason)
	}
	card, err := ProductCard(n.ctx, n.db, n.env, id)
	if err != nil || !card.Read || !card.Solo || card.NoPass || !strings.Contains(card.Title, "调研报告") || !strings.Contains(card.Body, "worktree") || strings.Contains(card.Body, "通过体验") {
		t.Fatalf("card %v %+v", err, card)
	}
	if _, err := DecideProduct(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Step.ID, Kind: "redesign", Request: n.request()}); err == nil {
		t.Fatal("redesigned a research need")
	}
	// Feedback goes back to the research member.
	n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "revise", Text: "把 logs 也拆开"})
	w = n.state(id, "ready")
	if w.Step.MemberID != r.ID || w.Step.Round != 2 {
		t.Fatalf("revise went to %+v", w.Step)
	}
	n.deliver(id, researchText)
	w = n.state(id, "pending")
	// A file of that name is there: it is not overwritten.
	dir := filepath.Join(n.team.Project, "docs", "调研")
	mkdirs(t, dir)
	first := filepath.Join(dir, Code(id)+" "+w.Title+".md")
	if err := os.WriteFile(first, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "approve"})
	if !d.Done || !strings.Contains(d.Text, "收下") || !strings.Contains(d.Text, "docs/调研/") {
		t.Fatalf("take %+v", d)
	}
	w = n.state(id, "closed")
	if b, _ := os.ReadFile(first); string(b) != "mine" {
		t.Fatalf("overwrote %q", b)
	}
	kept, err := os.ReadFile(filepath.Join(dir, Code(id)+" "+w.Title+" (2).md"))
	if err != nil || !strings.HasPrefix(string(kept), "## 结论") || strings.Contains(string(kept), "调研人") {
		t.Fatalf("kept %q %v", kept, err)
	}
	if n.steps(id, StepTest) != 0 || len(w.Releases) != 0 {
		t.Fatal("research went to test or release")
	}
}

// 交活时挑的模型：认得的角色和写法才收；Kiro 没指定模型时不带强度。
func TestTaskModels(t *testing.T) {
	if _, err := modelsJSON(map[string]RoleModel{"boss": {Model: "opus"}}); err == nil {
		t.Fatal("unknown role taken")
	}
	if _, err := modelsJSON(map[string]RoleModel{"dev": {Model: "opus; rm"}}); err == nil {
		t.Fatal("bad model taken")
	}
	if s, err := modelsJSON(map[string]RoleModel{"dev": {}}); err != nil || s != "" {
		t.Fatalf("empty %q %v", s, err)
	}
	m := withModel(Member{Tool: "kiro", Model: "claude-opus-5.5", Effort: "max"}, RoleModel{Effort: "low"})
	if m.Model != "claude-opus-5.5" || m.Effort != "low" {
		t.Fatalf("effort alone %+v", m)
	}
	if m := withModel(Member{Tool: "kiro"}, RoleModel{Effort: "low"}); m.Effort != "" {
		t.Fatalf("kiro effort with no model %+v", m)
	}
	if m := withModel(Member{Tool: "claude", Model: "opus", Effort: "max"}, RoleModel{Model: "sonnet"}); m.Model != "sonnet" || m.Effort != "" {
		t.Fatalf("model %+v", m)
	}
}

// 管家直接答（v27 17a）：只读能答的直接答，带表和做法；没有答案的 answer 不算；
// 成员带模型和强度，写法不对的、这台 Mac 上没有的、给别的工具挑的都去掉。
func TestParsePlanAnswerAndModels(t *testing.T) {
	f := newWorkFx(t)
	reply := "```json\n" + `{"flow":"answer","say":"这句话里有两件事","answer":"| 目录 | 是什么 |\n|---|---|\n| a | b |","ask":"第二步：汇总怎么做？",` +
		`"options":[{"title":"A · 只挪产物","tag":"好撤回","tone":"ok","desc":"挪 logs","button":"按 A 做","goal":"把产物挪进 huiying/docs/"},{"title":"B","tone":"red","goal":"连 worktree 一起挪"},{"title":"先不汇总","goal":""},{"title":"第四种"}],"members":[{"role":"dev","tool":"kiro"}]}` + "\n```"
	p, ok := ParsePlan(reply)
	if !ok || p.Flow != FlowAnswer {
		t.Fatalf("%+v %v", p, ok)
	}
	fitPlan(&f.team, &p)
	if len(p.Members) != 0 || !strings.Contains(p.Answer, "| a | b |") || !strings.Contains(p.Answer, "\n") || len(p.Options) != 3 || p.Ask == "" {
		t.Fatalf("answer %+v", p)
	}
	if o := p.Options[1]; o.Tone != "gray" || o.Button != "按这个做" {
		t.Fatalf("option b %+v", o)
	}
	if o := p.Options[2]; o.Button != "就这样" || o.Goal != "" {
		t.Fatalf("option c %+v", o)
	}
	if _, ok := ParsePlan(`{"flow":"answer","answer":"  "}`); ok {
		t.Fatal("an answer with nothing taken")
	}
	p, ok = ParsePlan(`{"flow":"research","members":[{"role":"research","tool":"claude","model":"sonnet","effort":"MEDIUM","model_why":"读写文字，Sonnet 够用"}],"saving":60.4}`)
	if !ok || p.Flow != NeedResearch || p.Saving != 60 {
		t.Fatalf("research %+v %v", p, ok)
	}
	fitPlan(&f.team, &p)
	if m := p.Members[0]; !m.Hire || m.Role != "research" || m.Model != "sonnet" || m.Effort != "medium" || m.ModelWhy == "" || m.Why != roleWhy["research"] {
		t.Fatalf("research member %+v", m)
	}
	if hire := HireFor(p); len(hire) != 1 || hire[0].Name != "调研" || hire[0].Model != "sonnet" || hire[0].Effort != "medium" || WriteArea(hire[0].Role) == "" {
		t.Fatalf("hire %+v", hire)
	}
	// The resident dev is on codex: a model picked for kiro is not its; a
	// bad effort goes.
	p = RecPlan{Flow: NeedSmall, Members: []RecMember{{Role: "dev", Tool: "kiro", Model: "claude-sonnet-5.5", Effort: "low"}, {Role: "qa", Effort: "turbo", ModelWhy: "x"}}, Saving: 120}
	fitPlan(&f.team, &p)
	if d := p.Members[0]; d.Model != "" || d.Effort != "low" || d.Hire {
		t.Fatalf("dev %+v", d)
	}
	if q := p.Members[1]; q.Effort != "" || q.ModelWhy != "" {
		t.Fatalf("qa %+v", q)
	}
	if p.Saving != 0 {
		t.Fatalf("saving %d", p.Saving)
	}
	p = RecPlan{Flow: NeedResearch, Members: []RecMember{{Role: "research", Tool: "kiro", Model: "made-up-1", Effort: "low"}}}
	fitPlan(&f.team, &p)
	knownModels(&p, map[string][]string{"kiro": {"claude-sonnet-5.5"}})
	if m := p.Members[0]; m.Model != "" || m.Effort != "" {
		t.Fatalf("unknown kiro model kept %+v", m)
	}
	if got := PlanModels(RecPlan{Members: []RecMember{{Role: "dev", Model: "sonnet"}, {Role: "qa"}}}); len(got) != 1 || got["dev"].Model != "sonnet" {
		t.Fatalf("plan models %+v", got)
	}
	if ModelShort("claude-sonnet-4.5-20250929") != "Sonnet 4.5" || ModelShort("opus") != "Opus" || ModelShort("") != "默认" {
		t.Fatal(ModelShort("claude-sonnet-4.5-20250929"))
	}
	// An answer recommendation is accepted with no task.
	now := time.Now()
	r, _, err := AskButler(f.ctx, f.db, f.team.ID, "梳理一下目录", "req-answer-1", Butler{Team: f.team.ID, Tool: "kiro"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if r, err = EndRec(f.ctx, f.db, r.ID, Ended{OK: true, Reply: reply}, "", now); err != nil || r.Fallback || r.Plan.Flow != FlowAnswer || len(r.Plan.Options) != 3 {
		t.Fatalf("end %+v %v", r, err)
	}
	if text := RecText("慧赢", r, *r.Plan); !strings.Contains(text, "完整的表回电脑看") || !strings.Contains(text, "· a：b") {
		t.Fatalf("rec text %s", text)
	}
	if r, err = DecideRec(f.ctx, f.db, r.ID, "accepted", FlowAnswer, 0, now); err != nil || r.Chosen != FlowAnswer {
		t.Fatalf("decide %+v %v", r, err)
	}
}
