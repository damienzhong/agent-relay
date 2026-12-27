package team

import (
	"strings"
	"testing"
	"time"
)

func TestIsQuestion(t *testing.T) {
	for _, q := range []string{"现在怎么样", "团队现在怎么样？", "T-12 卡在哪", "这周花了多少", "为什么 T-3 退回了", "登录页改完了吗", "额度还够吗？"} {
		if !IsQuestion(q) {
			t.Errorf("%q is a question", q)
		}
	}
	for _, w := range []string{"设置页的字号改成跟随系统", "首页加一个收益日历，能按月看每天赚了多少", "修一下登录闪退", "修一下列表卡住的问题", "把导出改成能选月份？"} {
		if IsQuestion(w) {
			t.Errorf("%q is work", w)
		}
	}
}

// 现在怎么样、T-x 卡在哪、这周花了多少：本机查记录答，不调模型；别的问题要管家想。
func TestButlerQuestions(t *testing.T) {
	f := newWorkFx(t)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.Local)
	b := Butler{Team: f.team.ID, Tool: "kiro", Model: "claude-opus-5.5"}
	n, existing, err := AskQuestion(f.ctx, f.db, f.env, f.team.ID, "现在怎么样", "req-qa-0001", "console", b, now)
	if err != nil || existing || n.State != "ready" || !strings.Contains(n.Answer, "现在团队手上没活") || !strings.Contains(n.Answer, "没有调用 AI") {
		t.Fatalf("%+v %v", n, err)
	}
	id, _, err := f.create(f.intake(f.note, false))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("UPDATE team_task SET state='pending' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	n, _, _ = AskQuestion(f.ctx, f.db, f.env, f.team.ID, "现在怎么样？", "req-qa-0002", "console", b, now)
	if !strings.Contains(n.Answer, "1 件等你") || !strings.Contains(n.Answer, Code(id)) {
		t.Fatalf("now %q", n.Answer)
	}
	n, _, _ = AskQuestion(f.ctx, f.db, f.env, f.team.ID, Code(id)+" 卡在哪", "req-qa-0003", "console", b, now)
	if !strings.HasPrefix(n.Answer, Code(id)) || !strings.Contains(n.Answer, "最近") {
		t.Fatalf("task %q", n.Answer)
	}
	if n, _, _ = AskQuestion(f.ctx, f.db, f.env, f.team.ID, "T-999 卡在哪", "req-qa-0004", "console", b, now); !strings.Contains(n.Answer, "没有 T-999") {
		t.Fatalf("missing %q", n.Answer)
	}
	n, _, _ = AskQuestion(f.ctx, f.db, f.env, f.team.ID, "这周花了多少", "req-qa-0005", "console", b, now)
	if !strings.Contains(n.Answer, "还没花额度") {
		t.Fatalf("cost %q", n.Answer)
	}
	if _, err := f.db.Exec("INSERT INTO butler_rec (team_id,request,goal,state,tool,credits,created_at) VALUES (?,?,?,?,?,?,?)", f.team.ID, "r-cost", "x", "dropped", "kiro", 1.5, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	n, _, _ = AskQuestion(f.ctx, f.db, f.env, f.team.ID, "这周额度花了多少", "req-qa-0006", "console", b, now)
	if !strings.Contains(n.Answer, "一共花了 1.5 额度") || !strings.Contains(n.Answer, "管家推荐和回答 1.5") {
		t.Fatalf("cost %q", n.Answer)
	}
	// A question the records do not answer: the model thinks, once at a time.
	q, _, err := AskQuestion(f.ctx, f.db, f.env, f.team.ID, "为什么上次验收退回了？", "req-qa-0007", "phone", b, now)
	if err != nil || q.State != "thinking" || q.Tool != "kiro" || q.Source != "phone" {
		t.Fatalf("%+v %v", q, err)
	}
	if _, _, err := AskQuestion(f.ctx, f.db, f.env, f.team.ID, "那 T-3 呢？", "req-qa-0008", "console", b, now); err == nil {
		t.Fatal("two at once")
	}
	turn, err := PrepareQA(f.ctx, f.db, f.env, q.ID, now)
	if err != nil || turn == nil || !strings.Contains(turn.Prompt, "为什么上次验收退回了") || !strings.Contains(turn.Prompt, "1 件等你") || !strings.Contains(turn.Prompt, "服务端研发") {
		t.Fatalf("%v %v", turn, err)
	}
	if q, err = EndQA(f.ctx, f.db, q.ID, Ended{OK: true, Reply: "因为 **导出** 的图在深色模式下看不清。", Credits: 0.4}, "sid", now); err != nil || q.State != "ready" || q.Credits != 0.4 || !strings.Contains(q.Answer, "深色模式") {
		t.Fatalf("%+v %v", q, err)
	}
	// One that never ends: answered as not answered after the limit.
	q2, _, _ := AskQuestion(f.ctx, f.db, f.env, f.team.ID, "谁最近干得最好？", "req-qa-0009", "console", b, now)
	if err := StaleQAs(f.ctx, f.db, f.team.ID, now.Add(ButlerLimit+2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if q2, _ = NoteByID(f.ctx, f.db, q2.ID); q2.State != "ready" || !strings.Contains(q2.Answer, "没答上来") {
		t.Fatalf("%+v", q2)
	}
	ns, err := Notes(f.ctx, f.db, f.team.ID, now.Add(-time.Hour))
	if err != nil || len(ns) != 8 {
		t.Fatalf("notes %d %v", len(ns), err)
	}
	if _, _, err := ChooseNote(f.ctx, f.db, f.env, q.ID, 0, "req", now); err == nil {
		t.Fatal("chose on a question")
	}
}

func TestRecCard(t *testing.T) {
	if RecOfCard(RecCardID(7)) != 7 || RecOfCard(MemberCardID(7)) != 0 || MemberOfCard(RecCardID(7)) == 7 {
		t.Fatal("card ids")
	}
	p := RecPlan{Flow: NeedFeature, Why: "首页新加一块", Members: []RecMember{{Role: "product", Tool: "codex", Hire: true}, {Role: "dev", Tool: "kiro", Name: "研发"}}, Minutes: 1440, Credits: 30}
	s := RecText("骑牛记", Rec{}, p)
	for _, want := range []string{"**新功能**：首页新加一块", "产品出方案和设计稿", "产品 Codex（招一位）", "研发 Kiro", "约 1 天", "额度约 30", "按小改动做"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q lacks %q", s, want)
		}
	}
	if hs := HireFor(p); len(hs) != 1 || hs[0].Role != "product" || hs[0].Tool != "codex" || hs[0].Prompt == "" {
		t.Fatalf("%+v", hs)
	}
}
