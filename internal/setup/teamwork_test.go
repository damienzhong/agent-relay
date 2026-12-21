package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agentrelay/internal/team"
)

const synthWorkCommit = "67ffcd5c0ffee0000000000000000000000000bb"

// TestTeamWorkConsole walks 新建协作任务 → 接收已有送验单 through the
// console API with synthetic data: preview, confirm, duplicate, detail,
// copy, manual start and report. Nothing creates an ordinary task, runs a
// CLI for it, or writes outside the handoff folder.
func TestTeamWorkConsole(t *testing.T) {
	f, p, project := teamFixture(t)
	handoff := filepath.Join(f.root, ".kiro-out", "demo-handoff")
	mustDir(t, filepath.Join(handoff, "v6"))
	note := fmt.Sprintf("# 账本 06 · 查询与筛选\n\n- PR：#1329\n- Head SHA：%s\n- 验收依据：已批准的设计稿 v3\n- 轮次：第 2 轮\n\n## 交付物\n\n- 服务端筛选接口\n- 自测报告\n", synthWorkCommit)
	if err := os.WriteFile(filepath.Join(handoff, "v6", "handoff.md"), []byte(note), 0o600); err != nil {
		t.Fatal(err)
	}
	post := func(path string, body any, want int) map[string]any {
		t.Helper()
		r, b := p.do("POST", path, body)
		if r.StatusCode != want {
			t.Fatalf("%s status=%d want=%d body=%s", path, r.StatusCode, want, b)
		}
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	}
	post(teamAPI, team.Change{Action: "create", Name: "合成团队", ModuleName: "账本 06", Project: project, Handoff: handoff}, 200)
	r, b := p.do("GET", teamAPI, nil)
	var ts []team.Team
	if r.StatusCode != 200 || json.Unmarshal(b, &ts) != nil || len(ts) != 1 || ts[0].Handoff != handoff || ts[0].HandoffProblem != "" {
		t.Fatalf("teams %s", b)
	}
	tm, mod := ts[0], ts[0].Modules[0]
	qa := team.Member{Name: "独立验收", Role: "qa", Deliverable: "验收报告", Prompt: "独立复核", Tool: "kiro"}
	post(teamAPI, team.Change{Action: "save", TeamID: tm.ID, ModuleID: mod.ID, Revision: tm.Revision, Member: qa}, 200)
	_, b = p.do("GET", teamAPI, nil)
	_ = json.Unmarshal(b, &ts)
	qa = ts[0].Modules[0].Members[0]

	// Preview: only the chosen file, nothing written.
	if _, b := p.do("POST", teamWorkAPI, map[string]any{"op": "preview", "team": tm.ID, "module": mod.ID, "file": "v6/handoff.md"}, withCSRF("")); !strings.Contains(string(b), "csrf") {
		t.Fatalf("preview without CSRF: %s", b)
	}
	for _, bad := range []string{"../outside.md", "/etc/hosts", "v6"} {
		post(teamWorkAPI, map[string]any{"op": "preview", "team": tm.ID, "module": mod.ID, "file": bad}, 400)
	}
	r, b = p.do("POST", teamWorkAPI, map[string]any{"op": "preview", "team": tm.ID, "module": mod.ID, "file": "v6/handoff.md"})
	var pv workPreview
	if r.StatusCode != 200 || json.Unmarshal(b, &pv) != nil {
		t.Fatalf("preview %s", b)
	}
	if pv.File != "v6/handoff.md" || pv.Note.Version != synthWorkCommit || pv.Note.Round != 2 || len(pv.Members) != 1 || pv.Duplicate != nil || len(pv.Note.Missing) != 0 {
		t.Fatalf("preview %+v", pv)
	}
	if _, err := os.Stat(filepath.Join(handoff, "agentrelay")); !os.IsNotExist(err) {
		t.Fatal("preview wrote files")
	}
	in := team.Intake{MemberID: qa.ID, File: pv.File, SHA: pv.SHA, Title: pv.Note.Title, Source: pv.Note.Source, Version: pv.Note.Version,
		Basis: pv.Note.Basis, Round: pv.Note.Round, Deliverables: pv.Note.Deliverables, Request: "page-create-0001"}
	out := post(teamWorkAPI, map[string]any{"op": "create", "team": tm.ID, "module": mod.ID, "intake": in}, 200)
	id := int64(out["id"].(float64))
	if out["existing"] != false {
		t.Fatalf("create %v", out)
	}
	in.Request = "page-create-0002"
	if again := post(teamWorkAPI, map[string]any{"op": "create", "team": tm.ID, "module": mod.ID, "intake": in}, 200); again["existing"] != true || int64(again["id"].(float64)) != id {
		t.Fatalf("duplicate %v", again)
	}
	r, b = p.do("POST", teamWorkAPI, map[string]any{"op": "preview", "team": tm.ID, "module": mod.ID, "file": "v6/handoff.md"})
	_ = json.Unmarshal(b, &pv)
	if pv.Duplicate == nil || pv.Duplicate.ID != id {
		t.Fatalf("preview missed the duplicate: %s", b)
	}
	detail := func() team.Work {
		t.Helper()
		r, b := p.do("GET", fmt.Sprintf("%s?team=%d&task=%d", teamWorkAPI, tm.ID, id), nil)
		var w team.Work
		if r.StatusCode != 200 || json.Unmarshal(b, &w) != nil {
			t.Fatalf("detail %s", b)
		}
		return w
	}
	w := detail()
	if w.State != "ready" || w.Instruction == "" || !strings.HasPrefix(w.Package, handoff) || len(w.Events) < 2 {
		t.Fatalf("detail %+v", w)
	}
	act := func(kind string, want int, mod ...func(*team.Action)) {
		t.Helper()
		w := detail()
		a := team.Action{Task: id, Revision: w.Revision, Kind: kind, Request: "page-" + kind + "-" + fmt.Sprint(w.Revision) + "-x"}
		for _, m := range mod {
			m(&a)
		}
		post(teamWorkAPI, map[string]any{"op": "act", "team": tm.ID, "action": a}, want)
	}
	act("copy", 200)
	act("start", 200)
	w = detail()
	report := fmt.Sprintf("任务：%s\n步骤：S-%d\n尝试：A-%d\n验收人：%s\n送验版本：%s\n结论：通过\n", w.Code, w.Step.ID, w.Step.Attempt.ID, qa.Name, synthWorkCommit)
	act("report", 400, func(a *team.Action) { a.Text = strings.Replace(report, "独立验收", "研发", 1) })
	act("report", 200, func(a *team.Action) { a.Text = report })
	if w = detail(); w.State != "pending" || !strings.Contains(w.Reason, "通过") {
		t.Fatalf("after report %+v", w)
	}
	r, b = p.do("GET", fmt.Sprintf("%s?team=%d", teamWorkAPI, tm.ID), nil)
	var list []team.Work
	if r.StatusCode != 200 || json.Unmarshal(b, &list) != nil || len(list) != 1 || list[0].Code != w.Code {
		t.Fatalf("list %s", b)
	}
	// The reviewer cannot be removed before the task ends.
	_, b = p.do("GET", teamAPI, nil)
	_ = json.Unmarshal(b, &ts)
	post(teamAPI, team.Change{Action: "remove", TeamID: tm.ID, ModuleID: mod.ID, Revision: ts[0].Revision, Member: team.Member{ID: qa.ID}}, 400)
	if f.count("SELECT COUNT(*) FROM task") != 0 || f.count("SELECT COUNT(*) FROM run") != 0 {
		t.Fatal("scheduled an ordinary task")
	}

	// A handoff folder saved before the stricter rule stays saved; reading
	// and writing stop until the owner chooses again.
	inside := filepath.Join(project, "handoff")
	mustDir(t, inside)
	if _, err := f.db.Exec("UPDATE ai_team SET handoff=? WHERE id=?", inside, tm.ID); err != nil {
		t.Fatal(err)
	}
	_, b = p.do("GET", teamAPI, nil)
	_ = json.Unmarshal(b, &ts)
	if ts[0].Handoff != inside || ts[0].HandoffProblem == "" {
		t.Fatalf("old folder %+v", ts[0])
	}
	if out := post(teamWorkAPI, map[string]any{"op": "preview", "team": tm.ID, "module": mod.ID, "file": "x.md"}, 400); !strings.Contains(fmt.Sprint(out["error"]), "团队设置") {
		t.Fatalf("old folder preview %v", out)
	}
	if w = detail(); w.Package != "" || w.Instruction != "" {
		t.Fatal("detail pointed into a folder that no longer qualifies")
	}
}

