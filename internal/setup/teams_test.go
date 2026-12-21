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
	inside := filepath.Join(project, "handoff")
	mustDir(t, inside, filepath.Join(f.home, ".ssh", "handoff"), filepath.Join(f.home, "Library", "handoff"), filepath.Join(f.data, "handoff"))
	// P2: a handoff folder lives outside the project, its parents, the
	// home's credential and app data trees, and AgentRelay's data folder.
	blocked := []string{"/etc", "/usr", "/System", "/Library", "/private/etc", link("etc-alias", "/etc"), project, link("project-alias", project), f.home, "~/", "relative",
		filepath.Join(project, "notes.txt"), filepath.Join(f.home, "missing"), inside, link("inside-alias", inside), f.root, "~/.ssh/handoff", "~/Library/handoff",
		filepath.Join(f.data, "handoff"), f.data}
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
	edit.Handoff = filepath.Join(f.root, ".kiro-out", "handoff") // beside the project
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

// The owner's IDE window is a folder holding several projects: a session
// opened there (one workspace path, a folder that contains the project)
// can be bound to a member of either project, once; a session opened on
// the home folder, or on two folders, never.
func TestTeamParentFolderSessions(t *testing.T) {
	f, p, _ := teamFixture(t)
	root := filepath.Join(f.home, "workspace")
	projA, projB := filepath.Join(root, "projA"), filepath.Join(root, "projB")
	mustDir(t, projA)
	mustDir(t, projB)
	var err error
	if root, err = filepath.EvalSymlinks(root); err != nil {
		t.Fatal(err)
	}
	projA, projB = filepath.Join(root, "projA"), filepath.Join(root, "projB")
	f.addWorkspace(Kiro, "projA", projA, KindPlain)
	f.addWorkspace(Kiro, "projB", projB, KindPlain)
	home, _ := filepath.EvalSymlinks(f.home)
	parent := "sess_44444444-4444-4444-4444-444444444444"
	inHome := "sess_55555555-5555-5555-5555-555555555555"
	multi := "sess_66666666-6666-6666-6666-666666666666"
	dir := syntheticTeamSession(t, f, root, parent, "idle")
	syntheticTeamSession(t, f, home, inHome, "idle")
	md := syntheticTeamSession(t, f, root, multi, "idle")
	b, _ := json.Marshal(map[string]any{"title": "两个文件夹", "workspacePaths": []string{root, projA}, "status": "idle"})
	os.WriteFile(filepath.Join(md, "session.json"), b, 0o600)
	picker := func(project string) []candidate {
		t.Helper()
		res, body := p.do("GET", teamAPI+"?sessions="+url.QueryEscape(project), nil)
		var cs []candidate
		if res.StatusCode != 200 || json.Unmarshal(body, &cs) != nil || strings.Contains(string(body), "DO_NOT_RETURN") {
			t.Fatalf("picker %d %s", res.StatusCode, body)
		}
		return cs
	}
	cs := picker(projA)
	if len(cs) != 1 || cs[0].ID != parent || cs[0].Parent != "workspace" || cs[0].Block != "" {
		t.Fatalf("projA picker %+v", cs)
	}
	post := func(c any, want int) string {
		t.Helper()
		r, b := p.do("POST", teamAPI, c)
		if r.StatusCode != want {
			t.Fatalf("status=%d want=%d body=%s", r.StatusCode, want, b)
		}
		return string(b)
	}
	teams := func() []team.Team {
		_, b := p.do("GET", teamAPI, nil)
		var ts []team.Team
		json.Unmarshal(b, &ts)
		return ts
	}
	post(team.Change{Action: "create", Name: "A 团队", ModuleName: "模块", Project: projA}, 200)
	post(team.Change{Action: "create", Name: "B 团队", ModuleName: "模块", Project: projB}, 200)
	ts := teams()
	a, bt := ts[0], ts[1]
	qa := func(session string) team.Member {
		return team.Member{Name: "验收", Role: "qa", Deliverable: "报告", Prompt: "独立复核", Tool: "kiro", Session: session}
	}
	// The home folder's session and the two-folder one: never.
	for _, s := range []string{inHome, multi} {
		post(team.Change{Action: "save", TeamID: a.ID, ModuleID: a.Modules[0].ID, Revision: a.Revision, Member: qa(s)}, 400)
	}
	post(team.Change{Action: "save", TeamID: a.ID, ModuleID: a.Modules[0].ID, Revision: a.Revision, Member: qa(parent)}, 200)
	if got := teams()[0].Modules[0].Members[0].Session; got != parent {
		t.Fatalf("bound %q", got)
	}
	// B sees it, already bound, and cannot bind it.
	cs = picker(projB)
	if len(cs) != 1 || cs[0].ID != parent || cs[0].Owner == 0 {
		t.Fatalf("projB picker %+v", cs)
	}
	if body := post(team.Change{Action: "save", TeamID: bt.ID, ModuleID: bt.Modules[0].ID, Revision: bt.Revision, Member: qa(parent)}, 400); !strings.Contains(body, "已被其他成员绑定") {
		t.Fatalf("B bound it: %s", body)
	}
	// The runner continues it in the folder it was opened on.
	if folder, ok := f.svc.KiroSession(projA, parent); !ok || folder != root {
		t.Fatalf("runner folder %q %v", folder, ok)
	}
	if _, ok := f.svc.KiroSession(projA, inHome); ok {
		t.Fatal("home session found for the runner")
	}
	// The handoff folder may sit in the parent folder, outside the project.
	out := filepath.Join(root, ".kiro-out")
	mustDir(t, out)
	post(team.Change{Action: "edit", TeamID: a.ID, Revision: teams()[0].Revision, Name: "A 团队", Handoff: out}, 200)
	if body := post(team.Change{Action: "edit", TeamID: a.ID, Revision: teams()[0].Revision, Name: "A 团队", Handoff: root}, 400); !strings.Contains(body, "项目之外") {
		t.Fatalf("a handoff folder containing the project: %s", body)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "messages.jsonl")); err != nil || string(b) != "DO_NOT_RETURN" {
		t.Fatal("the transcript was touched")
	}
	if _, err := os.Stat(filepath.Join(f.home, ".kiro", "session-leases", parent+".lease")); !os.IsNotExist(err) {
		t.Fatal("a lease was written")
	}
}

