package setup

import (
	"context"
	"encoding/json"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/task"
	"agentrelay/internal/team"
)

type butlerFake struct {
	fakeRunner
	asked, answered []int64
}

func (r *butlerFake) Recommend(id int64) bool { r.asked = append(r.asked, id); return true }

// 管家默认跟着这台 Mac 上最好的模型；问一句交给团队派活那边去想，
// 用户的决定和换的模型都记下来。
func TestTeamButlerAPI(t *testing.T) {
	f, p, project := teamFixture(t)
	do := func(body any) (int, []byte) {
		t.Helper()
		r, b := p.do("POST", teamButlerAPI, body)
		return r.StatusCode, b
	}
	if r, b := p.do("POST", teamAPI, team.Change{Action: "create", Name: "demo 研发", ModuleName: "通用", Project: project, AutoHandoff: true}); r.StatusCode != 200 {
		t.Fatalf("create %d %s", r.StatusCode, b)
	}
	var ts []team.Team
	_, b := p.do("GET", teamAPI, nil)
	json.Unmarshal(b, &ts)
	id := ts[0].ID
	f.svc.db.Exec("INSERT INTO team_member (module_id,name,role,deliverable,prompt,tool,model,per_task,daily) VALUES (?,?,?,?,?,?,?,0,0)", ts[0].Modules[0].ID, "研发", "dev", "实现", "实现", "kiro", "claude-opus-4.5")
	f.svc.db.Exec("INSERT INTO team_member (module_id,name,role,deliverable,prompt,tool,model,per_task,daily) VALUES (?,?,?,?,?,?,?,0,0)", ts[0].Modules[0].ID, "研发2", "custom", "实现", "实现", "kiro", "claude-opus-5.5")

	var v ButlerView
	r, b := p.do("GET", teamButlerAPI+"?team="+strconv.FormatInt(id, 10), nil)
	if r.StatusCode != 200 || json.Unmarshal(b, &v) != nil {
		t.Fatalf("%d %s", r.StatusCode, b)
	}
	if !v.Auto || v.Tool != Kiro || v.Model != "claude-opus-5.5" || v.Label != "Claude Opus 5.5" || v.Short != "Opus" {
		t.Fatalf("best %+v", v)
	}
	// No runner yet: the words pick it at once.
	code, b := do(map[string]any{"op": "ask", "team": id, "goal": "设置页字号跟随系统", "request": "req-api-00001"})
	var rec team.Rec
	if code != 200 || json.Unmarshal(b, &rec) != nil || rec.State != "ready" || !rec.Fallback || rec.Plan.Flow != team.NeedSmall || rec.Model != "claude-opus-5.5" {
		t.Fatalf("no runner %d %s", code, b)
	}
	runner := &butlerFake{}
	f.svc.SetTeamRunner(runner)
	code, b = do(map[string]any{"op": "ask", "team": id, "goal": "首页加一个收益日历", "request": "req-api-00002"})
	if code != 200 || json.Unmarshal(b, &rec) != nil || rec.State != "thinking" || len(runner.asked) != 1 || runner.asked[0] != rec.ID {
		t.Fatalf("ask %d %s %v", code, b, runner.asked)
	}
	if code, _ := do(map[string]any{"op": "ask", "team": id, "goal": "再来一件", "request": "req-api-00003"}); code != 400 {
		t.Fatalf("second while thinking %d", code)
	}
	if code, b = do(map[string]any{"op": "decide", "rec": rec.ID, "state": "manual"}); code != 200 || !strings.Contains(string(b), `"manual"`) {
		t.Fatalf("manual %d %s", code, b)
	}
	if code, _ := do(map[string]any{"op": "decide", "rec": rec.ID, "state": "accepted", "flow": "deploy"}); code != 400 {
		t.Fatalf("bad flow %d", code)
	}
	// 调整: Claude Code, Opus; then back to the best.
	if code, b = do(map[string]any{"op": "set", "team": id, "tool": "claude", "model": "opus"}); code != 200 || json.Unmarshal(b, &v) != nil || v.Auto || v.Tool != "claude" || v.Label != "Claude Opus" {
		t.Fatalf("set %d %s", code, b)
	}
	if code, _ := do(map[string]any{"op": "set", "team": id, "tool": "claude", "model": "opus; rm -rf"}); code != 400 {
		t.Fatalf("bad model %d", code)
	}
	if code, b = do(map[string]any{"op": "set", "team": id}); code != 200 || json.Unmarshal(b, &v) != nil || !v.Auto || len(v.Recs) != 2 || v.Week.Recs != 2 || v.Week.Decided != 1 {
		t.Fatalf("auto %d %s", code, b)
	}
	if code, _ := do(map[string]any{"op": "nope"}); code != 400 {
		t.Fatalf("unknown op %d", code)
	}
	if r, _ := p.do("GET", teamButlerAPI+"?team=0", nil); r.StatusCode != 400 {
		t.Fatalf("no team %d", r.StatusCode)
	}
}

