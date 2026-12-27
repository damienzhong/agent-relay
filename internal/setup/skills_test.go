package setup

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/confchange"
	"agentrelay/internal/kiroconf"
	"agentrelay/internal/skills"
)

// 技能页：列出全局和项目的 skill 和三家的开关；开关、选份、改全局的 SKILL.md；项目里的只能看；不认识的不处理。
func TestSkillsAPI(t *testing.T) {
	f := newFixture(t)
	proj := filepath.Join(f.home, "workspace", "huiying")
	for path, text := range map[string]string{
		filepath.Join(f.home, ".agents/skills/lark-doc/SKILL.md"): "---\ndescription: 飞书\n---\n原文\n",
		filepath.Join(proj, ".claude/skills/page/SKILL.md"):       "甲",
		filepath.Join(proj, ".kiro/skills/page/SKILL.md"):         "乙",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{`INSERT INTO ai_team (id, name, project) VALUES (1, '骑牛记', '` + proj + `')`,
		`INSERT INTO team_module (id, team_id, name) VALUES (1, 1, '主模块')`,
		`INSERT INTO team_member (id, module_id, name, role, deliverable, prompt, tool, per_task, daily) VALUES (1, 1, '研发', 'dev', 'd', 'p', 'claude', 0, 0)`} {
		if _, err := f.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	p := newPage(t, f)
	p.open()
	var v SkillsView
	call := func(method, path string, body any, want int, out any) {
		t.Helper()
		res, b := p.do(method, path, body)
		if res.StatusCode != want {
			t.Fatalf("%s %v: %d %s", path, body, res.StatusCode, b)
		}
		if out != nil && json.Unmarshal(b, out) != nil {
			t.Fatalf("body %s", b)
		}
	}
	find := func(name string) skills.Skill {
		t.Helper()
		for _, s := range v.Skills {
			if s.Name == name {
				return s
			}
		}
		t.Fatalf("no %s in %+v", name, v.Skills)
		return skills.Skill{}
	}
	call(http.MethodGet, skillsAPI, nil, 200, &v)
	if len(v.Tools) != 3 || v.Tools[0].Name != "Claude Code" || v.Tools[0].Members != 1 || len(v.Projects) != 1 || v.Projects[0].Name != "huiying" {
		t.Fatalf("view %+v %+v", v.Tools, v.Projects)
	}
	doc, page := find("lark-doc"), find("page")
	if doc.On["claude"] || !doc.On["codex"] || !page.On["claude"] || !page.Differ {
		t.Fatalf("defaults %+v %+v", doc, page)
	}
	set := func(on bool, tool string, ids ...string) map[string]any {
		return map[string]any{"action": "set", "tool": tool, "on": on, "ids": ids}
	}
	call(http.MethodPost, skillsAPI, set(true, "claude", doc.ID, page.ID), 200, &v)
	if !find("lark-doc").On["claude"] {
		t.Fatal("not turned on")
	}
	call(http.MethodPost, skillsAPI, map[string]any{"action": "pick", "ids": []string{page.ID}, "root": ".kiro/skills"}, 200, &v)
	if find("page").Pick != ".kiro/skills" {
		t.Fatalf("pick %+v", find("page"))
	}
	for _, bad := range []struct {
		body any
		code int
	}{{set(false, "kiro", page.ID), 400}, {set(true, "gemini", doc.ID), 400}, {set(true, "claude"), 400}, {set(true, "claude", ":nope"), 409},
		{map[string]any{"action": "pick", "ids": []string{page.ID}, "root": "../.."}, 400}, {map[string]any{"action": "rm", "ids": []string{doc.ID}}, 400}} {
		call(http.MethodPost, skillsAPI, bad.body, bad.code, nil)
	}

	var c kiroconf.Content
	call(http.MethodGet, skillsAPI+"?id="+url.QueryEscape(doc.ID)+"&root="+url.QueryEscape(".agents/skills"), nil, 200, &c)
	if !strings.Contains(c.Text, "原文") || !c.Edit || c.Path != "~/.agents/skills/lark-doc/SKILL.md" {
		t.Fatalf("content %+v", c)
	}
	save := map[string]any{"action": "save", "ids": []string{doc.ID}, "root": ".agents/skills", "text": "改了\n", "hash": c.Hash}
	call(http.MethodPost, skillsAPI, save, 200, &v)
	if b, _ := os.ReadFile(filepath.Join(f.home, ".agents/skills/lark-doc/SKILL.md")); string(b) != "改了\n" {
		t.Fatalf("written %q", b)
	}
	call(http.MethodPost, skillsAPI, save, 409, nil) // changed since
	call(http.MethodGet, skillsAPI+"?id="+url.QueryEscape(page.ID)+"&root=.claude/skills", nil, 200, &c)
	if c.Edit || c.Text != "甲" {
		t.Fatalf("project skill %+v", c)
	}
	call(http.MethodPost, skillsAPI, map[string]any{"action": "save", "ids": []string{page.ID}, "root": ".claude/skills", "text": "x", "hash": c.Hash}, 400, nil)
	call(http.MethodGet, skillsAPI+"?id="+url.QueryEscape(doc.ID)+"&root=../../etc", nil, 404, nil)
	call(http.MethodDelete, skillsAPI, nil, 405, nil)
	if baks, _ := os.ReadDir(filepath.Join(f.data, "config-backup")); len(baks) != 1 {
		t.Fatalf("backups %v", baks)
	}
}

// 项目里 .kiro/skills 的 SKILL.md：打开看到的是 main 上的，用配置页同一个写回提交到新分支等你批，工作区不动；别的文件夹、链接过来的只能看。
func TestSkillWriteBack(t *testing.T) {
	f := newFixture(t)
	proj := filepath.Join(f.home, "workspace", "huiying")
	put := func(rel, text string) {
		t.Helper()
		path := filepath.Join(proj, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(".kiro/skills/page/SKILL.md", "main 上的\n")
	put(".claude/skills/other/SKILL.md", "甲\n")
	if err := os.Symlink("../../.claude/skills/other", filepath.Join(proj, ".kiro/skills/linked")); err != nil {
		t.Fatal(err)
	}
	cwGit(t, proj, "init", "-q", "-b", "main", ".")
	cwGit(t, proj, "add", ".")
	cwGit(t, proj, "commit", "-qm", "init")
	cwGit(t, proj, "config", "user.name", "T")
	cwGit(t, proj, "config", "user.email", "t@x")
	put(".kiro/skills/page/SKILL.md", "没提交的\n")
	if _, err := f.db.Exec(`INSERT INTO ai_team (id, name, project, gate_release) VALUES (1, '骑牛记', ?, 1)`, proj); err != nil {
		t.Fatal(err)
	}
	f.svc.cfg.Conf = &confchange.Service{DB: f.db, Git: "git", NoFetch: true}
	p := newPage(t, f)
	p.open()
	open := func(name, root string) (c ProjectContent) {
		t.Helper()
		res, b := p.do(http.MethodGet, skillsAPI+"?id="+url.QueryEscape(proj+":"+name)+"&root="+url.QueryEscape(root), nil)
		if res.StatusCode != 200 || json.Unmarshal(b, &c) != nil {
			t.Fatalf("%s %s: %d %s", name, root, res.StatusCode, b)
		}
		return c
	}
	for _, ro := range [][2]string{{"other", ".claude/skills"}, {"linked", ".kiro/skills"}} {
		if c := open(ro[0], ro[1]); c.Edit || c.Text != "甲\n" {
			t.Fatalf("%v %+v", ro, c)
		}
	}
	c := open("page", ".kiro/skills")
	if !c.Edit || c.Global || c.Text != "main 上的\n" || c.Main != "main" || !c.Exists {
		t.Fatalf("content %+v", c)
	}
	res, b := p.do(http.MethodPost, configAPI, map[string]any{"action": "propose", "id": c.ID, "text": "改了\n", "hash": c.Hash, "request": "s-propose-1"})
	var v ConfigView
	if res.StatusCode != 200 || json.Unmarshal(b, &v) != nil || len(v.Changes) != 1 || v.Changes[0].State != confchange.Waiting || v.Changes[0].Path != ".kiro/skills/page/SKILL.md" {
		t.Fatalf("propose %d %s", res.StatusCode, b)
	}
	if got := cwGit(t, proj, "show", v.Changes[0].Branch+":.kiro/skills/page/SKILL.md"); got != "改了" {
		t.Fatalf("branch has %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(proj, ".kiro/skills/page/SKILL.md")); string(b) != "没提交的\n" {
		t.Fatalf("working tree written: %q", b)
	}
}
