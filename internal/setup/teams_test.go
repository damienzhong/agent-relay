package setup

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/idesessions"
	"agentrelay/internal/team"
)

const teamAPI = "/api/console/teams"

func teamFixture(t *testing.T) (*fixture, *page, string) {
	t.Helper()
	f := newFixture(t)
	f.walkToWorkspace()
	f.finishWizard()
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	v := f.settled()
	p := newPage(t, f)
	p.open()
	return f, p, v.Configured.Workspaces[0].Folders[0].Path
}

func syntheticTeamSession(t *testing.T, f *fixture, project, id, status string) string {
	t.Helper()
	dir := filepath.Join(f.home, ".kiro", "sessions", idesessions.HashDir(project), id)
	mustDir(t, dir)
	b, _ := json.Marshal(map[string]any{"title": "导出结果复核", "workspacePaths": []string{project}, "modelId": "claude-haiku-5.5", "status": status})
	if err := os.WriteFile(filepath.Join(dir, "session.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "messages.jsonl")
	if err := os.WriteFile(path, []byte("DO_NOT_RETURN"), 0600); err != nil {
		t.Fatal(err)
	}
	old := f.clock.Now().Add(-time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestTeamsConsole(t *testing.T) {
	f, p, project := teamFixture(t)
	id := "sess_11111111-1111-1111-1111-111111111111"
	dir := syntheticTeamSession(t, f, project, id, "idle")
	syntheticTeamSession(t, f, project, "sess_busy", "in_progress")
	syntheticTeamSession(t, f, project, "sess_unknown", "")
	syntheticTeamSession(t, f, f.root, "sess_other", "idle")
	res, body := p.do("GET", teamAPI+"?sessions="+url.QueryEscape(project), nil)
	var choices []candidate
	if res.StatusCode != 200 || json.Unmarshal(body, &choices) != nil || len(choices) != 3 || strings.Contains(string(body), "DO_NOT_RETURN") {
		t.Fatalf("picker %s", body)
	}
	for _, c := range choices {
		if (c.ID == id) != (c.Block == "") {
			t.Fatalf("status %+v", c)
		}
	}
	res, _ = p.do("GET", teamAPI, nil, withCookie(&http.Cookie{Name: SessionCookie, Value: "expired"}))
	if res.StatusCode != 401 {
		t.Fatal("listed teams without a session")
	}
	create := team.Change{Action: "create", Name: " Demo ", ModuleName: "模块", Project: project}
	res, _ = p.do("POST", teamAPI, create, withCSRF(""))
	if res.StatusCode != 403 {
		t.Fatal("missing CSRF")
	}
	post := func(c any, want int) {
		t.Helper()
		r, b := p.do("POST", teamAPI, c)
		if r.StatusCode != want {
			t.Fatalf("status=%d want=%d body=%s", r.StatusCode, want, b)
		}
	}
	post(map[string]any{"action": "create", "permissions": "full"}, 400)
	other := create
	other.Project = f.root
	post(other, 400)
	post(create, 200)
	list := func() team.Team {
		t.Helper()
		r, b := p.do("GET", teamAPI, nil)
		var ts []team.Team
		if r.StatusCode != 200 || json.Unmarshal(b, &ts) != nil || len(ts) != 1 {
			t.Fatalf("list %s", b)
		}
		return ts[0]
	}
	v := list()
	m := v.Modules[0]
	a := team.Member{Name: "验收", Role: "qa", Deliverable: "报告", Prompt: "独立复核", Tool: "kiro", Session: id, Model: "claude-haiku-5.5", Effort: "high", PerTask: 2, Daily: 10}
	c := team.Change{Action: "save", TeamID: v.ID, ModuleID: m.ID, Revision: v.Revision, Member: a}
	for _, change := range []func(*team.Member){
		func(a *team.Member) { a.Session = "sess_busy" }, func(a *team.Member) { a.Session = "sess_other" }, func(a *team.Member) { a.Session = "sess_missing" },
		func(a *team.Member) { a.Model = "unknown" }, func(a *team.Member) { a.Tool = "codex" }, func(a *team.Member) { a.Role = "admin" }, func(a *team.Member) { a.Effort = "unsafe" },
		func(a *team.Member) { a.Daily = 1 },
	} {
		bad := c
		change(&bad.Member)
		post(bad, 400)
	}
	lease := filepath.Join(f.home, ".kiro", "session-leases", id+".lease")
	mustDir(t, filepath.Dir(lease))
	if err := os.WriteFile(lease, []byte("held"), 0600); err != nil {
		t.Fatal(err)
	}
	post(c, 400)
	if b, err := os.ReadFile(lease); err != nil || string(b) != "held" {
		t.Fatal("lease touched")
	}
	if err := os.Remove(lease); err != nil {
		t.Fatal(err)
	}
	post(c, 200)
	post(c, 409)
	v = list()
	member := v.Modules[0].Members[0]
	if member.ID == 0 || member.Session != id || member.Effort != "high" || v.Name != "Demo" {
		t.Fatalf("roundtrip %+v", v)
	}
	c.Revision = v.Revision
	c.Member.Name = "研发"
	c.Member.Role = "dev"
	post(c, 400)
	changed := c
	changed.Member = member
	changed.Member.Role = "dev"
	post(changed, 400)
	c.Member = team.Member{ID: member.ID, Name: "验收", Role: "qa", Deliverable: "报告", Prompt: "复核", Tool: "codex"}
	post(c, 200)
	if v = list(); v.Modules[0].Members[0].Session != "" {
		t.Fatal("tool changed but kept original session")
	}
	c.Revision = v.Revision
	c.Action = "remove"
	post(c, 200)
	if len(list().Modules[0].Members) != 0 {
		t.Fatal("remove failed")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "messages.jsonl")); err != nil || string(b) != "DO_NOT_RETURN" {
		t.Fatal("modified IDE transcript")
	}
	if f.count("SELECT COUNT(*) FROM task") != 0 || f.count("SELECT COUNT(*) FROM run") != 0 {
		t.Fatal("scheduled a task")
	}
	f.reopen()
	if ts, err := team.List(context.Background(), f.db); err != nil || len(ts) != 1 || ts[0].Name != "Demo" {
		t.Fatalf("after reopen: %v %v", ts, err)
	}
}

// A session a member bound earlier and an ordinary task later uses stays
// blocked as 「已关联普通任务」, and saving the member again is refused.
func TestTeamSessionLinkedToTaskStaysBlocked(t *testing.T) {
	f, p, project := teamFixture(t)
	id := "sess_22222222-2222-2222-2222-222222222222"
	free := "sess_33333333-3333-3333-3333-333333333333"
	syntheticTeamSession(t, f, project, id, "idle")
	syntheticTeamSession(t, f, project, free, "idle")
	post := func(c any, want int) string {
		t.Helper()
		r, b := p.do("POST", teamAPI, c)
		if r.StatusCode != want {
			t.Fatalf("status=%d want=%d body=%s", r.StatusCode, want, b)
		}
		return string(b)
	}
	list := func() team.Team {
		t.Helper()
		r, b := p.do("GET", teamAPI, nil)
		var ts []team.Team
		if r.StatusCode != 200 || json.Unmarshal(b, &ts) != nil || len(ts) != 1 {
			t.Fatalf("list %s", b)
		}
		return ts[0]
	}
	post(team.Change{Action: "create", Name: "合成团队", ModuleName: "模块", Project: project}, 200)
	v := list()
	a := team.Member{Name: "验收", Role: "qa", Deliverable: "报告", Prompt: "独立复核", Tool: "kiro", Session: id}
	post(team.Change{Action: "save", TeamID: v.ID, ModuleID: v.Modules[0].ID, Revision: v.Revision, Member: a}, 200)
	v = list()
	bound := v.Modules[0].Members[0]
	if bound.Session != id {
		t.Fatalf("not bound: %+v", bound)
	}
	var binding, workspace int64
	if err := f.db.QueryRow(`SELECT id FROM binding ORDER BY id LIMIT 1`).Scan(&binding); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(`SELECT w.id FROM workspace w JOIN workspace_root r ON r.workspace_id=w.id
 WHERE w.executor='kiro' AND r.real_path=? AND w.removed_at IS NULL AND r.removed_at IS NULL`, project).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO task (number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source, session_id, last_activity_at, created_at)
 VALUES (9001, 'lark', ?, 1, 'kiro', 1, ?, 'session_import', ?, 0, 0)`, binding, workspace, id); err != nil {
		t.Fatal(err)
	}
	res, body := p.do("GET", teamAPI+"?sessions="+url.QueryEscape(project), nil)
	var choices []candidate
	if res.StatusCode != 200 || json.Unmarshal(body, &choices) != nil || len(choices) != 2 {
		t.Fatalf("picker %s", body)
	}
	for _, c := range choices {
		switch c.ID {
		case id:
			if c.Block != "已关联普通任务" || c.Owner >= 0 {
				t.Fatalf("task-linked session shown as %+v", c)
			}
		case free:
			if c.Block != "" || c.Owner != 0 {
				t.Fatalf("free session shown as %+v", c)
			}
		default:
			t.Fatalf("unexpected %+v", c)
		}
	}
	if b := post(team.Change{Action: "save", TeamID: v.ID, ModuleID: v.Modules[0].ID, Revision: v.Revision, Member: bound}, 400); !strings.Contains(b, "已关联普通任务") {
		t.Fatalf("save body %s", b)
	}
	if after := list(); after.Revision != v.Revision {
		t.Fatalf("refused save changed revision %d -> %d", v.Revision, after.Revision)
	}
}

func TestSystemHandoff(t *testing.T) {
	for _, path := range []string{"/", "/etc", "/private/etc", "/private/etc/ssh", "/usr", "/usr/local", "/System", "/SYSTEM/Library", "/Library", "/Library/Preferences", "/bin", "/sbin", "/Applications", "/private/var/db"} {
		if !systemHandoff(path) {
			t.Errorf("accepted system path %s", path)
		}
	}
	for _, path := range []string{"/usr-project", "/LibraryDocs", "/Users/you/workspace/.kiro-out/v6-handoff", "/private/tmp/example"} {
		if systemHandoff(path) {
			t.Errorf("rejected %s", path)
		}
	}
}

func TestTeamHandoffCreateEdit(t *testing.T) {
	f := newFixture(t)
	f.walkToWorkspace()
	project := filepath.Join(f.root, "work")
	ctx := context.Background()
	link := func(name, target string) string {
		t.Helper()
		p := filepath.Join(f.home, name)
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	blocked := []string{"/etc", "/usr", "/System", "/Library", "/private/etc", link("etc-alias", "/etc"), project, link("project-alias", project), f.home, "~/", "relative", filepath.Join(project, "notes.txt"), filepath.Join(f.home, "missing")}
	c := team.Change{Action: "create", Project: project, Name: "Demo", ModuleName: "First"}
	reject := func(c team.Change) {
		t.Helper()
		for _, path := range blocked {
			c.Handoff = path
			if _, err := f.svc.changeTeam(ctx, c); err == nil {
				t.Fatalf("%s accepted %s", c.Action, path)
			}
		}
	}
	reject(c)
	dir := filepath.Join(f.home, "handoff")
	mustDir(t, dir)
	link("exchange", dir)
	c.Handoff = " ~/exchange "
	id, err := f.svc.changeTeam(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	edit := team.Change{Action: "edit", TeamID: id, Revision: 1, Name: "Demo", Project: dir}
	reject(edit) // The client cannot substitute a different project on edit.
	check := func(want string, rev int64) {
		t.Helper()
		ts, err := team.List(ctx, f.db)
		if err != nil || len(ts) != 1 || ts[0].Handoff != want || ts[0].Revision != rev {
			t.Fatalf("teams=%+v err=%v", ts, err)
		}
	}
	check(dir, 1)
	edit.Handoff = filepath.Join(project, "handoff")
	mustDir(t, edit.Handoff)
	if _, err := f.svc.changeTeam(ctx, edit); err != nil {
		t.Fatal(err)
	}
	check(edit.Handoff, 2)
	edit.Revision = 2
	edit.Handoff = " "
	if _, err := f.svc.changeTeam(ctx, edit); err != nil {
		t.Fatal(err)
	}
	check("", 3)
}
