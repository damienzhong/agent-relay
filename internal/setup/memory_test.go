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