// F1, F9: a draft (no files yet) opens with empty lists the page can map;
// a path with a NUL is a 400 the owner can act on.
func TestTeamWorkDraftDetailAndBadPath(t *testing.T) {
	f, p, project := teamFixture(t)
	handoff := filepath.Join(f.root, ".kiro-out", "demo-handoff")
	mustDir(t, handoff)
	note := fmt.Sprintf("# 草稿\n\n- PR：#7\n- Head SHA：%s\n- 验收依据：设计稿 v1\n- 轮次：第 1 轮\n\n## 交付物\n\n- 接口\n", synthWorkCommit)
	if err := os.WriteFile(filepath.Join(handoff, "draft.md"), []byte(note), 0o600); err != nil {
		t.Fatal(err)
	}
	post := func(body any, want int) []byte {
		t.Helper()
		r, b := p.do("POST", teamWorkAPI, body)
		if r.StatusCode != want {
			t.Fatalf("status=%d want=%d body=%s", r.StatusCode, want, b)
		}
		return b
	}
	if r, b := p.do("POST", teamAPI, team.Change{Action: "create", Name: "草稿团队", ModuleName: "模块", Project: project, Handoff: handoff}); r.StatusCode != 200 {
		t.Fatalf("%s", b)
	}
	ts, _ := team.List(t.Context(), f.db)
	tm := ts[0]
	qa := team.Member{Name: "独立验收", Role: "qa", Deliverable: "报告", Prompt: "复核", Tool: "kiro"}
	if r, b := p.do("POST", teamAPI, team.Change{Action: "save", TeamID: tm.ID, ModuleID: tm.Modules[0].ID, Revision: tm.Revision, Member: qa}); r.StatusCode != 200 {
		t.Fatalf("%s", b)
	}
	ts, _ = team.List(t.Context(), f.db)
	qa = ts[0].Modules[0].Members[0]
	post(map[string]any{"op": "preview", "team": tm.ID, "module": tm.Modules[0].ID, "file": "dra\x00ft.md"}, 400)
	var pv workPreview
	_ = json.Unmarshal(post(map[string]any{"op": "preview", "team": tm.ID, "module": tm.Modules[0].ID, "file": "draft.md"}, 200), &pv)
	in := team.Intake{MemberID: qa.ID, File: pv.File, SHA: pv.SHA, Title: pv.Note.Title, Source: pv.Note.Source, Version: pv.Note.Version,
		Basis: pv.Note.Basis, Round: pv.Note.Round, Deliverables: pv.Note.Deliverables, Draft: true, Request: "page-draft-0001"}
	var out struct{ ID int64 }
	_ = json.Unmarshal(post(map[string]any{"op": "create", "team": tm.ID, "module": tm.Modules[0].ID, "intake": in}, 200), &out)
	r, b := p.do("GET", fmt.Sprintf("%s?team=%d&task=%d", teamWorkAPI, tm.ID, out.ID), nil)
	var raw map[string]json.RawMessage
	if r.StatusCode != 200 || json.Unmarshal(b, &raw) != nil {
		t.Fatalf("detail %s", b)
	}
	if string(raw["artifacts"]) != "[]" || !strings.HasPrefix(string(raw["events"]), "[{") || string(raw["state"]) != `"draft"` {
		t.Fatalf("draft detail lists: artifacts=%s events=%.40s state=%s", raw["artifacts"], raw["events"], raw["state"])
	}
}

