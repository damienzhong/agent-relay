package setup

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/team"
)

// gitIn runs the system git in dir for a synthetic repository, with no
// user or system configuration.
func gitIn(t *testing.T, home, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("/usr/bin/git", append([]string{"-c", "user.name=合成", "-c", "user.email=synthetic@example.com", "-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "PATH=/usr/bin:/bin", "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// verifyFixture is the console with git, a team of the project (its
// handoff folder prepared by AgentRelay) and a reviewer.
func verifyFixture(t *testing.T) (*fixture, *page, string, team.Team) {
	t.Helper()
	f := newFixture(t, func(f *fixture) { f.cfg.XcodeSelect = filepath.Join(f.bin, "xcode-select-ok") })
	f.walkToWorkspace()
	f.finishWizard()
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	v := f.settled()
	p := newPage(t, f)
	p.open()
	project := v.Configured.Workspaces[0].Folders[0].Path
	if _, err := exec.LookPath("/usr/bin/git"); err != nil {
		t.Skip("no git")
	}
	return f, p, project, team.Team{}
}

func (p *page) post(t *testing.T, path string, body any, want int) []byte {
	t.Helper()
	r, b := p.do("POST", path, body)
	if r.StatusCode != want {
		t.Fatalf("%s status=%d want=%d body=%s", path, r.StatusCode, want, b)
	}
	return b
}

// 创建团队 without a handoff folder: AgentRelay prepares the project's own
// one outside the project (0700) and a second team of the project reuses
// it; nothing else is written and no AI is started.
func TestTeamAutoHandoff(t *testing.T) {
	f, p, project, _ := verifyFixture(t)
	r, b := p.do("GET", teamAPI+"?handoff_for="+project, nil)
	var plan struct {
		Path   string `json:"path"`
		Reused bool   `json:"reused"`
	}
	if r.StatusCode != 200 || json.Unmarshal(b, &plan) != nil || plan.Path != filepath.Join(f.home, "AgentRelay", "handoff", filepath.Base(project)) || plan.Reused {
		t.Fatalf("plan %s", b)
	}
	if _, err := os.Stat(plan.Path); !os.IsNotExist(err) {
		t.Fatal("planning made the folder")
	}
	p.post(t, teamAPI, team.Change{Action: "create", Name: "研发组", ModuleName: "通用", Project: project, AutoHandoff: true, IDEVisible: true}, 200)
	fi, err := os.Stat(plan.Path)
	if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("handoff %v %v", fi, err)
	}
	if entries, _ := os.ReadDir(plan.Path); len(entries) != 0 {
		t.Fatalf("handoff not empty: %v", entries)
	}
	p.post(t, teamAPI, team.Change{Action: "create", Name: "第二组", ModuleName: "通用", Project: project, AutoHandoff: true}, 200)
	_, b = p.do("GET", teamAPI, nil)
	var ts []team.Team
	if json.Unmarshal(b, &ts) != nil || len(ts) != 2 || ts[0].Handoff != plan.Path || ts[1].Handoff != plan.Path || !ts[0].IDEVisible || ts[1].IDEVisible {
		t.Fatalf("teams %s", b)
	}
	var n int
	f.db.QueryRow("SELECT COUNT(*) FROM task").Scan(&n)
	if n != 0 {
		t.Fatalf("%d tasks", n)
	}
	// 团队设置 keeps the preference unless it is changed.
	p.post(t, teamAPI, team.Change{Action: "edit", TeamID: ts[0].ID, Revision: ts[0].Revision, Name: "研发组", Handoff: plan.Path, IDEVisible: false}, 200)
	_, b = p.do("GET", teamAPI, nil)
	_ = json.Unmarshal(b, &ts)
	if ts[0].IDEVisible {
		t.Fatal("ide_visible not saved")
	}
}

// 验证已有成果 → 本地提交 through the console: the branches and commits
// of the project, the files not committed, 查看改动, the pick (exported
// copy, the work tree untouched), the same pick again opens the task, a
// material and an evidence file.
func TestTeamVerifyCommit(t *testing.T) {
	f, p, project, _ := verifyFixture(t)
	if err := os.WriteFile(filepath.Join(project, "export.go"), []byte("package export // V1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, f.home, project, "init", "-q")
	gitIn(t, f.home, project, "add", "-A")
	gitIn(t, f.home, project, "commit", "-q", "-m", "增加按日期筛选的选项")
	gitIn(t, f.home, project, "checkout", "-q", "-b", "feature/export")
	if err := os.WriteFile(filepath.Join(project, "export.go"), []byte("package export // V2 中文列名\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, f.home, project, "commit", "-q", "-am", "导出报表时保留中文列名")
	head := gitIn(t, f.home, project, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(project, "export.go"), []byte("package export // WORK IN PROGRESS\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "draft.txt"), []byte("draft"), 0o600); err != nil {
		t.Fatal(err)
	}
	index, _ := os.ReadFile(filepath.Join(project, ".git", "index"))
	p.post(t, teamAPI, team.Change{Action: "create", Name: "研发组", ModuleName: "通用", Project: project, AutoHandoff: true,
		Members: []team.Member{{Name: "独立验收", Role: "qa", Deliverable: "验收报告", Prompt: "独立复核", Tool: "kiro"}}}, 200)
	_, b := p.do("GET", teamAPI, nil)
	var ts []team.Team
	_ = json.Unmarshal(b, &ts)
	tm, mod := ts[0], ts[0].Modules[0]
	qa := mod.Members[0]

	var list commitList
	if err := json.Unmarshal(p.post(t, teamWorkAPI, map[string]any{"op": "commits", "team": tm.ID}, 200), &list); err != nil {
		t.Fatal(err)
	}
	if !list.Git || list.Branch != "feature/export" || list.Current != "feature/export" || len(list.Branches) != 2 || len(list.Commits) != 2 ||
		list.Commits[0].Commit != head || list.Commits[0].Subject != "导出报表时保留中文列名" || list.DirtyCount != 2 {
		t.Fatalf("commits %+v", list)
	}
	if err := json.Unmarshal(p.post(t, teamWorkAPI, map[string]any{"op": "commits", "team": tm.ID, "branch": "main"}, 200), &list); err != nil || len(list.Commits) != 1 {
		t.Fatalf("main %+v", list)
	}
	p.post(t, teamWorkAPI, map[string]any{"op": "commits", "team": tm.ID, "branch": "--all"}, 400)
	show := p.post(t, teamWorkAPI, map[string]any{"op": "show", "team": tm.ID, "commit": head}, 200)
	if !strings.Contains(string(show), "export.go") || !strings.Contains(string(show), "导出报表时保留中文列名") {
		t.Fatalf("show %s", show)
	}
	p.post(t, teamWorkAPI, map[string]any{"op": "show", "team": tm.ID, "commit": "HEAD"}, 400)
	var info intakeInfo
	if err := json.Unmarshal(p.post(t, teamWorkAPI, map[string]any{"op": "info", "team": tm.ID, "module": mod.ID}, 200), &info); err != nil ||
		len(info.Members) != 1 || len(info.States) != 1 || info.States[0].Busy != "" || info.Visible {
		t.Fatalf("info %+v", info)
	}
	// A material for the goal, then the pick.
	up := func(task int64, request, name, data string, want int) map[string]any {
		var out map[string]any
		_ = json.Unmarshal(p.post(t, teamUploadAPI, map[string]any{"team": tm.ID, "task": task, "request": request, "name": name,
			"data": base64.StdEncoding.EncodeToString([]byte(data))}, want), &out)
		return out
	}
	m := up(0, "page-pick-00000001", "样例.csv", "列1,列2\n", 200)
	up(0, "page-pick-00000001", "evil.sh", "rm", 400)
	pick := team.CommitIntake{MemberID: qa.ID, Commit: head, Branch: "feature/export", Goal: "检查中文列名和空数据导出", Request: "page-pick-00000001",
		Materials: []team.Material{{Path: m["path"].(string), SHA: m["sha256"].(string), Size: int64(m["size"].(float64))}}}
	var out map[string]any
	_ = json.Unmarshal(p.post(t, teamWorkAPI, map[string]any{"op": "pick", "team": tm.ID, "module": mod.ID, "pick": pick}, 200), &out)
	id := int64(out["id"].(float64))
	if out["existing"] != false {
		t.Fatalf("pick %v", out)
	}
	detail := func() team.Work {
		t.Helper()
		_, b := p.do("GET", fmt.Sprintf("%s?team=%d&task=%d", teamWorkAPI, tm.ID, id), nil)
		var w team.Work
		if err := json.Unmarshal(b, &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := detail()
	if w.State != "ready" || w.SourceKind != "commit" || w.Version != head || w.Snapshot == "" {
		t.Fatalf("task %s %q %q", w.State, w.Reason, w.Snapshot)
	}
	if b, _ := os.ReadFile(filepath.Join(w.Snapshot, "export.go")); !strings.Contains(string(b), "V2 中文列名") {
		t.Fatalf("snapshot %s", b)
	}
	if _, err := os.Stat(filepath.Join(w.Snapshot, "draft.txt")); !os.IsNotExist(err) {
		t.Fatal("an uncommitted file in the snapshot")
	}
	if b, _ := os.ReadFile(filepath.Join(project, "export.go")); !strings.Contains(string(b), "WORK IN PROGRESS") {
		t.Fatal("the work tree changed")
	}
	if after, _ := os.ReadFile(filepath.Join(project, ".git", "index")); string(after) != string(index) {
		t.Fatal("the index was written")
	}
	if !strings.Contains(w.Events[0].Text, "另有 2 个文件没有提交") {
		t.Fatalf("event %q", w.Events[0].Text)
	}
	var materials int
	for _, a := range w.Artifacts {
		if a.Kind == "material" {
			materials++
		}
	}
	if materials != 1 {
		t.Fatalf("artifacts %+v", w.Artifacts)
	}
	// Again, from another window: the same task.
	pick.Request = "page-pick-00000002"
	pick.Materials = nil
	_ = json.Unmarshal(p.post(t, teamWorkAPI, map[string]any{"op": "pick", "team": tm.ID, "module": mod.ID, "pick": pick}, 200), &out)
	if out["existing"] != true || int64(out["id"].(float64)) != id {
		t.Fatalf("again %v", out)
	}
	// A commit that is not on the branch, one that does not exist.
	first := list.Commits[0].Commit
	bad := pick
	bad.Request, bad.Commit, bad.Branch = "page-pick-00000003", head, "main"
	p.post(t, teamWorkAPI, map[string]any{"op": "pick", "team": tm.ID, "module": mod.ID, "pick": bad}, 400)
	bad.Commit, bad.Branch = strings.Repeat("ab", 20), ""
	p.post(t, teamWorkAPI, map[string]any{"op": "pick", "team": tm.ID, "module": mod.ID, "pick": bad}, 400)
	_ = first
	// Evidence files go to the task's folder.
	ev := up(id, "page-shot-00000001", "截图.png", "PNG", 200)
	if !strings.HasPrefix(ev["path"].(string), filepath.Join("agentrelay", w.Code)) {
		t.Fatalf("evidence %v", ev)
	}
	var tasks int
	f.db.QueryRow("SELECT COUNT(*) FROM task").Scan(&tasks)
	if tasks != 0 {
		t.Fatalf("%d ordinary tasks", tasks)
	}
}

// A project without git: no commits to pick, the page says what to do.
func TestTeamVerifyNoGit(t *testing.T) {
	_, p, project, _ := verifyFixture(t)
	p.post(t, teamAPI, team.Change{Action: "create", Name: "研发组", ModuleName: "通用", Project: project, AutoHandoff: true}, 200)
	_, b := p.do("GET", teamAPI, nil)
	var ts []team.Team
	_ = json.Unmarshal(b, &ts)
	var list commitList
	if err := json.Unmarshal(p.post(t, teamWorkAPI, map[string]any{"op": "commits", "team": ts[0].ID}, 200), &list); err != nil || list.Git || !strings.Contains(list.Problem, "导入送验单") {
		t.Fatalf("no git %+v", list)
	}
}
