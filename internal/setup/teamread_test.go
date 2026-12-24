package setup

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/team"
)

func seedFile(t *testing.T, path, text string) {
	t.Helper()
	mustDir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

// 新建团队时读项目：本机读 README、构建文件、说明文件里的规矩、没合进主分支
// 的分支和计划文档，提议成员；只读，不改项目。已添加文件夹以外的不读。
func TestTeamRead(t *testing.T) {
	f, p, project, _ := verifyFixture(t)
	seedFile(t, filepath.Join(project, "README.md"), "# Lodestar\n\n![logo](a.png)\n\nA 股个人量化投顾平台，只给调仓建议。\n")
	seedFile(t, filepath.Join(project, "pom.xml"), "<project/>")
	seedFile(t, filepath.Join(project, "mvnw"), "#!/bin/sh\n")
	seedFile(t, filepath.Join(project, "web", "package.json"), `{"dependencies":{"vue":"3"},"devDependencies":{"vite":"5"},"scripts":{"dev":"vite","build":"vite build"}}`)
	seedFile(t, filepath.Join(project, "src", "Main.java"), "class Main {}")
	seedFile(t, filepath.Join(project, "AGENTS.md"), "# 规矩\n\n- 回测一律用 PIT 票池，退市股也要参与\n- 好的\n```\n- 不要读代码块里的这行\n```\n1. 打包前必须先拷签名配置\n")
	seedFile(t, filepath.Join(project, ".kiro", "steering", "gh.md"), "- gh 命令前一律加代理\n- 回测一律用 PIT 票池，退市股也要参与\n")
	seedFile(t, filepath.Join(project, "docs", "plan-回测提速.md"), "# 回测提速\n")
	seedFile(t, filepath.Join(project, "node_modules", "x", "a.js"), "skip")
	gitIn(t, f.home, project, "init", "-q", "-b", "main")
	gitIn(t, f.home, project, "add", "-A")
	gitIn(t, f.home, project, "commit", "-q", "-m", "init")
	gitIn(t, f.home, project, "checkout", "-q", "-b", "feature/backtest-speed")
	seedFile(t, filepath.Join(project, "src", "Speed.java"), "class Speed {}")
	gitIn(t, f.home, project, "add", "-A")
	gitIn(t, f.home, project, "commit", "-q", "-m", "回测并行")
	gitIn(t, f.home, project, "checkout", "-q", "-b", "fix/merged", "main")
	gitIn(t, f.home, project, "checkout", "-q", "main")
	before := gitIn(t, f.home, project, "status", "--porcelain")

	res, body := p.do("GET", teamReadAPI+"?project="+url.QueryEscape(project), nil)
	var r ProjectRead
	if res.StatusCode != 200 || json.Unmarshal(body, &r) != nil {
		t.Fatalf("read %d %s", res.StatusCode, body)
	}
	if r.What != "Lodestar：A 股个人量化投顾平台，只给调仓建议。" || !r.Git || r.Branch != "main" || r.Main != "main" {
		t.Fatalf("what %q git %v %q %q", r.What, r.Git, r.Branch, r.Main)
	}
	for _, s := range []string{"Java · Maven", "Node.js"} {
		if !contains(r.Stack, s) {
			t.Errorf("stack %v lacks %s", r.Stack, s)
		}
	}
	if !contains(r.Cmds, "./mvnw test") || !contains(r.Dirs, "web/") || contains(r.Dirs, "node_modules/") {
		t.Errorf("cmds %v dirs %v", r.Cmds, r.Dirs)
	}
	if r.Files > 20 {
		t.Errorf("files %d: node_modules walked", r.Files)
	}
	var rules []string
	for _, x := range r.Rules {
		rules = append(rules, x.Text+"@"+x.Source)
	}
	if strings.Join(rules, "|") != "回测一律用 PIT 票池，退市股也要参与@AGENTS.md|打包前必须先拷签名配置@AGENTS.md|gh 命令前一律加代理@.kiro/steering/gh.md" {
		t.Errorf("rules %v", rules)
	}
	if len(r.Work) != 2 || r.Work[0].Title != "分支 feature/backtest-speed" || !strings.Contains(r.Work[0].Detail, "领先 main 1 个提交") || !strings.Contains(r.Work[0].Detail, "回测并行") ||
		r.Work[1].Title != "计划文档 docs/plan-回测提速.md" || r.Work[0].On {
		t.Errorf("work %+v", r.Work)
	}
	var roles []string
	for _, m := range r.Members {
		roles = append(roles, m.Name+"/"+m.Role)
	}
	if strings.Join(roles, ",") != "产品/product,服务端/dev,前端/dev,验收/qa" {
		t.Errorf("members %v", roles)
	}
	if after := gitIn(t, f.home, project, "status", "--porcelain"); after != before {
		t.Errorf("the project changed: %s", after)
	}
	// A folder that was not added is not read.
	other := filepath.Join(f.root, "elsewhere")
	mustDir(t, other)
	if res, body := p.do("GET", teamReadAPI+"?project="+url.QueryEscape(other), nil); res.StatusCode != 409 || !strings.Contains(string(body), "不在已添加的文件夹里") {
		t.Fatalf("other folder %d %s", res.StatusCode, body)
	}
	if res, _ := p.do("GET", teamReadAPI+"?project=relative", nil); res.StatusCode != 409 {
		t.Fatal("a relative path was read")
	}
}

// 建团队时带上勾选的项目知识和规矩（每次派活都带进提示词），勾选的进行中工作
// 建成需求草稿（不发出、不调用模型）。
func TestTeamCreateWithRead(t *testing.T) {
	f, p, project := teamFixture(t)
	members := []team.Member{
		{Name: "产品", Role: "product", Tool: "kiro", Deliverable: "方案和静态设计稿", Prompt: "出方案"},
		{Name: "服务端", Role: "dev", Tool: "kiro", Deliverable: "实现", Prompt: "实现"},
	}
	c := map[string]any{"action": "create", "name": "Lodestar 研发", "module_name": "通用", "project": project, "auto_handoff": true, "members": members,
		"rules": []team.Rule{{Kind: "fact", Text: "技术：Java · Maven"}, {Kind: "rule", Text: "回测一律用 PIT 票池", Source: "AGENTS.md"}},
		"needs": []string{"接着做分支 feature/backtest-speed 上没做完的活：先看改了什么，再接着做完。"}}
	res, body := p.do("POST", teamAPI, c)
	if res.StatusCode != 200 {
		t.Fatalf("create %d %s", res.StatusCode, body)
	}
	var tid int64
	f.db.QueryRow("SELECT id FROM ai_team WHERE name='Lodestar 研发'").Scan(&tid)
	rs, err := team.RulesOf(context.Background(), f.db, tid)
	if err != nil || len(rs) != 2 || rs[0].Kind != "fact" || rs[1].Source != "AGENTS.md" {
		t.Fatalf("rules %+v %v", rs, err)
	}
	var state, goal string
	if err := f.db.QueryRow("SELECT state,goal FROM team_task WHERE team_id=? AND source_kind='need'", tid).Scan(&state, &goal); err != nil || state != "draft" || !strings.Contains(goal, "feature/backtest-speed") {
		t.Fatalf("need %q %q %v", state, goal, err)
	}
	if f.count(`SELECT COUNT(*) FROM team_run`) != 0 {
		t.Fatal("something was dispatched")
	}
	// Too many, a bad kind, a line break: refused, nothing made.
	for _, bad := range []map[string]any{
		{"action": "create", "name": "x1", "module_name": "通用", "project": project, "auto_handoff": true, "rules": []team.Rule{{Kind: "secret", Text: "x"}}},
		{"action": "create", "name": "x2", "module_name": "通用", "project": project, "auto_handoff": true, "rules": []team.Rule{{Kind: "rule", Text: "a\nb"}}},
		{"action": "create", "name": "x3", "module_name": "通用", "project": project, "auto_handoff": true, "needs": []string{"1", "2", "3", "4", "5", "6"}},
	} {
		if res, body := p.do("POST", teamAPI, bad); res.StatusCode != 400 {
			t.Errorf("%v: %d %s", bad["name"], res.StatusCode, body)
		}
	}
	if f.count(`SELECT COUNT(*) FROM ai_team WHERE name LIKE 'x%'`) != 0 {
		t.Fatal("a refused team was made")
	}

}
