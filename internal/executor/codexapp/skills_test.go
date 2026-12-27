package codexapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/executor"
)

// 关掉的 skill 用 skills.config 逐个关；Codex 自己找不到的放进一个临时文件夹，开线程前告诉它，跑完删掉。
func TestSkills(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	lib, _ := filepath.EvalSymlinks(t.TempDir())
	own := func(n string) executor.Skill {
		return executor.Skill{Name: n, Path: filepath.Join(h.env.home, ".agents/skills", n), Dir: filepath.Join(lib, n), Global: true}
	}
	req := h.env.request("")
	req.Skills = &executor.SkillSet{On: []executor.Skill{own("kept"), {Name: "design", Dir: filepath.Join(lib, "design")}},
		Own: []executor.Skill{own("kept"), own("gone")}}
	h.startReq(req)
	p := h.f.next()
	want := `skills.config=[{path="` + filepath.Join(h.env.home, ".agents/skills/gone/SKILL.md") + `",enabled=false}]`
	if o := p.overrides(); o[len(o)-1] != want {
		t.Errorf("override %q", o[len(o)-1])
	}
	h.opening(p, h.configResult())
	m := p.expect("skills/extraRoots/set")
	var params struct {
		Roots []string `json:"extraRoots"`
	}
	if json.Unmarshal(m.Params, &params) != nil || len(params.Roots) != 1 {
		t.Fatalf("params %s", m.Params)
	}
	if to, err := os.Readlink(filepath.Join(params.Roots[0], "design")); err != nil || to != filepath.Join(lib, "design") {
		t.Errorf("link %q %v", to, err)
	}
	if e, _ := os.ReadDir(params.Roots[0]); len(e) != 1 {
		t.Errorf("links %v", e)
	}
	p.replyError(m, -32601, "unknown method") // goes on without them
	p.reply(p.expect("thread/start"), string(h.basic.result(t, "thread/start", 0)))
	p.reply(p.expect("turn/start"), string(h.basic.result(t, "turn/start", 0)))
	finish(t, h, p)
	if _, err := os.Stat(params.Roots[0]); !os.IsNotExist(err) {
		t.Error("the folder of links stayed")
	}
}

// 没有要加要关的：参数和以前一样。
func TestSkillsUnchanged(t *testing.T) {
	k := executor.Skill{Name: "a", Path: "/p/a", Dir: "/d/a"}
	for _, set := range []*executor.SkillSet{nil, {}, {On: []executor.Skill{k}, Own: []executor.Skill{k}}} {
		if a := skillArgs(set); a != nil || len(set.Extra()) != 0 {
			t.Errorf("args %q", strings.Join(a, " "))
		}
	}
}

// 插件：每个一个链接文件夹（两个插件的 skill 可以同名），子助手和「/名字」写进说明。
func TestPluginRoots(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	lib, _ := filepath.EvalSymlinks(t.TempDir())
	plugin := func(n string) executor.Plugin {
		d := filepath.Join(lib, n, "skills", "plan")
		return executor.Plugin{Name: n, Root: filepath.Join(lib, n), Skills: []executor.Skill{{Name: "plan", Dir: d, Path: d}},
			Agents: []executor.Agent{{Name: n + "-helper", File: filepath.Join(lib, n, "agents/h.md")}}}
	}
	req := h.env.request("")
	req.Skills = &executor.SkillSet{On: []executor.Skill{{Name: "design", Dir: filepath.Join(lib, "design")}},
		Plugins: []executor.Plugin{plugin("one"), plugin("two"), {Name: "no-skills", Root: lib}}}
	h.startReq(req)
	p := h.f.next()
	h.opening(p, h.configResult())
	m := p.expect("skills/extraRoots/set")
	var params struct {
		Roots []string `json:"extraRoots"`
	}
	if json.Unmarshal(m.Params, &params) != nil || len(params.Roots) != 3 {
		t.Fatalf("params %s", m.Params)
	}
	for i, want := range []string{"design", "one/skills/plan", "two/skills/plan"} {
		if to, err := os.Readlink(filepath.Join(params.Roots[i], filepath.Base(want))); err != nil || to != filepath.Join(lib, want) {
			t.Errorf("link %q %v", to, err)
		}
	}
	p.reply(m, `{}`)
	start := p.expect("thread/start")
	var got struct {
		Text string `json:"developerInstructions"`
	}
	if json.Unmarshal(start.Params, &got) != nil || !strings.HasPrefix(got.Text, executor.FileReturnInstructions) || !strings.Contains(got.Text, "/插件:名字") ||
		!strings.Contains(got.Text, "- two-helper，在 "+filepath.Join(lib, "two/agents/h.md")) {
		t.Errorf("instructions %s", got.Text)
	}
	p.reply(start, string(h.basic.result(t, "thread/start", 0)))
	p.reply(p.expect("turn/start"), string(h.basic.result(t, "turn/start", 0)))
	finish(t, h, p)
	for _, r := range params.Roots {
		if _, err := os.Stat(r); !os.IsNotExist(err) {
			t.Errorf("%s stayed", r)
		}
	}
	if s := instructions(nil); s != executor.FileReturnInstructions {
		t.Errorf("without plugins %q", s)
	}
}
