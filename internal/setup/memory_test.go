package setup

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// 技能与记忆页：加、改、删、采纳、不要都走一个接口，返回整页数据；格式不对的不处理。
func TestMemoryAPI(t *testing.T) {
	f := newFixture(t)
	if _, err := f.db.Exec(`INSERT INTO ai_team (id, name, project) VALUES (1, '骑牛记研发', '/p/huiying')`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO memory (team_id, kind, text, norm, origin, state, why, source, created_at, updated_at) VALUES (1, 'rule', '画稿前先查三端系统控件', 'x', 'inferred', 'proposed', '鸿蒙弹窗改了 4 轮', '复盘 T-3', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	p := newPage(t, f)
	p.open()
	var v MemoryView
	get := func(method string, body any, want int) {
		t.Helper()
		res, b := p.do(method, memoryAPI, body)
		if res.StatusCode != want {
			t.Fatalf("%v: %d %s", body, res.StatusCode, b)
		}
		if want == 200 && json.Unmarshal(b, &v) != nil {
			t.Fatalf("body %s", b)
		}
	}
	get(http.MethodGet, nil, 200)
	if len(v.Memories) != 1 || v.Memories[0].State != "proposed" || len(v.Teams) != 1 || v.Teams[0].Name != "骑牛记研发" {
		t.Fatalf("view %+v", v)
	}
	prop := v.Memories[0].ID
	get(http.MethodPost, map[string]any{"action": "add", "kind": "rule", "team": 0, "text": "不在生产上建账号"}, 200)
	get(http.MethodPost, map[string]any{"action": "add", "kind": "rule", "team": 0, "text": "不在生产上建账号。"}, 409)
	get(http.MethodPost, map[string]any{"action": "add", "kind": "rule", "text": "x", "extra": 1}, 400)
	get(http.MethodPost, map[string]any{"action": "accept", "id": prop}, 200)
	if len(v.Memories) != 2 || v.Memories[0].Origin != "owner" || v.Memories[1].State != "active" || v.Memories[1].Origin != "confirmed" {
		t.Fatalf("after %+v", v.Memories)
	}
	get(http.MethodPost, map[string]any{"action": "forget", "id": v.Memories[0].ID}, 200)
	if len(v.Memories) != 1 || !strings.Contains(v.Memories[0].Text, "三端") {
		t.Fatalf("after forget %+v", v.Memories)
	}
	get(http.MethodDelete, nil, 405)
}

// 从对话里自动记：列出、删一条、清空一个项目、开关；关了再开，中间说的不补读。
func TestAutoMemoryAPI(t *testing.T) {
	f := newFixture(t)
	f.svc.cfg.MemoryPaused = func() []string { return []string{"codex"} }
	conn, err := f.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"PRAGMA foreign_keys = OFF",
		`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source, last_activity_at, created_at) VALUES (901, 912, 'lark', 1, 1, 'codex', 1, 1, 'message', 0, 0)`,
		`INSERT INTO conv_message (id, task_id, role, text, created_at) VALUES (901, 901, 'owner', '以后提交信息都用中文', 0), (902, 901, 'owner', '还没读的', 0)`,
		`INSERT INTO conv_memory (id, folder, text, message_id, created_at, updated_at) VALUES (1, '/p/a', '提交信息用中文', 901, 0, 5), (2, '/p/b', '甲', 901, 0, 5), (3, '/p/b', '乙', 901, 0, 5)`,
		`INSERT INTO conv_memory_cursor (task_id, last_message_id) VALUES (901, 901)`, "PRAGMA foreign_keys = ON"} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err, q)
		}
	}
	conn.Close()
	p := newPage(t, f)
	p.open()
	var v MemoryView
	do := func(body any, want int) {
		t.Helper()
		method := http.MethodPost
		if body == nil {
			method = http.MethodGet
		}
		res, b := p.do(method, memoryAPI, body)
		if res.StatusCode != want {
			t.Fatalf("%v: %d %s", body, res.StatusCode, b)
		}
		if want == 200 {
			v = MemoryView{}
			if err := json.Unmarshal(b, &v); err != nil {
				t.Fatal(err)
			}
		}
	}
	do(nil, 200)
	if a := v.Auto; !a.On || len(a.Items) != 3 || a.Items[0].Number != 912 || a.Items[0].Quote != "以后提交信息都用中文" || len(a.Paused) != 1 || len(v.Memories) != 0 {
		t.Fatalf("%+v", v)
	}
	do(map[string]any{"action": "auto_forget", "id": 1}, 200)
	do(map[string]any{"action": "auto_forget", "id": 1}, 409)
	do(map[string]any{"action": "auto_clear", "folder": "/p/b"}, 200)
	if len(v.Auto.Items) != 0 {
		t.Fatalf("%+v", v.Auto)
	}
	do(map[string]any{"action": "auto", "on": false}, 200)
	if v.Auto.On || len(v.Auto.Paused) != 0 || !f.svc.Settings().NoAutoMemory {
		t.Fatalf("%+v", v.Auto)
	}
	do(map[string]any{"action": "auto", "on": true}, 200)
	var at int
	f.db.QueryRow("SELECT last_message_id FROM conv_memory_cursor WHERE task_id = 901").Scan(&at)
	if !v.Auto.On || at != 902 {
		t.Fatalf("on %v, cursor %d", v.Auto.On, at)
	}
}