// A session the Kiro IDE holds but that is idle: listed with ide, it may be
// bound and the lease is left as it is; another program's lease still
// blocks it.
func TestTeamSessionHeldByTheIDE(t *testing.T) {
	f, p, project := teamFixture(t)
	held := "sess_77777777-7777-4777-8777-777777777777"
	other := "sess_88888888-8888-4888-8888-888888888888"
	syntheticTeamSession(t, f, project, held, "idle")
	syntheticTeamSession(t, f, project, other, "idle")
	leases := filepath.Join(f.home, ".kiro", "session-leases")
	mustDir(t, leases)
	ide := `{"v":1,"pid":4242,"clientName":"kiro-ide","acquiredAt":"2026-12-21T09:00:00.000Z"}`
	os.WriteFile(filepath.Join(leases, held+".lease"), []byte(ide), 0o600)
	os.WriteFile(filepath.Join(leases, other+".lease"), []byte(`{"v":1,"pid":4243,"clientName":"kiro-cli"}`), 0o600)
	_, body := p.do("GET", teamAPI+"?sessions="+url.QueryEscape(project), nil)
	var cs []candidate
	if json.Unmarshal(body, &cs) != nil || len(cs) != 2 {
		t.Fatalf("picker %s", body)
	}
	for _, c := range cs {
		switch c.ID {
		case held:
			if c.Block != "" || !c.IDE {
				t.Fatalf("held by the IDE: %+v", c)
			}
		case other:
			if c.Block == "" || c.IDE {
				t.Fatalf("held by another program: %+v", c)
			}
		}
	}
	post := func(c any, want int) {
		t.Helper()
		if r, b := p.do("POST", teamAPI, c); r.StatusCode != want {
			t.Fatalf("status=%d want=%d body=%s", r.StatusCode, want, b)
		}
	}
	post(team.Change{Action: "create", Name: "Demo", ModuleName: "模块", Project: project}, 200)
	_, b := p.do("GET", teamAPI, nil)
	var ts []team.Team
	json.Unmarshal(b, &ts)
	qa := func(s string) team.Member {
		return team.Member{Name: "验收", Role: "qa", Deliverable: "报告", Prompt: "独立复核", Tool: "kiro", Session: s}
	}
	post(team.Change{Action: "save", TeamID: ts[0].ID, ModuleID: ts[0].Modules[0].ID, Revision: ts[0].Revision, Member: qa(other)}, 400)
	post(team.Change{Action: "save", TeamID: ts[0].ID, ModuleID: ts[0].Modules[0].ID, Revision: ts[0].Revision, Member: qa(held)}, 200)
	if got, err := os.ReadFile(filepath.Join(leases, held+".lease")); err != nil || string(got) != ide {
		t.Fatal("the IDE's lease was touched")
	}
}