func TestButlerLabelAndNewer(t *testing.T) {
	for _, c := range []struct{ tool, model, full, short string }{
		{"claude", "opus", "Claude Opus", "Opus"},
		{"kiro", "claude-opus-4-5-20251101", "Claude Opus 4.5", "Opus"},
		{"kiro", "claude-sonnet-5.5", "Claude Sonnet 5.5", "Sonnet"},
		{"codex", "", "OpenAI Codex 默认模型", "OpenAI Codex"},
		{"codex", "gpt-6", "gpt-6", "gpt-6"},
	} {
		if full, short := butlerLabel(team.Butler{Tool: c.tool, Model: c.model}); full != c.full || short != c.short {
			t.Errorf("%s %s: %q %q", c.tool, c.model, full, short)
		}
	}
	if !newer("claude-opus-5.5", "claude-opus-4.6") || newer("claude-opus-4.5", "claude-opus-5") || !newer("claude-opus-4.10", "claude-opus-4.9") {
		t.Fatal("newer")
	}
}

func (r *butlerFake) Answer(id int64) bool { r.answered = append(r.answered, id); return true }

// 跟管家说一句：问题就答（记录里能答的不调模型），要做的事就推荐；手机上「团队名：…」
// 也交给管家，「就这么办」招齐人再交活。
func TestButlerSayAndPhone(t *testing.T) {
	f, p, project, _ := verifyFixture(t)
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "init"}} {
		c := exec.Command("/usr/bin/git", a...)
		c.Dir = project
		if out, err := c.CombinedOutput(); err != nil {
			t.Skip("no git: " + string(out))
		}
	}
	p.post(t, teamAPI, team.Change{Action: "create", Name: "骑牛记账本", ModuleName: "通用", Project: project, AutoHandoff: true}, 200)
	var ts []team.Team
	_, b := p.do("GET", teamAPI, nil)
	json.Unmarshal(b, &ts)
	id := ts[0].ID
	runner := &butlerFake{}
	f.svc.SetTeamRunner(runner)
	say := func(op, goal, req string) SayAnswer {
		t.Helper()
		var a SayAnswer
		if err := json.Unmarshal(p.post(t, teamButlerAPI, map[string]any{"op": op, "team": id, "goal": goal, "request": req}, 200), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	if a := say("say", "现在怎么样", "req-say-00001"); a.Kind != "qa" || a.Note.State != "ready" || !strings.Contains(a.Note.Answer, "手上没活") || len(runner.answered) != 0 {
		t.Fatalf("%+v %+v", a, a.Note)
	}
	if a := say("say", "为什么上次退回了？", "req-say-00002"); a.Kind != "qa" || a.Note.State != "thinking" || len(runner.answered) != 1 {
		t.Fatalf("%+v", a)
	}
	team.EndQA(context.Background(), f.svc.db, runner.answered[0], team.Ended{OK: true, Reply: "因为字号不对。"}, "", time.Now())
	if a := say("work", "为什么不加个导出", "req-say-00003"); a.Kind != "rec" || a.Rec.State != "thinking" || len(runner.asked) != 1 {
		t.Fatalf("%+v", a)
	}
	var v ButlerView
	_, b = p.do("GET", teamButlerAPI+"?team="+strconv.FormatInt(id, 10), nil)
	json.Unmarshal(b, &v)
	if len(v.Notes) != 2 || v.Notes[1].Answer != "因为字号不对。" {
		t.Fatalf("notes %+v", v.Notes)
	}
	team.DecideRec(context.Background(), f.svc.db, runner.asked[0], "dropped", "", 0, time.Now())

	// The phone: a team named by part of its name.
	if _, _, ok := f.svc.PhoneSay(context.Background(), "注意：别动生产", "ev-1"); ok {
		t.Fatal("not a team, taken")
	}
	title, text, ok := f.svc.PhoneSay(context.Background(), "骑牛记：设置页的字号改成跟随系统", "ev-2")
	if !ok || title != "管家 · 骑牛记账本" || !strings.Contains(text, "想好了发卡片") || len(runner.asked) != 2 {
		t.Fatalf("%q %q %v", title, text, ok)
	}
	rec, _ := team.RecByID(context.Background(), f.svc.db, runner.asked[1])
	if rec.Source != "phone" || rec.Goal != "设置页的字号改成跟随系统" {
		t.Fatalf("%+v", rec)
	}
	if _, again, _ := f.svc.PhoneSay(context.Background(), "骑牛记：设置页的字号改成跟随系统", "ev-2"); !strings.Contains(again, "想好了") {
		t.Fatalf("redelivery %q", again)
	}
	if _, text, _ := f.svc.PhoneSay(context.Background(), "骑牛记：现在怎么样", "ev-3"); !strings.Contains(text, "手上没活") {
		t.Fatalf("now %q", text)
	}
	if _, text, ok := f.svc.PhoneSay(context.Background(), "团队现在怎么样", "ev-4"); !ok || !strings.Contains(text, "**骑牛记账本**") {
		t.Fatalf("all %q", text)
	}
	// The butler thought: small. 「按一个人干」 on its card hires the dev and hands it over.
	if _, err := team.EndRec(context.Background(), f.svc.db, rec.ID, team.Ended{OK: true, Reply: `{"flow":"small","members":[{"role":"dev","tool":"kiro"},{"role":"qa","tool":"kiro"}]}`}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	_, text = f.svc.PhoneRec(context.Background(), rec.ID, "flow-solo", "ev-5")
	if !strings.Contains(text, "按「一个人干」交给研发") {
		t.Fatalf("accept %q", text)
	}
	rec, _ = team.RecByID(context.Background(), f.svc.db, rec.ID)
	if rec.State != "accepted" || rec.Chosen != team.NeedSolo || rec.Task == 0 {
		t.Fatalf("%+v", rec)
	}
	_, b = p.do("GET", teamAPI, nil)
	json.Unmarshal(b, &ts)
	if ms := ts[0].Modules[0].Members; len(ms) != 1 || ms[0].Role != "dev" || ms[0].Tool != "kiro" {
		t.Fatalf("hired %+v", ms)
	}
	var flow string
	f.svc.db.QueryRow("SELECT need_flow FROM team_task WHERE id=?", rec.Task).Scan(&flow)
	if flow != team.NeedSolo {
		t.Fatalf("flow %q", flow)
	}
	if _, text = f.svc.PhoneRec(context.Background(), rec.ID, "br-ok", "ev-6"); !strings.Contains(text, "已经交给团队了") {
		t.Fatalf("again %q", text)
	}
}

// 安全概览：红线、这 7 天拦下和先问的次数、审计哈希链校验，本机直接查。
func TestSecurityOverview(t *testing.T) {
	f, p, _ := teamFixture(t)
	f.svc.tasks.AppendAudit(context.Background(), task.AuditEvent{Type: "action_judged", Decision: "denied", RuleID: "deny.credential"})
	f.svc.tasks.AppendAudit(context.Background(), task.AuditEvent{Type: "approval_requested", RuleID: "ask.push"})
	f.svc.tasks.AppendAudit(context.Background(), task.AuditEvent{Type: "approval_decided", Decision: "declined"})
	r, b := p.do("GET", securityAPI, nil)
	var v Security
	if r.StatusCode != 200 || json.Unmarshal(b, &v) != nil {
		t.Fatalf("%d %s", r.StatusCode, b)
	}
	if len(v.RedLines) < 5 || v.Denied != 1 || v.Asked != 1 || v.Declined != 1 || !v.Audit.OK || v.Audit.Hashed < 3 {
		t.Fatalf("%+v", v)
	}
	if r, _ := p.do("POST", securityAPI, map[string]any{}); r.StatusCode == 200 {
		t.Fatal("POST taken")
	}
}

// 先认清交出来的是什么（v27 17a）：手机上「就这么办」一件调研整理，招来的调研带上管家挑的
// 模型，这件活记下挑的模型；管家直接答的，点「就这么办」只记下，不建活。
func TestButlerResearchAndAnswer(t *testing.T) {
	f, p, project, _ := verifyFixture(t)
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "init"}} {
		c := exec.Command("/usr/bin/git", a...)
		c.Dir = project
		if out, err := c.CombinedOutput(); err != nil {
			t.Skip("no git: " + string(out))
		}
	}
	p.post(t, teamAPI, team.Change{Action: "create", Name: "慧赢", ModuleName: "通用", Project: project, AutoHandoff: true}, 200)
	var ts []team.Team
	_, b := p.do("GET", teamAPI, nil)
	json.Unmarshal(b, &ts)
	id := ts[0].ID
	runner := &butlerFake{}
	f.svc.SetTeamRunner(runner)
	ctx := context.Background()
	ask := func(goal, req, reply string) team.Rec {
		t.Helper()
		r, err := f.svc.butlerAsk(ctx, butlerPost{Team: id, Goal: goal, Request: req})
		if err != nil {
			t.Fatal(err)
		}
		if r, err = team.EndRec(ctx, f.svc.db, r.ID, team.Ended{OK: true, Reply: reply}, "", time.Now()); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := ask("调研一下别的记账 App 的预算功能", "req-res-00001", `{"flow":"research","members":[{"role":"research","tool":"claude","model":"sonnet","effort":"medium","model_why":"读写文字"}]}`)
	text, err := f.svc.AcceptRec(ctx, r.ID, "", "ev-r1")
	if err != nil || !strings.Contains(text, "按「调研整理」交给调研") {
		t.Fatalf("accept %q %v", text, err)
	}
	r, _ = team.RecByID(ctx, f.svc.db, r.ID)
	_, b = p.do("GET", teamAPI, nil)
	json.Unmarshal(b, &ts)
	if ms := ts[0].Modules[0].Members; len(ms) != 1 || ms[0].Role != "research" || ms[0].Tool != "claude" || ms[0].Model != "sonnet" || ms[0].Effort != "medium" {
		t.Fatalf("hired %+v", ms)
	}
	var flow, models string
	f.svc.db.QueryRow("SELECT need_flow,member_models FROM team_task WHERE id=?", r.Task).Scan(&flow, &models)
	if flow != team.NeedResearch || !strings.Contains(models, `"research":{"model":"sonnet","effort":"medium"}`) {
		t.Fatalf("task %q %q", flow, models)
	}
	a := ask("梳理一下目录都是干嘛的", "req-res-00002", `{"flow":"answer","say":"我直接答","answer":"| 目录 | 是什么 |\n|---|---|\n| a | b |"}`)
	if text, err := f.svc.AcceptRec(ctx, a.ID, "", "ev-r2"); err != nil || !strings.Contains(text, "没有派成员") {
		t.Fatalf("answer %q %v", text, err)
	}
	if a, _ = team.RecByID(ctx, f.svc.db, a.ID); a.State != "accepted" || a.Chosen != team.FlowAnswer || a.Task != 0 {
		t.Fatalf("answer rec %+v", a)
	}
	// 手机 ⑪: an answer's ways on the phone; 按 A 做 hands the sentence to the butler.
	b2 := ask("梳理一下 logs", "req-res-00003", `{"flow":"answer","say":"我直接答","answer":"x","options":[{"title":"A","button":"按 A 做","goal":"把 logs 里骑牛记的挑出来"},{"title":"先不动","button":"就这样"}]}`)
	n, err := team.AnswerAsk(ctx, f.svc.db, b2)
	if err != nil || n == nil {
		t.Fatalf("answer ask %+v %v", n, err)
	}
	asked := len(runner.asked)
	if _, text := f.svc.PhoneNote(ctx, n.ID, 0, "ev-r3"); !strings.Contains(text, "想好了谁来做") || len(runner.asked) != asked+1 {
		t.Fatalf("phone pick %q %d", text, len(runner.asked))
	}
	next, _ := team.RecByID(ctx, f.svc.db, runner.asked[len(runner.asked)-1])
	if next.Goal != "把 logs 里骑牛记的挑出来" || next.Source != "phone" {
		t.Fatalf("next rec %+v", next)
	}
}

// 任务详情页里补一句（v28 18a）：问题交给管家，记在这件活上；要做的事带上这件活推荐，
// 推荐记下从哪件活来；改了代码的一版等你看时，补一句就是反馈，交回研发出下一版。
func TestTaskSay(t *testing.T) {
	f, p, project, _ := verifyFixture(t)
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "init"}} {
		c := exec.Command("/usr/bin/git", a...)
		c.Dir = project
		if out, err := c.CombinedOutput(); err != nil {
			t.Skip("no git: " + string(out))
		}
	}
	p.post(t, teamAPI, team.Change{Action: "create", Name: "慧赢", ModuleName: "通用", Project: project, AutoHandoff: true}, 200)
	ctx := context.Background()
	ts, _ := team.List(ctx, f.svc.db)
	tm := ts[0]
	f.svc.db.Exec("INSERT INTO team_member (module_id,name,role,deliverable,prompt,tool,model,per_task,daily) VALUES (?,?,?,?,?,?,?,0,0)", tm.Modules[0].ID, "研发", "dev", "交付", "提示", "kiro", "")
	ts, _ = team.List(ctx, f.svc.db)
	tm = ts[0]
	runner := &butlerFake{}
	f.svc.SetTeamRunner(runner)
	env, err := f.svc.TeamEnv(ctx, tm.ID)
	if err != nil {
		t.Fatal(err)
	}
	task, _, err := team.CreateNeed(ctx, f.svc.db, env, team.NeedIntake{TeamID: tm.ID, ModuleID: tm.Modules[0].ID, MemberID: tm.Modules[0].Members[0].ID, Flow: team.NeedSolo, Goal: "梳理一下目录", Request: "req-ts-task"})
	if err != nil {
		t.Fatal(err)
	}
	say := func(text, req string) SayAnswer {
		t.Helper()
		var a SayAnswer
		if err := json.Unmarshal(p.post(t, teamButlerAPI, map[string]any{"op": "tsay", "team": tm.ID, "about": task, "goal": text, "request": req}, 200), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	if a := say("为什么不能直接 mv？", "req-ts-00001"); a.Kind != "qa" || a.Note.Task != task || len(runner.answered) != 1 {
		t.Fatalf("question %+v %+v", a, a.Note)
	}
	turn, err := team.PrepareQA(ctx, f.svc.db, env, runner.answered[0], time.Now())
	if err != nil || turn == nil || !strings.Contains(turn.Prompt, team.Code(task)+" 的详情页") || !strings.Contains(turn.Prompt, "梳理一下目录") {
		t.Fatalf("qa prompt %v", err)
	}
	team.EndQA(ctx, f.svc.db, runner.answered[0], team.Ended{OK: true, Reply: "因为是 worktree。"}, "", time.Now())
	a := say("logs 也挪回 agent-relay", "req-ts-00002")
	if a.Kind != "rec" || a.Rec.From != task || !strings.HasPrefix(a.Rec.Goal, "接着 "+team.Code(task)+"（梳理一下目录）：logs") {
		t.Fatalf("work %+v", a.Rec)
	}
	turn2, err := team.PrepareRec(ctx, f.svc.db, a.Rec.ID, time.Now(), nil)
	if err != nil || !strings.Contains(turn2.Prompt, team.Code(task)+" 的详情页") {
		t.Fatalf("rec prompt %v", err)
	}
	var v ButlerView
	_, b := p.do("GET", teamButlerAPI+"?team="+strconv.FormatInt(tm.ID, 10)+"&task="+strconv.FormatInt(task, 10), nil)
	if json.Unmarshal(b, &v) != nil || v.Talk == nil || len(v.Talk.Notes) != 1 || v.Talk.Notes[0].Answer != "因为是 worktree。" || len(v.Talk.Recs) != 1 {
		t.Fatalf("talk %s", b)
	}
	// Another task's page shows none of it.
	_, b = p.do("GET", teamButlerAPI+"?team="+strconv.FormatInt(tm.ID, 10)+"&task=999", nil)
	if json.Unmarshal(b, &v) != nil || v.Talk == nil || len(v.Talk.Notes)+len(v.Talk.Recs) != 0 {
		t.Fatalf("other talk %s", b)
	}
}
