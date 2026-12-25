package setup

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 技能页的插件：看一个地址、添加（开给连着的助手）、开关、更新、移除，都在后台做，页面能看到做到哪了。
func TestPluginsAPI(t *testing.T) {
	ready := false
	f := newFixture(t)
	hub := filepath.Join(f.root, "hub")
	repo := filepath.Join(hub, "acme", "kit.git")
	push := func(files map[string]string) {
		t.Helper()
		for name, text := range files {
			p := filepath.Join(repo, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, a := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "x"}} {
			cmd := exec.Command("/usr/bin/git", a...)
			cmd.Dir = repo
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", a, err, out)
			}
		}
	}
	push(map[string]string{".claude-plugin/plugin.json": `{"name":"kit","description":"a kit"}`, "skills/plan/SKILL.md": "---\ndescription: plans\n---\nx",
		"agents/helper.md": "help", "hooks/hooks.json": "{}"})
	f.svc.library().Git = func(context.Context) string { return map[bool]string{true: "/usr/bin/git"}[ready] }
	f.svc.library().Args = []string{"-c", "protocol.file.allow=always", "-c", "url.file://" + hub + "/.insteadOf=https://github.com/"}
	if _, err := f.db.Exec(`INSERT INTO executor_profile (executor, cli_path, cli_version, home_dir, login_state, updated_at) VALUES ('codex', '/x/codex', '1', '', 'passed', 0)`); err != nil {
		t.Fatal(err)
	}
	p := newPage(t, f)
	p.open()
	var v PluginsView
	call := func(body any, want int) string {
		t.Helper()
		method := http.MethodPost
		if body == nil {
			method = http.MethodGet
		}
		res, b := p.do(method, pluginsAPI, body)
		if res.StatusCode != want {
			t.Fatalf("%v: %d %s", body, res.StatusCode, b)
		}
		v = PluginsView{}
		if want == 200 && json.Unmarshal(b, &v) != nil {
			t.Fatalf("body %s", b)
		}
		return string(b)
	}
	do := func(action, source, name string) map[string]any {
		return map[string]any{"action": action, "source": source, "names": []string{name}}
	}
	over := func() {
		t.Helper()
		for i := 0; i < 400 && v.Job != nil && v.Job.Busy; i++ {
			time.Sleep(25 * time.Millisecond)
			call(nil, 200)
		}
		if v.Job == nil || v.Job.Busy {
			t.Fatalf("job %+v", v.Job)
		}
	}
	if b := call(nil, 200); !strings.Contains(b, `"plugins":[]`) || !strings.Contains(b, `"markets":[]`) {
		t.Fatalf("empty %s", b)
	}
	call(map[string]any{"action": "look", "source": "acme/kit"}, 200)
	over()
	if !strings.Contains(v.Job.Error, "xcode-select --install") {
		t.Errorf("without git %+v", v.Job)
	}
	ready = true
	call(map[string]any{"action": "look", "source": " acme/kit "}, 200)
	if v.Job == nil || v.Job.Action != "look" || v.Job.Of != "acme/kit" {
		t.Fatalf("job %+v", v.Job)
	}
	over()
	if v.Job.Error != "" || v.Found == nil || len(v.Found.Items) != 1 || v.Found.Items[0].Name != "kit" || v.Found.Items[0].Skills != 1 {
		t.Fatalf("found %+v %+v", v.Found, v.Job)
	}
	call(do("add", "acme/kit", "kit"), 200)
	over()
	if v.Job.Error != "" || !strings.Contains(v.Job.Note, "已开给 Codex，") || len(v.Plugins) != 1 || !v.Plugins[0].On["codex"] || v.Plugins[0].On["claude"] || v.Plugins[0].From != "" {
		t.Fatalf("added %+v %+v", v.Plugins, v.Job)
	}
	call(map[string]any{"action": "set", "names": []string{"kit"}, "tool": "claude", "on": true}, 200)
	if !v.Plugins[0].On["claude"] {
		t.Fatalf("set %+v", v.Plugins)
	}
	call(do("update", "", "kit"), 200)
	over()
	if v.Job.Note != "kit 已经是最新的。" {
		t.Errorf("update %+v", v.Job)
	}
	push(map[string]string{"skills/more/SKILL.md": "x"})
	call(do("update", "", "kit"), 200)
	over()
	if !strings.Contains(v.Job.Note, "更新好了") || len(v.Plugins[0].Skills) != 2 || !v.Plugins[0].On["claude"] {
		t.Errorf("update %+v %+v", v.Job, v.Plugins)
	}
	call(map[string]any{"action": "look", "source": "acme/none"}, 200)
	over()
	if v.Job.Error == "" || v.Found != nil {
		t.Errorf("a repository that is not there: %+v", v.Job)
	}
	call(map[string]any{"action": "close"}, 200)
	if v.Job != nil || v.Found != nil {
		t.Errorf("closed %+v", v)
	}
	for _, bad := range []struct {
		body any
		code int
	}{{map[string]any{"action": "look", "source": " "}, 400}, {do("add", "", "kit"), 400}, {do("rm", "", "kit"), 400}, {do("remove", "", "../kit"), 409},
		{map[string]any{"action": "set", "names": []string{"kit"}, "tool": "gemini", "on": true}, 400}, {map[string]any{"action": "set", "names": []string{"nope"}, "tool": "codex"}, 409}} {
		call(bad.body, bad.code)
	}
	call(do("remove", "", "kit"), 200)
	over()
	if v.Job.Note != "移除了 kit。" || len(v.Plugins) != 0 {
		t.Errorf("removed %+v %+v", v.Job, v.Plugins)
	}
	if n := 0; f.db.QueryRow(`SELECT COUNT(*) FROM skill_switch`).Scan(&n) != nil || n != 0 {
		t.Errorf("%d switches stayed", n)
	}
}