// A new team's project may be a folder inside an added folder: with
// add_project the creation adds it as a project first (the same checks as
// 「连接」), for the AI helper whose workspace holds the parent. A folder
// outside the added ones, or inside a .git, is refused and nothing is
// added.
func TestCreateTeamAddsTheProject(t *testing.T) {
	f, p, _ := teamFixture(t)
	root := filepath.Join(f.home, "ws")
	sub := filepath.Join(root, "demo-app")
	mustDir(t, filepath.Join(sub, "internal"))
	mustDir(t, filepath.Join(root, ".git", "x"))
	outside := filepath.Join(f.home, "elsewhere")
	mustDir(t, outside)
	root, _ = filepath.EvalSymlinks(root)
	sub, outside = filepath.Join(root, "demo-app"), filepath.Join(filepath.Dir(root), "elsewhere")
	f.addWorkspace(Kiro, "ws", root, KindPlain)
	count := func() int {
		var n int
		f.db.QueryRow(`SELECT COUNT(*) FROM workspace_root r JOIN workspace w ON w.id=r.workspace_id WHERE w.removed_at IS NULL AND r.removed_at IS NULL`).Scan(&n)
		return n
	}
	before := count()
	post := func(c team.Change, want int) string {
		t.Helper()
		r, b := p.do("POST", teamAPI, c)
		if r.StatusCode != want {
			t.Fatalf("status=%d want=%d body=%s", r.StatusCode, want, b)
		}
		return string(b)
	}
	for _, bad := range []string{outside, filepath.Join(root, ".git", "x"), filepath.Join(root, "missing")} {
		post(team.Change{Action: "create", Name: "A", ModuleName: "m", Project: bad, AddProject: true}, 400)
	}
	post(team.Change{Action: "create", Name: "", ModuleName: "m", Project: sub, AddProject: true}, 400)
	// Without add_project the folder must be added already.
	post(team.Change{Action: "create", Name: "A", ModuleName: "m", Project: sub}, 400)
	if count() != before {
		t.Fatal("a refused creation added a folder")
	}
	post(team.Change{Action: "create", Name: "A", ModuleName: "m", Project: sub, AddProject: true}, 200)
	var exec, name, kind string
	if err := f.db.QueryRow(`SELECT w.executor, w.name, r.kind FROM workspace_root r JOIN workspace w ON w.id=r.workspace_id WHERE r.real_path=? AND r.removed_at IS NULL`, sub).Scan(&exec, &name, &kind); err != nil {
		t.Fatal(err)
	}
	if exec != Kiro || name != "demo-app" || kind != KindPlain || count() != before+1 {
		t.Fatalf("added %s %s %s, %d folders", exec, name, kind, count())
	}
	_, b := p.do("GET", teamAPI, nil)
	if !strings.Contains(string(b), `"project":"`+sub+`"`) {
		t.Fatalf("teams %s", b)
	}
	// An added folder with add_project: nothing more is added.
	post(team.Change{Action: "create", Name: "B", ModuleName: "m", Project: sub, AddProject: true}, 200)
	if count() != before+1 {
		t.Fatal("added twice")
	}
}

// A new 专属会话 is opened on the folder of the owner's latest Kiro IDE
// window when that window is a folder containing the project (the IDE
// lists only its own folder's sessions); the project's own newer window,
// no window, or a window on the home folder: the project.
func TestOwnFolder(t *testing.T) {
	f, _, _ := teamFixture(t)
	root := filepath.Join(f.home, "workspace")
	project := filepath.Join(root, "demo-app")
	mustDir(t, project)
	root, _ = filepath.EvalSymlinks(root)
	project = filepath.Join(root, "demo-app")
	storage := filepath.Join(f.home, "Library", "Application Support", "Kiro", "User", "workspaceStorage")
	window := func(name, folder string, at time.Time) {
		dir := filepath.Join(storage, name)
		mustDir(t, dir)
		b, _ := json.Marshal(map[string]string{"folder": "file://" + folder})
		os.WriteFile(filepath.Join(dir, "workspace.json"), b, 0o600)
		os.WriteFile(filepath.Join(dir, "state.vscdb"), nil, 0o600)
		os.Chtimes(filepath.Join(dir, "state.vscdb"), at, at)
	}
	now := time.Now()
	if got := f.svc.OwnFolder(project); got != project {
		t.Fatalf("no window: %s", got)
	}
	home, _ := filepath.EvalSymlinks(f.home)
	window("home", home, now)
	if got := f.svc.OwnFolder(project); got != project {
		t.Fatalf("home window: %s", got)
	}
	window("parent", root, now.Add(-time.Hour))
	if got := f.svc.OwnFolder(project); got != root {
		t.Fatalf("parent window: %s", got)
	}
	window("project-old", project, now.Add(-2*time.Hour))
	if got := f.svc.OwnFolder(project); got != root {
		t.Fatalf("older project window: %s", got)
	}
	window("project-new", project, now.Add(-time.Minute))
	if got := f.svc.OwnFolder(project); got != project {
		t.Fatalf("newer project window: %s", got)
	}
}
