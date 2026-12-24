package skills

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/store"
)

func skill(t *testing.T, dir, desc, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: x\ndescription: "+desc+"\n---\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, to, at string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
}

// 合成一台 Mac：lark-doc 原件在 .agents，.claude 和 .kiro 里是链接；solo 只在
// .agents；项目里 design 两份一样，page 两份不同，only-kiro 只在 .kiro。
func fixture(t *testing.T) (home, proj string) {
	t.Helper()
	home, _ = filepath.EvalSymlinks(t.TempDir())
	proj = filepath.Join(home, "work", "demo")
	skill(t, filepath.Join(home, ".agents/skills/lark-doc"), `"飞书云文档"`, "a")
	link(t, filepath.Join(home, ".agents/skills/lark-doc"), filepath.Join(home, ".claude/skills/lark-doc"))
	link(t, filepath.Join(home, ".agents/skills/lark-doc"), filepath.Join(home, ".kiro/skills/lark-doc"))
	skill(t, filepath.Join(home, ".agents/skills/solo"), ">\n  第一行\n  第二行", "b")
	skill(t, filepath.Join(home, ".codex/skills/.system/built-in"), "x", "c")
	os.MkdirAll(filepath.Join(home, ".claude/skills/not-a-skill"), 0o755)
	for _, r := range []string{".claude/skills", ".kiro/skills"} {
		skill(t, filepath.Join(proj, r, "design"), "画稿", "same")
		skill(t, filepath.Join(proj, r, "page"), "页面", "in "+r)
	}
	skill(t, filepath.Join(proj, ".kiro/skills/only-kiro"), "k", "k")
	return home, proj
}

func names(l []executor.Skill) []string {
	out := []string{}
	for _, k := range l {
		out = append(out, k.Name)
	}
	return out
}

