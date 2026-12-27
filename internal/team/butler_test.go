package team

import (
	"strings"
	"testing"
	"time"
)

// 管家的回答：最后一个 JSON 代码块；流程和角色只认已知的，读不懂就不算。
func TestParsePlan(t *testing.T) {
	reply := "先看了设置页。\n```json\n{\"flow\":\"feature\",\"say\":\"先出个稿\"}\n```\n改主意了：\n```json\n" +
		`{"flow":"Small","say":"这件事我建议按「小改动」走","why":"只改设置页一处","members":[{"role":"dev","tool":"kiro","why":"上周改过设置页"},{"role":"boss","tool":"x"},{"role":"QA","tool":"codex","why":"大字号下看一遍"}],"minutes":59.6,"credits":"3"}` +
		"\n```"
	p, ok := ParsePlan(reply)
	if !ok || p.Flow != NeedSmall || p.Minutes != 60 || p.Credits != 0 || len(p.Members) != 2 || p.Members[1].Role != "qa" || p.Members[1].Tool != "codex" {
		t.Fatalf("%+v %v", p, ok)
	}
	if _, ok := ParsePlan(`{"flow":"deploy"}`); ok {
		t.Fatal("unknown flow taken")
	}
	if _, ok := ParsePlan("没想好"); ok {
		t.Fatal("no JSON taken")
	}
	if p, ok := ParsePlan(`好的 {"flow":"solo","minutes":30}`); !ok || p.Flow != NeedSolo || p.Minutes != 30 {
		t.Fatalf("bare object %+v %v", p, ok)
	}
}

// 推荐的成员按流程补齐：团队里有的用常驻的那位（工具以成员为准），没有的招一位；
// 模型说的工具不认识就用团队里已有的工具。
func TestFitPlanUsesResidentsAndHires(t *testing.T) {
	f := newWorkFx(t)
	p := RecPlan{Flow: NeedFeature, Members: []RecMember{{Role: "dev", Tool: "claude", Why: "改首页"}, {Role: "product", Tool: "vim"}}, Minutes: -5, Credits: -1}
	fitPlan(&f.team, &p)
	if len(p.Members) != 3 || p.Minutes != 0 || p.Credits != 0 || p.Say == "" || p.Why == "" {
		t.Fatalf("%+v", p)
	}
	prod, dev, qa := p.Members[0], p.Members[1], p.Members[2]
	if prod.Role != "product" || !prod.Hire || prod.Tool != f.team.Modules[0].Members[0].Tool || prod.Why != roleWhy["product"] {
		t.Fatalf("product %+v", prod)
	}
	if dev.Hire || dev.Member != f.dev.ID || dev.Tool != "codex" || dev.Why != "改首页" {
		t.Fatalf("dev %+v", dev)
	}
	if qa.Hire || qa.Member != f.qa.ID || qa.Name != "独立验收" {
		t.Fatalf("qa %+v", qa)
	}
}

