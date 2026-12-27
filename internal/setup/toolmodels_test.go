package setup

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/team"
)

// Claude Code and Codex members: the page's list comes from the CLI, is
// kept for a while, and a member's model and effort are saved each by
// itself. An effort the model does not take is refused.
func TestToolModels(t *testing.T) {
	f, p, project := teamFixture(t)
	asked := map[string]int{}
	var fail error
	f.svc.cfg.ListModels = func(_ context.Context, tool string) ([]executor.Model, error) {
		asked[tool]++
		return []executor.Model{
			{ID: "", Name: "Opus 5.6", Default: true, Efforts: []executor.Effort{{ID: "low"}, {ID: "max"}}},
			{ID: "opus", Name: "Opus 5.6", Efforts: []executor.Effort{{ID: "low"}, {ID: "max"}}},
			{ID: "claude-haiku-4-5", Name: "Haiku 4.5"},
		}, fail
	}
	get := func(q string, code int) (v ToolModels) {
		t.Helper()
		r, b := p.do("GET", toolModelsAPI+q, nil)
		if r.StatusCode != code {
			t.Fatalf("%s: %d %s", q, r.StatusCode, b)
		}
		_ = json.Unmarshal(b, &v)
		return v
	}
	get("?tool=kiro", 400)
	get("", 400)
	if v := get("?tool=claude", 200); len(v.Models) != 0 || !strings.Contains(v.Error, "还没有连接 Claude Code") || asked["claude"] != 0 {
		t.Fatalf("not connected: %+v", v)
	}
	if _, err := f.db.Exec(`INSERT INTO executor_profile (executor, cli_path, cli_version, home_dir, login_state, updated_at) VALUES ('claude', '/c', '2.1.358', '', 'passed', 1)`); err != nil {
		t.Fatal(err)
	}
	fail = errors.New("offline")
	if v := get("?tool=claude", 200); len(v.Models) != 0 || !strings.Contains(v.Error, "再试一次") || strings.Contains(v.Error, "offline") {
		t.Fatalf("failed: %+v", v)
	}
	fail = nil
	get("?tool=claude", 200)
	if v := get("?tool=claude", 200); len(v.Models) != 3 || v.Error != "" || asked["claude"] != 2 {
		t.Fatalf("list %+v asked %d times", v, asked["claude"])
	}
	get("?tool=claude&refresh=1", 200)
	f.clock.Advance(toolModelsTTL)
	get("?tool=claude", 200)
	if asked["claude"] != 4 {
		t.Fatalf("asked %d times: refresh and an old list ask again", asked["claude"])
	}

	post := func(c any, want int, say string) {
		t.Helper()
		r, b := p.do("POST", teamAPI, c)
		if r.StatusCode != want || !strings.Contains(string(b), say) {
			t.Fatalf("status %d want %d: %s", r.StatusCode, want, b)
		}
	}
	post(team.Change{Action: "create", Name: "Demo", ModuleName: "模块", Project: project}, 200, "")
	read := func() team.Team {
		t.Helper()
		ts, err := team.List(context.Background(), f.db)
		if err != nil || len(ts) != 1 {
			t.Fatalf("%v %v", ts, err)
		}
		return ts[0]
	}
	var id int64
	save := func(tool, model, effort string, want int, say string) {
		t.Helper()
		v := read()
		post(team.Change{Action: "save", TeamID: v.ID, ModuleID: v.Modules[0].ID, Revision: v.Revision,
			Member: team.Member{ID: id, Name: "研发", Role: "dev", Deliverable: "实现", Prompt: "做", Tool: tool, Model: model, Effort: effort}}, want, say)
		if want != 200 {
			return
		}
		m := read().Modules[0].Members[0]
		if id = m.ID; m.Tool != tool || m.Model != model || m.Effort != effort {
			t.Fatalf("saved %+v", m)
		}
	}
	save("claude", "opus", "max", 200, "")
	save("claude", "", "low", 200, "")               // the effort alone
	save("claude", "claude-new-9", "xhigh", 200, "") // typed by hand: the CLI decides
	save("claude", "opus", "ultra", 400, "没有「ultra」这一档")
	save("claude", "", "ultra", 400, "没有「ultra」这一档")
	save("claude", "claude-haiku-4-5", "low", 400, "不能调思考强度")
	save("claude", "claude-haiku-4-5", "", 200, "")
	save("claude", "opus", "--help", 400, "请重新选择思考强度")
	save("claude", "--help", "", 400, "模型 ID 格式有误")
	save("codex", "gpt-6.3-astra", "ultra", 200, "") // no list yet: nothing to check against
	save("codex", "", "", 200, "")
	save("kiro", "", "high", 400, "Kiro 要先指定模型")
}
