package setup

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/kiroconf"
)

// 配置页：列出全局和团队项目里的配置，打开一个看内容，改了写回原文件；不认识的 id 不写；记忆页里的全局规矩写到 ~/.kiro/steering。
func TestConfigAPI(t *testing.T) {
	f := newFixture(t)
	proj := filepath.Join(f.home, "workspace", "huiying")
	for path, text := range map[string]string{
		filepath.Join(f.home, ".kiro/steering/gh.md"):    "# gh 走本机代理\n",
		filepath.Join(proj, ".kiro/steering/ohos.md"):    "# 打鸿蒙包前先拷签名\n",
		filepath.Join(f.home, ".kiro/settings/mcp.json"): `{"mcpServers":{"pencil":{"command":"pen"}}}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.db.Exec(`INSERT INTO ai_team (id, name, project) VALUES (1, '骑牛记账本', ?)`, proj); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO memory (team_id, kind, text, norm, origin, state, source, created_at, updated_at) VALUES (0, 'rule', '不在生产上建账号', 'a', 'owner', 'active', '你在对话里说的', 0, 0), (0, 'rule', '只是提议', 'b', 'inferred', 'proposed', '', 0, 0), (1, 'rule', '团队的', 'c', 'owner', 'active', '', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	p := newPage(t, f)
	p.open()
	var v ConfigView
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
	call(http.MethodGet, configAPI, nil, 200, &v)
	find := func(name string) kiroconf.Item {
		for _, it := range v.Items {
			if it.Name == name {
				return it
			}
		}
		t.Fatalf("no %s in %+v", name, v.Items)
		return kiroconf.Item{}
	}
	gh, ohos := find("gh 走本机代理"), find("打鸿蒙包前先拷签名")
	if !gh.Edit || ohos.Edit || ohos.Tag != "骑牛记账本" {
		t.Fatalf("items %+v %+v", gh, ohos)
	}
	rules, err := os.ReadFile(kiroconf.RulesPath(f.home))
	if err != nil || !strings.Contains(string(rules), "- 不在生产上建账号") || strings.Contains(string(rules), "只是提议") || strings.Contains(string(rules), "团队的") {
		t.Fatalf("rules file %s %v", rules, err)
	}
	if find("用户在 AgentRelay 里定的全局规矩").Edit {
		t.Fatal("our rules file is editable")
	}

	var c kiroconf.Content
	call(http.MethodGet, configAPI+"?id="+url.QueryEscape(gh.ID), nil, 200, &c)
	if c.Text != "# gh 走本机代理\n" || c.Hash == "" {
		t.Fatalf("content %+v", c)
	}
	call(http.MethodPost, configAPI, map[string]any{"action": "save", "id": gh.ID, "text": "# gh 一律走代理\n", "hash": c.Hash}, 200, &v)
	if b, _ := os.ReadFile(filepath.Join(f.home, ".kiro/steering/gh.md")); string(b) != "# gh 一律走代理\n" {
		t.Fatalf("written %q", b)
	}
	call(http.MethodPost, configAPI, map[string]any{"action": "save", "id": gh.ID, "text": "again", "hash": c.Hash}, 409, nil)
	call(http.MethodPost, configAPI, map[string]any{"action": "save", "id": ohos.ID, "text": "x", "hash": "h"}, 400, nil)
	call(http.MethodPost, configAPI, map[string]any{"action": "save", "id": "steering:" + filepath.Join(f.home, ".zshrc"), "text": "x"}, 409, nil)
	call(http.MethodGet, configAPI+"?id="+url.QueryEscape("steering:/etc/hosts"), nil, 404, nil)
	call(http.MethodPost, configAPI, map[string]any{"action": "toggle", "id": find("pencil").ID, "on": false}, 200, &v)
	if on := find("pencil").On; on == nil || *on {
		t.Fatalf("pencil still on")
	}
	call(http.MethodPost, configAPI, map[string]any{"action": "save", "id": gh.ID, "extra": 1}, 400, nil)
	call(http.MethodDelete, configAPI, nil, 405, nil)
	if baks, _ := os.ReadDir(filepath.Join(f.data, "config-backup")); len(baks) != 2 {
		t.Fatalf("backups %v", baks)
	}
}
