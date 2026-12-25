package setup

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"agentrelay/internal/team"
)

type butlerFake struct {
	fakeRunner
	asked []int64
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