func get(t *testing.T, l []Skill, name string) Skill {
	t.Helper()
	for _, s := range l {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no %s", name)
	return Skill{}
}

// 默认值：Claude Code 只开项目里的；Codex、Kiro 保持它们自己本来就读的。
func TestScanDefaults(t *testing.T) {
	home, proj := fixture(t)
	l := Scan(home, []string{proj, proj, home, ""})
	if len(l) != 5 {
		t.Fatalf("%d skills %+v", len(l), l)
	}
	on := func(c, x, k bool) map[string]bool { return map[string]bool{"claude": c, "codex": x, "kiro": k} }
	for name, want := range map[string]map[string]bool{"lark-doc": on(false, true, true), "solo": on(false, true, false),
		"design": on(true, false, true), "page": on(true, false, true), "only-kiro": on(true, false, true)} {
		if s := get(t, l, name); !reflect.DeepEqual(s.On, want) {
			t.Errorf("%s on %v, want %v", name, s.On, want)
		}
	}
	d := get(t, l, "lark-doc")
	if d.Note != "飞书云文档" || d.Differ || len(d.Copies) != 3 || d.Copies[0].Path != "~/.agents/skills/lark-doc" || d.Fixed["kiro"] {
		t.Errorf("lark-doc %+v", d)
	}
	if s := get(t, l, "solo"); s.Note != "第一行 第二行" {
		t.Errorf("folded description %q", s.Note)
	}
	if p := get(t, l, "page"); !p.Differ || p.Copies[0].Path != "demo/.claude/skills/page" || !p.Fixed["kiro"] {
		t.Errorf("page %+v", p)
	}
	if get(t, l, "design").Differ {
		t.Error("two equal copies differ")
	}
	// 只是附带的文件不同，也算两份不同。
	if err := os.WriteFile(filepath.Join(proj, ".kiro/skills/design/more.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !get(t, Scan(home, []string{proj}), "design").Differ {
		t.Error("a file more is not a difference")
	}
}

func TestForRun(t *testing.T) {
	home, proj := fixture(t)
	db, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, now := context.Background(), time.UnixMilli(1)
	run := func(tool, project string) *executor.SkillSet {
		t.Helper()
		s, err := ForRun(ctx, db, home, project, project, tool)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	list := func() []Skill {
		l, err := Load(ctx, db, home, []string{proj})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	// 没选过：Codex、Kiro 没有要加、要关的，跑起来和以前一样。
	for _, tool := range []string{"codex", "kiro"} {
		if s := run(tool, proj); len(s.Extra()) != 0 || len(s.Off()) != 0 {
			t.Errorf("%s by default: extra %v off %v", tool, names(s.Extra()), names(s.Off()))
		}
	}
	// 会话开在项目的上级文件夹：Kiro 自己找不到项目里的，由 AgentRelay 给。
	if s, err := ForRun(ctx, db, home, proj, filepath.Dir(proj), "kiro"); err != nil || !reflect.DeepEqual(names(s.Extra()), []string{"design", "only-kiro", "page"}) || len(s.Off()) != 0 {
		t.Errorf("kiro above the project: %+v %v", s, err)
	}
	c := run("claude", proj)
	if got := names(c.On); !reflect.DeepEqual(got, []string{"design", "only-kiro", "page"}) {
		t.Fatalf("claude %v", got)
	}
	if c.On[2].Dir != filepath.Join(proj, ".claude/skills/page") {
		t.Errorf("claude's own copy of page: %s", c.On[2].Dir)
	}
	if got := run("claude", home).On; len(got) != 0 {
		t.Errorf("claude outside a project %v", names(got))
	}

	// 选：Claude 加 solo、关 design；Codex 关 lark-doc、加项目的 page；page 用 .kiro 那份。
	l := list()
	for _, x := range []struct {
		name, tool string
		on         bool
	}{{"solo", "claude", true}, {"design", "claude", false}, {"lark-doc", "codex", false}, {"page", "codex", true}} {
		if err := Set(ctx, db, []Skill{get(t, l, x.name)}, x.tool, x.on, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetPick(ctx, db, get(t, l, "page"), ".kiro/skills", now); err != nil {
		t.Fatal(err)
	}
	c = run("claude", proj)
	if got := names(c.On); !reflect.DeepEqual(got, []string{"only-kiro", "page", "solo"}) || c.On[1].Dir != filepath.Join(proj, ".kiro/skills/page") {
		t.Errorf("claude chosen %v %+v", got, c.On)
	}
	x := run("codex", proj)
	if e, o := names(x.Extra()), names(x.Off()); !reflect.DeepEqual(e, []string{"page"}) || !reflect.DeepEqual(o, []string{"lark-doc"}) {
		t.Errorf("codex extra %v off %v", e, o)
	}
	if o := x.Off(); o[0].Path != filepath.Join(home, ".agents/skills/lark-doc") {
		t.Errorf("off path %s", o[0].Path)
	}
	// Kiro 自己读项目的 .kiro/skills：单个关不掉，成批时跳过。
	l = list()
	if err := Set(ctx, db, []Skill{get(t, l, "design")}, "kiro", false, now); !errors.Is(err, ErrFixed) {
		t.Errorf("fixed: %v", err)
	}
	if err := Set(ctx, db, []Skill{get(t, l, "design"), get(t, l, "lark-doc")}, "kiro", false, now); err != nil {
		t.Fatal(err)
	}
	l = list()
	if !get(t, l, "design").On["kiro"] || get(t, l, "lark-doc").On["kiro"] {
		t.Error("the group did not skip the fixed one")
	}
	// 同名时项目的优先，只给一份。
	skill(t, filepath.Join(home, ".agents/skills/page"), "全局的", "global")
	l = list()
	for _, s := range l {
		if s.Name == "page" {
			if err := Set(ctx, db, []Skill{s}, "claude", true, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	n := 0
	for _, k := range run("claude", proj).On {
		if k.Name == "page" {
			n++
			if k.Global {
				t.Error("the global page won")
			}
		}
	}
	if n != 1 {
		t.Errorf("page %d times", n)
	}
}
