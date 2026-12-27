package custom

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/executor"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The workspace's AGENTS.md and the steering of the workspace and the
// owner go in by their inclusion; skills by name and description only.
func TestRulesPrompt(t *testing.T) {
	ws, home := t.TempDir(), t.TempDir()
	write(t, filepath.Join(ws, "AGENTS.md"), "先确定边界再写代码。")
	write(t, filepath.Join(ws, ".kiro", "steering", "style.md"), "---\ninclusion: always\n---\n项目风格：用 tab。")
	write(t, filepath.Join(ws, ".kiro", "steering", "api.md"), "---\ninclusion: fileMatch\nfileMatchPattern: \"internal/api/**\"\n---\n接口规矩全文")
	write(t, filepath.Join(home, ".kiro", "steering", "baseline.md"), "默认中文，结论先行。")
	write(t, filepath.Join(home, ".kiro", "steering", "style.md"), "主人自己的 style，项目里同名的优先。")
	write(t, filepath.Join(home, ".kiro", "steering", "release.md"), "---\ninclusion: manual\n---\n发布清单全文")
	write(t, filepath.Join(home, ".kiro", "skills", "pdf", "SKILL.md"), "---\nname: pdf\ndescription: 读写 PDF\n---\nskill 正文不该出现")
	p := rulesPrompt(ws, home)
	for _, want := range []string{"先确定边界再写代码。", "项目风格：用 tab。", "默认中文，结论先行。",
		"动到匹配 internal/api/** 的文件时，先读 " + filepath.Join(ws, ".kiro", "steering", "api.md"),
		"主人提到「release」时，读 " + filepath.Join(home, ".kiro", "steering", "release.md"),
		"- pdf：读写 PDF（" + filepath.Join(home, ".kiro", "skills", "pdf", "SKILL.md") + "）"} {
		if !strings.Contains(p, want) {
			t.Errorf("missing %q in:\n%s", want, p)
		}
	}
	for _, not := range []string{"接口规矩全文", "发布清单全文", "skill 正文不该出现", "主人自己的 style", "inclusion:"} {
		if strings.Contains(p, not) {
			t.Errorf("%q should not be in:\n%s", not, p)
		}
	}
	if q := rulesPrompt(t.TempDir(), ""); q != "" {
		t.Errorf("empty workspace without home: %q", q)
	}
}

// 经济模式: the tool results of early rounds are cut, the last two rounds'
// stay whole; off keeps everything.
func TestEconomy(t *testing.T) {
	long := strings.Repeat("输出", 400)
	s := &session{}
	for i := 0; i < 3; i++ {
		s.Messages = append(s.Messages, stored{Role: "user", Content: "第几轮"},
			stored{Role: "assistant", ToolCalls: []custommodel.ToolCall{{ID: "c", Type: "function"}}},
			stored{Role: "tool", ToolCallID: "c", Content: long},
			stored{Role: "assistant", Content: "好"})
	}
	w := s.wire(false, true)
	if !strings.Contains(w[2].Content, "较早的工具结果") || len(w[2].Content) > 400 {
		t.Fatalf("early result not cut: %d bytes", len(w[2].Content))
	}
	if w[6].Content != long || w[10].Content != long {
		t.Fatal("a result of the last two rounds was cut")
	}
	if !strings.HasPrefix(w[2].Content, "输出") {
		t.Fatalf("cut in the middle of a character: %q", w[2].Content[:12])
	}
	if s.Messages[2].Content != long {
		t.Fatal("the session itself was changed")
	}
	if off := s.wire(false, false); off[2].Content != long {
		t.Fatal("economy off cut a result")
	}
}

// 严格模式: the owner's steering and skills come from a read-only copy that
// commands in the sandbox cannot write; the copy is gone after the run.
func TestStrictRulesCopy(t *testing.T) {
	home, tmp, ws := t.TempDir(), t.TempDir(), t.TempDir()
	write(t, filepath.Join(home, ".kiro", "steering", "baseline.md"), "默认中文，结论先行。")
	write(t, filepath.Join(home, ".kiro", "skills", "pdf", "SKILL.md"), "---\nname: pdf\ndescription: 读写 PDF\n---\n正文")
	req := executor.Request{Run: 7, Workspace: ws, Env: executor.Env{Home: home, TmpDir: tmp}}
	h, err := copyRules(req)
	if err != nil || h == "" {
		t.Fatalf("copy %q %v", h, err)
	}
	p := rulesPrompt(ws, h)
	if !strings.Contains(p, "默认中文，结论先行。") || !strings.Contains(p, filepath.Join(h, ".kiro", "skills", "pdf", "SKILL.md")) || strings.Contains(p, filepath.Join(home, ".kiro")) {
		t.Fatalf("prompt reads the owner's files, not the copy:\n%s", p)
	}
	skill := filepath.Join(h, ".kiro", "skills", "pdf", "SKILL.md")
	if fi, _ := os.Stat(skill); fi.Mode().Perm()&0o222 != 0 {
		t.Fatalf("copy is writable: %v", fi.Mode())
	}
	out, _ := exec.Command(SandboxExec, "-p", SandboxProfile(req), "/bin/sh", "-c", "chmod u+w "+skill+" && echo x >> "+skill+" && echo WROTE").CombinedOutput()
	if strings.Contains(string(out), "WROTE") {
		t.Fatalf("a sandboxed command wrote the copy: %s", out)
	}
	// Too many files: no copy, no rules from ~/.kiro.
	for i := 0; i <= copyFiles; i++ {
		write(t, filepath.Join(home, ".kiro", "skills", "many", fmt.Sprintf("f%d.md", i)), "x")
	}
	if h, err := copyRules(req); err != nil || h != "" {
		t.Fatalf("over the bound: %q %v", h, err)
	}
	makeWritable(rulesCopy(req))
}
