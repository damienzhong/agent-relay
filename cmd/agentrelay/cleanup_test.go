package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/app"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/store"
)

// agentrelay cleanup (the uninstall's first step): refused while the
// background runs; then the IDE hook files AgentRelay wrote go, with
// their exclude line, and so does its 工作站点 skill; the owner's own
// files stay.
func TestCleanup(t *testing.T) {
	h := newHarness(t)
	home := t.TempDir()
	h.c.getenv = func(k string) string {
		switch k {
		case app.EnvDataDir:
			return h.dir
		case "HOME":
			return home
		}
		return ""
	}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{ws + "/.kiro/hooks", ws + "/.git/info", home + "/.kiro/skills/work-platforms", home + "/.kiro/skills/mine"} {
		os.MkdirAll(d, 0o755)
	}
	os.MkdirAll(h.dir, 0o700)
	db, err := store.Open(app.DatabasePath(h.dir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at) VALUES (1, 'kiro', 'ws', '', 'plain', 'plain', '', 0);
		INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, login_path, added_at, ide_hook_written) VALUES (1, 0, ?, 'git', 'main', '/usr/bin', 0, 1)`, ws); err != nil {
		t.Fatal(err)
	}
	db.Close()
	hook := filepath.Join(ws, idesessions.HookFile)
	os.WriteFile(hook, idesessions.HookContent("/Applications/AgentRelay.app/Contents/MacOS/agentrelay"), 0o644)
	os.WriteFile(ws+"/.git/info/exclude", []byte("node_modules\n"+idesessions.HookFile+"\n"), 0o644)
	os.WriteFile(home+"/.kiro/skills/work-platforms/SKILL.md", []byte("<!-- agentrelay:work-platforms -->\n"), 0o644)
	os.WriteFile(home+"/.kiro/skills/mine/SKILL.md", []byte("mine\n"), 0o644)

	ready := make(chan struct{})
	h.daemon(t, app.Options{Ready: func() { close(ready) }})
	<-ready
	if code := h.c.run("cleanup", nil); code != 1 || !strings.Contains(h.err.String(), "后台还在运行") {
		t.Fatalf("while running: %d %q", code, h.err.String())
	}
	if code := h.c.run("stop", nil); code != 0 {
		t.Fatalf("stop: %d %s", code, h.err.String())
	}
	if code := h.c.run("cleanup", nil); code != 0 {
		t.Fatalf("cleanup: %d %s", code, h.err.String())
	}
	if _, err := os.Stat(hook); !os.IsNotExist(err) {
		t.Fatal("the hook file stayed")
	}
	if b, _ := os.ReadFile(ws + "/.git/info/exclude"); string(b) != "node_modules\n" {
		t.Fatalf("exclude %q", b)
	}
	if _, err := os.Stat(home + "/.kiro/skills/work-platforms"); !os.IsNotExist(err) {
		t.Fatal("the skill stayed")
	}
	if _, err := os.Stat(home + "/.kiro/skills/mine/SKILL.md"); err != nil {
		t.Fatal("the owner's skill went")
	}
	if out := h.out.String(); !strings.Contains(out, "已删除 1 个文件夹里的 IDE 钩子文件") || !strings.Contains(out, "已删除工作站点的 skill") {
		t.Fatalf("output %q", out)
	}
}
