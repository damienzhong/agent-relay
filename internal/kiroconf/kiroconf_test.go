package kiroconf

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func byName(items []Item, kind, name string) Item {
	for _, it := range items {
		if it.Kind == kind && it.Name == name {
			return it
		}
	}
	return Item{}
}

// 扫全局和项目的 steering、hooks、MCP、skills：标题、说明、路径、能不能改都对；项目里的只能看。
func TestScan(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "workspace", "huiying")
	write(t, filepath.Join(home, ".kiro/steering/no-prod.md"), "# 不经允许不在生产上建账号\n\n用户要求（12-06）：以后不允许。\n")
	write(t, filepath.Join(home, ".kiro/hooks/image.json"), `{"version":"v1","hooks":[{"name":"Image Size Guard","trigger":"PreToolUse","matcher":"read_file","action":{"type":"command","command":"x"}}]}`)
	write(t, filepath.Join(home, ".kiro/settings/mcp.json"), `{"mcpServers":{"pencil":{"command":"/a/mcp-server","args":["--app"]},"old":{"command":"y","disabled":true}}}`)
	write(t, filepath.Join(home, ".kiro/skills/lark-doc/SKILL.md"), "---\nname: lark-doc\ndescription: \"飞书云文档\"\n---\n# x\n")
	write(t, filepath.Join(proj, ".kiro/steering/ohos-sign.md"), "---\ninclusion: always\n---\n# 打鸿蒙包前先拷签名配置\n")
	write(t, filepath.Join(proj, ".kiro/hooks/analyze.kiro.hook"), `{"enabled":false,"name":"改完跑 analyze","when":{"type":"fileEdited","patterns":["*.dart"]}}`)
	write(t, filepath.Join(proj, "AGENTS.md"), "# 骑牛记\n")
	items := Scan(home, []Project{{Dir: proj, Teams: []string{"骑牛记账本", "骑牛记运维"}}, {Dir: proj, Teams: []string{"重复"}}})

	s := byName(items, Steering, "不经允许不在生产上建账号")
	if !s.Global || !s.Edit || s.Path != "~/.kiro/steering/no-prod.md" || s.Note != "用户要求（12-06）：以后不允许。" || s.Tag != "全局" {
		t.Fatalf("steering %+v", s)
	}
	if h := byName(items, Hooks, "Image Size Guard"); h.Note != "用工具之前（read_file）" || h.On != nil || !h.Edit {
		t.Fatalf("hook %+v", h)
	}
	p, old := byName(items, MCP, "pencil"), byName(items, MCP, "old")
	if p.On == nil || !*p.On || p.Note != "mcp-server --app" || old.On == nil || *old.On {
		t.Fatalf("mcp %+v %+v", p, old)
	}
	if k := byName(items, Skills, "lark-doc"); k.Note != "飞书云文档" || k.Path != "~/.kiro/skills/lark-doc" {
		t.Fatalf("skill %+v", k)
	}
	o := byName(items, Steering, "打鸿蒙包前先拷签名配置")
	if o.Global || o.Edit || o.Path != "huiying/.kiro/steering/ohos-sign.md" || o.Tag != "骑牛记账本、骑牛记运维" || len(o.Teams) != 2 {
		t.Fatalf("project steering %+v", o)
	}
	if h := byName(items, Hooks, "改完跑 analyze"); h.On == nil || *h.On || h.Edit || h.Note != "改了文件时（*.dart）" {
		t.Fatalf("ide hook %+v", h)
	}
	if a := byName(items, Steering, "骑牛记"); a.Path != "huiying/AGENTS.md" || a.Edit {
		t.Fatalf("AGENTS.md %+v", a)
	}
	if len(items) != 8 {
		t.Fatalf("a project listed twice? %d items", len(items))
	}
	if _, ok := Find(home, nil, Steering+":"+filepath.Join(home, ".bashrc")); ok {
		t.Fatal("a path the scan did not find was found")
	}
}

