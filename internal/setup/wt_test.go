package setup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/wt"
)

// 工作站点 from the page: the switch and the forms post action "wt" to
// /api/action like every console action (it once fell through to 不认识
// 的操作); a skill of that name the owner wrote is reported, not replaced.
func TestConsoleWorkSitesFromThePage(t *testing.T) {
	var svc *wt.Service
	f := newFixture(t, func(f *fixture) {
		var err error
		svc, err = wt.New(wt.Options{DataDir: f.data, Home: f.home, Executable: "/Applications/AgentRelay.app/Contents/MacOS/agentrelay"})
		if err != nil {
			t.Fatal(err)
		}
		f.cfg.WT = svc
	})
	t.Cleanup(svc.Close)
	p := newPage(t, f)
	p.open()
	if e := p.action(ActionRequest{Action: "wt", Args: map[string]string{"op": "enable", "value": "1"}}); e != "" {
		t.Fatalf("turning it on: %s", e)
	}
	if !svc.Enabled() {
		t.Fatal("not on")
	}
	skill := filepath.Join(f.home, ".kiro", "skills", wt.SkillName, "SKILL.md")
	if _, err := os.Stat(skill); err != nil {
		t.Fatalf("skill: %v", err)
	}
	if e := p.action(ActionRequest{Action: "wt", Args: map[string]string{"op": "save_site", "id": "logs-qa", "url": "https://logs.qa.example.com", "env": "nonprod"}}); e != "" {
		t.Fatalf("saving a site: %s", e)
	}
	if v := svc.View(context.Background()); len(v.Sites) != 1 {
		t.Fatalf("sites %+v", v.Sites)
	}
	if e := p.action(ActionRequest{Action: "wt", Args: map[string]string{"op": "enable", "value": "0"}}); e != "" {
		t.Fatalf("turning it off: %s", e)
	}
	os.MkdirAll(filepath.Dir(skill), 0o755)
	os.WriteFile(skill, []byte("the owner's own\n"), 0o644)
	if e := p.action(ActionRequest{Action: "wt", Args: map[string]string{"op": "enable", "value": "1"}}); !strings.Contains(e, "不是 AgentRelay 写的") {
		t.Fatalf("the owner's skill: %q", e)
	}
	if e := p.action(ActionRequest{Action: "wt", Args: map[string]string{"op": "replace_skill"}}); e != "" {
		t.Fatalf("replacing the owner's skill: %s", e)
	}
	if b, _ := os.ReadFile(skill); !strings.Contains(string(b), "agentrelay:work-platforms") || !svc.Enabled() {
		t.Fatalf("after replacing: %s", b)
	}
	moved, _ := filepath.Glob(filepath.Join(f.home, ".Trash", wt.SkillName+"-*", "SKILL.md"))
	if len(moved) != 1 {
		t.Fatalf("the owner's skill is not in the Trash: %v", moved)
	}
	if b, _ := os.ReadFile(moved[0]); string(b) != "the owner's own\n" {
		t.Fatalf("moved %q", b)
	}
}