// 问管家 → 在想 → 回答读不懂按字挑（带上换过的流程）→ 用户的决定记下来，这周的数跟着变。
func TestButlerRecommendation(t *testing.T) {
	f := newWorkFx(t)
	now := time.Date(2026, 12, 25, 21, 0, 0, 0, time.Local)
	b := Butler{Team: f.team.ID, Tool: "kiro", Model: "claude-opus-5.5"}
	if _, _, err := AskButler(f.ctx, f.db, f.team.ID, "设置页字号跟随系统", "req-butler-1", Butler{}, now); err == nil {
		t.Fatal("asked with no tool")
	}
	r, existing, err := AskButler(f.ctx, f.db, f.team.ID, "设置页字号跟随系统", "req-butler-1", b, now)
	if err != nil || existing || r.State != "thinking" || r.Tool != "kiro" || r.Model != "claude-opus-5.5" {
		t.Fatalf("%+v %v %v", r, existing, err)
	}
	if again, existing, err := AskButler(f.ctx, f.db, f.team.ID, "设置页字号跟随系统", "req-butler-1", b, now); err != nil || !existing || again.ID != r.ID {
		t.Fatalf("again %+v %v %v", again, existing, err)
	}
	if _, _, err := AskButler(f.ctx, f.db, f.team.ID, "另一件", "req-butler-2", b, now); err == nil || !strings.Contains(err.Error(), "还在想") {
		t.Fatalf("second while thinking: %v", err)
	}
	turn, err := PrepareRec(f.ctx, f.db, r.ID, now, nil)
	if err != nil || turn == nil {
		t.Fatal(turn, err)
	}
	for _, want := range []string{"设置页字号跟随系统", "服务端研发", "独立验收", "只能是 answer、research、feature、small、fix、solo", "调研整理", "kiro：不知道有哪些", "```json"} {
		if !strings.Contains(turn.Prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	// 读不懂的回答：按字挑（「字号」这句是小改动）。
	r, err = EndRec(f.ctx, f.db, r.ID, Ended{OK: true, Reply: "我觉得挺简单的", Credits: 1.5}, "sid-1", now.Add(20*time.Second))
	if err != nil || r.State != "ready" || !r.Fallback || r.Plan == nil || r.Plan.Flow != NeedSmall || r.Error == "" || r.Credits != 1.5 || r.Reply != "我觉得挺简单的" {
		t.Fatalf("fallback %+v %v", r, err)
	}
	if again, err := EndRec(f.ctx, f.db, r.ID, Ended{OK: true, Reply: `{"flow":"feature"}`}, "", now); err != nil || again.Plan.Flow != NeedSmall {
		t.Fatalf("ended twice %+v %v", again, err)
	}
	w, err := Week(f.ctx, f.db, f.team.ID, now.Add(-time.Hour))
	if err != nil || w.Recs != 1 || w.Decided != 0 || w.Credits != 1.5 {
		t.Fatalf("week %+v %v", w, err)
	}
	if _, err := DecideRec(f.ctx, f.db, r.ID, "accepted", "", 9999, now); err == nil {
		t.Fatal("a task of no team taken")
	}
	if r, err = DecideRec(f.ctx, f.db, r.ID, "accepted", NeedSmall, 0, now); err != nil || r.State != "accepted" || r.Chosen != NeedSmall {
		t.Fatalf("accept %+v %v", r, err)
	}
	if _, err := DecideRec(f.ctx, f.db, r.ID, "dropped", "", 0, now); err == nil {
		t.Fatal("decided twice")
	}
	// A recommendation answered in JSON, taken by hand with another flow:
	// not counted as accepted.
	r2, _, err := AskButler(f.ctx, f.db, f.team.ID, "首页加一个收益日历", "req-butler-3", b, now)
	if err != nil {
		t.Fatal(err)
	}
	r2, err = EndRec(f.ctx, f.db, r2.ID, Ended{OK: true, Reply: "```json\n{\"flow\":\"feature\",\"members\":[{\"role\":\"product\",\"tool\":\"claude\"}],\"minutes\":480,\"credits\":20}\n```"}, "", now)
	if err != nil || r2.Fallback || r2.Plan.Flow != NeedFeature || !r2.Plan.Members[0].Hire || r2.Plan.Members[0].Tool != "claude" {
		t.Fatalf("json %+v %v", r2, err)
	}
	// 我来配 while it thinks: the answer that comes later is kept, the decision stays.
	r4, _, _ := AskButler(f.ctx, f.db, f.team.ID, "改个文案", "req-butler-5", b, now)
	if _, err := DecideRec(f.ctx, f.db, r4.ID, "dropped", "", 0, now); err != nil {
		t.Fatal(err)
	}
	if r4, err = EndRec(f.ctx, f.db, r4.ID, Ended{OK: true, Reply: `{"flow":"small"}`, Credits: 0.5}, "", now); err != nil || r4.State != "dropped" || r4.Credits != 0.5 || r4.Plan == nil {
		t.Fatalf("late answer %+v %v", r4, err)
	}
	f.db.Exec("DELETE FROM butler_rec WHERE id=?", r4.ID)
	if _, err := DecideRec(f.ctx, f.db, r2.ID, "manual", "", 0, now); err != nil {
		t.Fatal(err)
	}
	if r2, err = DecideRec(f.ctx, f.db, r2.ID, "manual", NeedSolo, 0, now); err != nil || r2.Chosen != NeedSolo {
		t.Fatalf("manual sent %+v %v", r2, err)
	}
	if w, _ = Week(f.ctx, f.db, f.team.ID, now.Add(-time.Hour)); w.Recs != 2 || w.Decided != 2 || w.Accepted != 1 {
		t.Fatalf("week %+v", w)
	}
	// The next prompt knows what the owner did with the last ones.
	r3, _, _ := AskButler(f.ctx, f.db, f.team.ID, "修一下登录报错", "req-butler-4", b, now)
	turn, _ = PrepareRec(f.ctx, f.db, r3.ID, now, nil)
	if !strings.Contains(turn.Prompt, "用户自己配，最后走了「一个人干」") || !strings.Contains(turn.Prompt, "用户照办了") {
		t.Fatalf("history missing:\n%s", turn.Prompt)
	}
	// A turn whose process went away falls back after the limit.
	if err := StaleRecs(f.ctx, f.db, f.team.ID, now.Add(ButlerLimit)); err != nil {
		t.Fatal(err)
	}
	if r3, _ = RecByID(f.ctx, f.db, r3.ID); r3.State != "thinking" {
		t.Fatal("stale too early")
	}
	if err := StaleRecs(f.ctx, f.db, f.team.ID, now.Add(ButlerLimit+2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if r3, _ = RecByID(f.ctx, f.db, r3.ID); r3.State != "ready" || !r3.Fallback || r3.Plan.Flow != NeedFix {
		t.Fatalf("stale %+v", r3)
	}
	recs, err := Recs(f.ctx, f.db, f.team.ID, 6)
	if err != nil || len(recs) != 3 || recs[0].ID != r3.ID {
		t.Fatalf("recs %d %v", len(recs), err)
	}
}

// 管家的模型：空工具是跟着最好的；写法不对的模型不收。
func TestSetButler(t *testing.T) {
	f := newWorkFx(t)
	now := time.Now()
	if b, err := ButlerOf(f.ctx, f.db, f.team.ID); err != nil || b.Tool != "" {
		t.Fatal(b, err)
	}
	if err := SetButler(f.ctx, f.db, Butler{Team: f.team.ID, Tool: "claude", Model: "opus; rm"}, now); err == nil {
		t.Fatal("bad model taken")
	}
	if err := SetButler(f.ctx, f.db, Butler{Team: f.team.ID, Tool: "gemini"}, now); err == nil {
		t.Fatal("unknown tool taken")
	}
	if err := SetButler(f.ctx, f.db, Butler{Team: 999, Tool: "claude"}, now); err == nil {
		t.Fatal("no team taken")
	}
	if err := SetButler(f.ctx, f.db, Butler{Team: f.team.ID, Tool: "claude", Model: "opus"}, now); err != nil {
		t.Fatal(err)
	}
	if b, _ := ButlerOf(f.ctx, f.db, f.team.ID); b.Tool != "claude" || b.Model != "opus" {
		t.Fatal(b)
	}
	if err := SetButler(f.ctx, f.db, Butler{Team: f.team.ID, Model: "opus"}, now); err != nil {
		t.Fatal(err)
	}
	if b, _ := ButlerOf(f.ctx, f.db, f.team.ID); b.Tool != "" || b.Model != "" {
		t.Fatal(b)
	}
}

// 别再参考这条：照办过的推荐被标成别再参考后，下一次提示词不再带它；
// 恢复后又带上；没处理的和先不办的本来就不参考，标不了。
func TestForgetRec(t *testing.T) {
	f := newWorkFx(t)
	now := time.Date(2026, 12, 25, 21, 0, 0, 0, time.Local)
	b := Butler{Team: f.team.ID, Tool: "kiro"}
	r, _, err := AskButler(f.ctx, f.db, f.team.ID, "把字号改成蓝色了啊打错的", "req-forget-1", b, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ForgetRec(f.ctx, f.db, r.ID, true); err == nil {
		t.Fatal("forgot a recommendation still thinking")
	}
	if _, err := EndRec(f.ctx, f.db, r.ID, Ended{OK: true, Reply: `{"flow":"small"}`}, "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := DecideRec(f.ctx, f.db, r.ID, "accepted", NeedSmall, 0, now); err != nil {
		t.Fatal(err)
	}
	next := func(req string) string {
		t.Helper()
		n, _, err := AskButler(f.ctx, f.db, f.team.ID, "下一件", req, b, now)
		if err != nil {
			t.Fatal(err)
		}
		turn, err := PrepareRec(f.ctx, f.db, n.ID, now, nil)
		if err != nil || turn == nil {
			t.Fatal(turn, err)
		}
		if _, err := DecideRec(f.ctx, f.db, n.ID, "dropped", "", 0, now); err != nil {
			t.Fatal(err)
		}
		return turn.Prompt
	}
	if p := next("req-forget-2"); !strings.Contains(p, "把字号改成蓝色了啊打错的") {
		t.Fatalf("taken one missing:\n%s", p)
	}
	if got, err := ForgetRec(f.ctx, f.db, r.ID, true); err != nil || !got.Forgotten {
		t.Fatalf("forget %+v %v", got, err)
	}
	if p := next("req-forget-3"); strings.Contains(p, "把字号改成蓝色了啊打错的") {
		t.Fatalf("forgotten one still in the prompt:\n%s", p)
	}
	if recs, _ := Recs(f.ctx, f.db, f.team.ID, 6); len(recs) != 3 {
		t.Fatalf("the record is gone: %d", len(recs))
	}
	if got, err := ForgetRec(f.ctx, f.db, r.ID, false); err != nil || got.Forgotten {
		t.Fatalf("remember %+v %v", got, err)
	}
	if p := next("req-forget-4"); !strings.Contains(p, "把字号改成蓝色了啊打错的") {
		t.Fatalf("remembered one missing:\n%s", p)
	}
	recs, _ := Recs(f.ctx, f.db, f.team.ID, 6)
	if _, err := ForgetRec(f.ctx, f.db, recs[0].ID, true); err == nil {
		t.Fatal("forgot a dropped recommendation")
	}
}

// 「运维&支持」成员（ops）能加进团队，存下来的角色还是 ops。
func TestOpsMemberCanJoin(t *testing.T) {
	f := newWorkFx(t)
	ops := Member{Name: "运维与支持", Role: "ops", Tool: "kiro", Deliverable: "巡检报告", Prompt: "巡检日志", Model: "synthetic-model"}
	if _, err := Apply(f.ctx, f.db, Change{Action: "create", Name: "运维团队", Project: f.env.Places.Project, Handoff: f.env.Handoff, ModuleName: "运维", Members: []Member{ops}}, f.ok); err != nil {
		t.Fatalf("ops member: %v", err)
	}
	var n int
	if err := f.db.QueryRow("SELECT COUNT(*) FROM team_member WHERE role='ops'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("ops members %d %v", n, err)
	}
}
