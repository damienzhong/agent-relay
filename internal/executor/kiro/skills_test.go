package kiro

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentrelay/internal/executor"
)

// 选过的 skill：和 IDE 一样时 KIRO_HOME/skills 换成只有选中的链接，选回默认又直接用 ~/.kiro/skills；
// 严格模式复制；项目里 Kiro 自己找不到的写进提示词。用户自己的文件夹一直不动。
func TestChosenSkills(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	home, kh := filepath.Join(root, "home"), filepath.Join(root, "kh")
	own := filepath.Join(home, ".kiro", "skills")
	agents := filepath.Join(home, ".agents", "skills")
	write(t, filepath.Join(own, "real", "SKILL.md"), "real")
	write(t, filepath.Join(own, "off", "SKILL.md"), "off")
	write(t, filepath.Join(agents, "linked", "SKILL.md"), "linked")
	write(t, filepath.Join(agents, "added", "ref", "a.md"), "added")
	os.Symlink(filepath.Join(agents, "linked"), filepath.Join(own, "linked"))
	g := func(name, path, dir string) executor.Skill {
		return executor.Skill{Name: name, Path: filepath.Join(path, name), Dir: filepath.Join(dir, name), Global: true}
	}
	all := []executor.Skill{g("linked", own, agents), g("off", own, own), g("real", own, own)}
	project := executor.Skill{Name: "design", Note: "画稿", Dir: "/w/demo/.claude/skills/design"}
	chosen := &executor.SkillSet{Own: all, On: []executor.Skill{g("added", agents, agents), all[0], all[2], project}}
	e := &Executor{}
	list := func() []string {
		var out []string
		es, _ := os.ReadDir(filepath.Join(kh, "skills"))
		for _, x := range es {
			out = append(out, x.Name())
		}
		return out
	}
	for i := 0; i < 2; i++ { // the second time nothing is to do
		if err := e.shareContext(home, kh, chosen); err != nil {
			t.Fatal(err)
		}
		if got := list(); !reflect.DeepEqual(got, []string{"added", "linked", "real"}) {
			t.Fatalf("open %v", got)
		}
	}
	if b, err := os.ReadFile(filepath.Join(kh, "skills", "added", "ref", "a.md")); err != nil || string(b) != "added" {
		t.Errorf("through the link %q %v", b, err)
	}
	for _, set := range []*executor.SkillSet{nil, {Own: all, On: append([]executor.Skill{project}, all...)}} {
		if err := e.shareContext(home, kh, set); err != nil {
			t.Fatal(err)
		}
		if to, err := os.Readlink(filepath.Join(kh, "skills")); err != nil || to != own {
			t.Fatalf("back to the owner's folder: %q %v", to, err)
		}
		if err := e.shareContext(home, kh, chosen); err != nil {
			t.Fatal(err)
		}
	}
	if note, err := e.syncContext(home, kh, chosen); err != nil || note != "" {
		t.Fatalf("strict %q %v", note, err)
	}
	if got := files(t, filepath.Join(kh, "skills")); !reflect.DeepEqual(got, map[string]string{"added/ref/a.md": "added", "real/SKILL.md": "real"}) {
		t.Errorf("strict %v", got)
	}
	if _, err := e.syncContext(home, kh, &executor.SkillSet{Own: all}); err != nil || len(list()) != 0 {
		t.Errorf("strict with all off: %v %v", list(), err)
	}
	for _, f := range []string{filepath.Join(own, "off", "SKILL.md"), filepath.Join(own, "linked", "SKILL.md"), filepath.Join(agents, "added", "ref", "a.md")} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("the owner's %v", err)
		}
	}

	p := (scope{skills: projectSkills(chosen)}).prompt()
	if !strings.HasPrefix(p, executor.FileReturnInstructions) || !strings.Contains(p, "- design（/w/demo/.claude/skills/design）：画稿") || strings.Contains(p, "added") {
		t.Errorf("prompt %q", p)
	}
	if p := (scope{skills: projectSkills(nil)}).prompt(); p != executor.FileReturnInstructions {
		t.Errorf("prompt without skills %q", p)
	}
}