// fakeRunner records what the console told the team runner.
type fakeRunner struct {
	mu     sync.Mutex
	wakes  int
	stops  []int64
	runsIt bool
}

func (r *fakeRunner) Wake() { r.mu.Lock(); r.wakes++; r.mu.Unlock() }
func (r *fakeRunner) Stop(id int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stops = append(r.stops, id)
	return r.runsIt
}
func (r *fakeRunner) Running(int64) bool { return false }

// The console wakes the team runner after a task became ready and after
// the owner's 再试一次; 停止 goes to the runner, and a dispatch no process
// here runs becomes 待核对 instead of 执行中 forever.
func TestTeamWorkWakesRunner(t *testing.T) {
	f, p, project := teamFixture(t)
	runner := &fakeRunner{}
	f.svc.SetTeamRunner(runner)
	handoff := filepath.Join(f.root, ".kiro-out", "demo-handoff")
	mustDir(t, filepath.Join(handoff, "v6"))
	note := fmt.Sprintf("# 账本 06\n\n- PR：#1329\n- Head SHA：%s\n- 验收依据：设计稿 v3\n- 轮次：第 1 轮\n\n## 交付物\n\n- 接口\n", synthWorkCommit)
	os.WriteFile(filepath.Join(handoff, "v6", "handoff.md"), []byte(note), 0o600)
	do := func(path string, body any) []byte {
		t.Helper()
		r, b := p.do("POST", path, body)
		if r.StatusCode != 200 {
			t.Fatalf("%s %d %s", path, r.StatusCode, b)
		}
		return b
	}
	do(teamAPI, team.Change{Action: "create", Name: "demo-app 研发", ModuleName: "账本 06", Project: project, Handoff: handoff})
	var ts []team.Team
	_, b := p.do("GET", teamAPI, nil)
	json.Unmarshal(b, &ts)
	do(teamAPI, team.Change{Action: "save", TeamID: ts[0].ID, ModuleID: ts[0].Modules[0].ID, Revision: ts[0].Revision,
		Member: team.Member{Name: "独立验收", Role: "qa", Deliverable: "验收报告", Prompt: "独立复核", Tool: "kiro"}})
	_, b = p.do("GET", teamAPI, nil)
	json.Unmarshal(b, &ts)
	tm, mod := ts[0], ts[0].Modules[0]
	var pv workPreview
	json.Unmarshal(do(teamWorkAPI, map[string]any{"op": "preview", "team": tm.ID, "module": mod.ID, "file": "v6/handoff.md"}), &pv)
	in := team.Intake{MemberID: mod.Members[0].ID, File: pv.File, SHA: pv.SHA, Title: "账本 06", Source: pv.Note.Source, Version: pv.Note.Version,
		Basis: pv.Note.Basis, Round: 1, Deliverables: pv.Note.Deliverables, Request: "wake-create-0001"}
	var created map[string]any
	json.Unmarshal(do(teamWorkAPI, map[string]any{"op": "create", "team": tm.ID, "module": mod.ID, "intake": in}), &created)
	id := int64(created["id"].(float64))
	if runner.wakes != 1 {
		t.Fatalf("wakes after create %d", runner.wakes)
	}
	// Running according to the database, but not in this process.
	env, err := f.svc.TeamEnv(context.Background(), tm.ID)
	if err != nil {
		t.Fatal(err)
	}
	job, problem, err := team.Prepare(context.Background(), f.db, env, id, 0)
	if err != nil || problem != "" {
		t.Fatal(err, problem)
	}
	if _, busy, err := team.Claim(context.Background(), f.db, env, job, team.Plan{Tool: "kiro", WriteDir: project}); err != nil || busy != "" {
		t.Fatal(err, busy)
	}
	w, _ := team.GetWork(context.Background(), f.db, tm.ID, id, "")
	do(teamWorkAPI, map[string]any{"op": "act", "team": tm.ID, "action": team.Action{Task: id, Revision: w.Revision, Kind: "stop", Request: "wake-stop-0001"}})
	if len(runner.stops) != 1 || runner.stops[0] != id {
		t.Fatalf("stops %v", runner.stops)
	}
	if w, _ = team.GetWork(context.Background(), f.db, tm.ID, id, ""); w.State != "unclear" || w.Run.State != "unclear" {
		t.Fatalf("lost dispatch: %s %+v", w.State, w.Run)
	}
	do(teamWorkAPI, map[string]any{"op": "act", "team": tm.ID, "action": team.Action{Task: id, Revision: w.Revision, Kind: "retry", Request: "wake-retry-0001"}})
	if runner.wakes != 2 {
		t.Fatalf("wakes after retry %d", runner.wakes)
	}
	if f.count("SELECT COUNT(*) FROM task") != 0 {
		t.Fatal("an ordinary task was made")
	}
}
