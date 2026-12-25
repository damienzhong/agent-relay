package setup

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/team"
)

// 新建团队 · 选择文件夹：窗口里选的文件夹不在已添加的文件夹里也能读、能建团队，
// 建的时候按「连接」的检查添加成项目；手填的同一个路径仍然不行；关了窗口什么都不变；
// 个人文件夹整个不能当项目。
func TestTeamPickFolder(t *testing.T) {
	f, p, _ := teamFixture(t)
	outside := filepath.Join(f.home, "elsewhere", "demo")
	mustDir(t, filepath.Join(outside, "src"))
	outside, _ = filepath.EvalSymlinks(outside)
	pick := func() map[string]any {
		t.Helper()
		r, b := p.do("POST", teamPickAPI, struct{}{})
		var out map[string]any
		if json.Unmarshal(b, &out) != nil {
			t.Fatalf("pick %d %s", r.StatusCode, b)
		}
		return out
	}
	if out := pick(); out["cancelled"] != true {
		t.Fatalf("closed the panel: %v", out)
	}
	create := team.Change{Action: "create", Name: "demo 研发组", ModuleName: "通用", Project: outside, AddProject: true, AutoHandoff: true}
	// Typed, not picked: refused.
	if _, b := p.do("GET", teamReadAPI+"?project="+url.QueryEscape(outside), nil); !strings.Contains(string(b), "不在已添加的文件夹里") {
		t.Fatalf("read a typed folder outside: %s", b)
	}
	if r, b := p.do("POST", teamAPI, create); r.StatusCode != 400 || !strings.Contains(string(b), "选择文件夹") {
		t.Fatalf("created on a typed folder outside: %s", b)
	}
	f.gui.set(func(g *fakeGUI) { g.folder = f.home })
	if r, b := p.do("POST", teamPickAPI, struct{}{}); r.StatusCode != 400 || !strings.Contains(string(b), "个人文件夹") {
		t.Fatalf("picked the home folder: %s", b)
	}
	f.gui.set(func(g *fakeGUI) { g.folder = outside })
	if out := pick(); out["path"] != outside {
		t.Fatalf("picked %v", out)
	}
	r, b := p.do("GET", teamReadAPI+"?project="+url.QueryEscape(outside), nil)
	var read ProjectRead
	if r.StatusCode != 200 || json.Unmarshal(b, &read) != nil || read.Project != outside {
		t.Fatalf("read the picked folder: %s", b)
	}
	if r, b := p.do("POST", teamAPI, create); r.StatusCode != 200 {
		t.Fatalf("create: %s", b)
	}
	var exec string
	if err := f.db.QueryRow(`SELECT w.executor FROM workspace_root r JOIN workspace w ON w.id=r.workspace_id WHERE r.real_path=? AND r.removed_at IS NULL`, outside).Scan(&exec); err != nil || exec != Kiro {
		t.Fatalf("added for %q: %v", exec, err)
	}
	ts, _ := team.List(t.Context(), f.db)
	if len(ts) != 1 || ts[0].Project != outside || len(ts[0].Modules) != 1 || len(ts[0].Modules[0].Members) != 0 {
		t.Fatalf("teams %+v", ts)
	}
}

// 团队建好时没有成员；接第一件事时按这件事一起招进来（招人），各用新的专属会话；
// 工作台的数从记录里读。
func TestTeamHireAndStats(t *testing.T) {
	f, p, project := teamFixture(t)
	if r, b := p.do("POST", teamAPI, team.Change{Action: "create", Name: "新团队", ModuleName: "通用", Project: project}); r.StatusCode != 200 {
		t.Fatalf("create: %s", b)
	}
	ts, _ := team.List(t.Context(), f.db)
	tm := ts[0]
	member := func(role, name string) team.Member {
		return team.Member{Role: role, Name: name, Deliverable: "交付", Prompt: "负责" + name, Tool: "kiro"}
	}
	hire := team.Change{Action: "hire", TeamID: tm.ID, ModuleID: tm.Modules[0].ID, Revision: tm.Revision,
		Members: []team.Member{member("product", "产品"), member("dev", "研发"), member("qa", "验收")}}
	bad := hire
	bad.Members = []team.Member{{Role: "dev", Name: "研发", Deliverable: "交付", Prompt: "p", Tool: "kiro", Session: "sess_x"}}
	if r, b := p.do("POST", teamAPI, bad); r.StatusCode != 400 {
		t.Fatalf("hired with a bound session: %s", b)
	}
	other := hire
	other.ModuleID = 9999
	if r, b := p.do("POST", teamAPI, other); r.StatusCode != 409 {
		t.Fatalf("hired into another module: %s", b)
	}
	if r, b := p.do("POST", teamAPI, hire); r.StatusCode != 200 {
		t.Fatalf("hire: %s", b)
	}
	ts, _ = team.List(t.Context(), f.db)
	if n := len(ts[0].Modules[0].Members); n != 3 {
		t.Fatalf("members %d", n)
	}
	// The same request again with the old revision: refused, nothing twice.
	if r, _ := p.do("POST", teamAPI, hire); r.StatusCode != 409 {
		t.Fatal("hired twice")
	}
	if ts[0].CreatedAt == 0 {
		t.Fatal("no created_at on a new team")
	}
	// 请走 one and hire one more of the same role with another tool: the
	// same name is free again, the old one's records stay with its id.
	qa := ts[0].Modules[0].Members[2]
	if r, b := p.do("POST", teamAPI, team.Change{Action: "remove", TeamID: tm.ID, ModuleID: tm.Modules[0].ID, Revision: ts[0].Revision, Member: team.Member{ID: qa.ID}}); r.StatusCode != 200 {
		t.Fatalf("remove: %s", b)
	}
	ts, _ = team.List(t.Context(), f.db)
	again := team.Change{Action: "hire", TeamID: tm.ID, ModuleID: tm.Modules[0].ID, Revision: ts[0].Revision, Members: []team.Member{member("qa", "验收")}}
	again.Members[0].Tool = "codex"
	if r, b := p.do("POST", teamAPI, again); r.StatusCode != 200 {
		t.Fatalf("hire again: %s", b)
	}
	ts, _ = team.List(t.Context(), f.db)
	if got := ts[0].Modules[0].Members; len(got) != 3 || got[2].Name != "验收" || got[2].Tool != "codex" || got[2].ID == qa.ID {
		t.Fatalf("after 请走 %+v", got)
	}
	r, b := p.do("GET", teamAPI+"?stats="+jsonID(tm.ID), nil)
	var v team.Stats
	if r.StatusCode != 200 || json.Unmarshal(b, &v) != nil || len(v.Days) != team.StatDays || v.Done != 0 {
		t.Fatalf("stats %s", b)
	}
	if r, _ := p.do("GET", teamAPI+"?stats=x", nil); r.StatusCode != 400 {
		t.Fatal("stats of no team")
	}
}

func jsonID(id int64) string { b, _ := json.Marshal(id); return string(b) }