// 保存：文件被别处改过就不写；JSON 文件必须还是 JSON；写之前留备份；项目里的不能写。开关 MCP 只改 disabled。
func TestSaveAndToggle(t *testing.T) {
	home := t.TempDir()
	backups := filepath.Join(t.TempDir(), "bak")
	proj := filepath.Join(home, "p")
	write(t, filepath.Join(home, ".kiro/steering/a.md"), "# 甲\n")
	write(t, filepath.Join(home, ".kiro/settings/mcp.json"), `{"mcpServers":{"lark":{"command":"lark","env":{"K":"v"}}},"other":1}`)
	write(t, filepath.Join(proj, ".kiro/steering/b.md"), "# 乙\n")
	now := time.Date(2026, 12, 24, 18, 0, 0, 0, time.Local)
	ps := []Project{{Dir: proj, Teams: []string{"T"}}}
	it, _ := Find(home, ps, Steering+":"+filepath.Join(home, ".kiro/steering/a.md"))
	c, err := Read(it)
	if err != nil || c.Text != "# 甲\n" {
		t.Fatalf("read %+v %v", c, err)
	}
	if err := Save(it, "# 甲改\n", "stale", backups, now); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale hash: %v", err)
	}
	if err := Save(it, "# 甲改\n", c.Hash, backups, now); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".kiro/steering/a.md")); string(b) != "# 甲改\n" {
		t.Fatalf("written %q", b)
	}
	baks, _ := os.ReadDir(backups)
	if len(baks) != 1 {
		t.Fatalf("backups %v", baks)
	}
	if b, _ := os.ReadFile(filepath.Join(backups, baks[0].Name())); string(b) != "# 甲\n" {
		t.Fatalf("backup %q", b)
	}

	m, _ := Find(home, ps, MCP+":"+filepath.Join(home, ".kiro/settings/mcp.json")+"#lark")
	mc, _ := Read(m)
	var bad Invalid
	if err := Save(m, "{bad", mc.Hash, backups, now); !errors.As(err, &bad) {
		t.Fatalf("bad json: %v", err)
	}
	if err := Toggle(m, false, backups, now); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Servers map[string]map[string]any `json:"mcpServers"`
		Other   int                       `json:"other"`
	}
	b, _ := os.ReadFile(filepath.Join(home, ".kiro/settings/mcp.json"))
	if json.Unmarshal(b, &doc) != nil || doc.Servers["lark"]["disabled"] != true || doc.Servers["lark"]["command"] != "lark" || doc.Other != 1 {
		t.Fatalf("toggled %s", b)
	}
	m, _ = Find(home, ps, m.ID)
	if m.On == nil || *m.On {
		t.Fatalf("after toggle %+v", m)
	}
	if err := Toggle(m, true, backups, now); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".kiro/settings/mcp.json")); strings.Contains(string(b), "disabled") {
		t.Fatalf("on again %s", b)
	}

	pi, _ := Find(home, ps, Steering+":"+filepath.Join(proj, ".kiro/steering/b.md"))
	pc, _ := Read(pi)
	if err := Save(pi, "x", pc.Hash, backups, now); !errors.As(err, &bad) {
		t.Fatalf("project write: %v", err)
	}
	if err := Toggle(it, true, backups, now); !errors.As(err, &bad) {
		t.Fatalf("toggle a steering file: %v", err)
	}
}

// 全局规矩写到 ~/.kiro/steering/agentrelay-rules.md：变了才写，没有了就删；主人自己同名的文件不碰，也不能在配置页改我们写的那份。
func TestSyncRules(t *testing.T) {
	home := t.TempDir()
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.Local)
	rs := []Rule{{Text: "不在生产上建账号", Source: "你在对话里说的", At: at}}
	if st, err := SyncRules(home, rs); err != nil || st != SyncWritten {
		t.Fatalf("first %v %v", st, err)
	}
	b, _ := os.ReadFile(RulesPath(home))
	if !strings.Contains(string(b), "- 不在生产上建账号（你在对话里说的 · 12 月 24 日）") {
		t.Fatalf("file %s", b)
	}
	if st, _ := SyncRules(home, rs); st != SyncSame {
		t.Fatalf("again %v", st)
	}
	it := byName(Scan(home, nil), Steering, "主人在 AgentRelay 里定的全局规矩")
	if !it.Ours || it.Edit {
		t.Fatalf("ours %+v", it)
	}
	if st, _ := SyncRules(home, nil); st != SyncWritten {
		t.Fatalf("none %v", st)
	}
	if _, err := os.Stat(RulesPath(home)); !os.IsNotExist(err) {
		t.Fatal("not removed")
	}
	write(t, RulesPath(home), "# 我自己的\n")
	if st, _ := SyncRules(home, rs); st != SyncTaken {
		t.Fatalf("taken %v", st)
	}
	if b, _ := os.ReadFile(RulesPath(home)); string(b) != "# 我自己的\n" {
		t.Fatalf("owner's file changed: %s", b)
	}
}
