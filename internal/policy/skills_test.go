package policy

import (
	"os"
	"testing"
)

// 每次运行的临时 skill 文件夹里是链接（executor.LinkSkills）：读照常，经链接去写按真实位置判，
// 不因为链接在 $TMPDIR 里就放行。
func TestSkillLinks(t *testing.T) {
	f := newFixture(t)
	links := f.tmp + "/agentrelay-skills-1/skills"
	for _, d := range []string{links, f.home + "/.agents/skills/a", f.home + "/.claude/skills/b"} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, to := range map[string]string{"a": f.home + "/.agents/skills/a", "b": f.home + "/.claude/skills/b"} {
		if err := os.WriteFile(to+"/SKILL.md", []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, links+"/"+name); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"a", "b"} {
		if d := f.p.Decide(f.action(tc{kind: KindRead, in: links + "/" + n + "/SKILL.md"})); d.Level != Allow {
			t.Errorf("read %s: %v %s", n, d.Level, d.Rule)
		}
		if d := f.p.Decide(f.action(tc{kind: KindWrite, in: links + "/" + n + "/SKILL.md"})); d.Level == Allow {
			t.Errorf("write %s through the link: %v %s", n, d.Level, d.Rule)
		}
		if d := f.p.Decide(f.action(tc{kind: KindCommand, in: "echo x > " + links + "/" + n + "/SKILL.md"})); d.Level == Allow {
			t.Errorf("command writing %s through the link: %v %s", n, d.Level, d.Rule)
		}
	}
}
