package setup

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// 团队页上的「先不管」：和手机按钮一样只认第一次；格式不对的请求不处理。
func TestTeamCheckAPI(t *testing.T) {
	f := newFixture(t)
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project) VALUES (1, '骑牛记运维', '/p/huiying')`,
		`INSERT INTO team_goal (team_id, text, updated_at) VALUES (1, '线上稳定', 0)`,
		`INSERT INTO team_check (id, team_id, member_id, kind, due_at, state, started_at, over) VALUES (5, 1, 0, 'daily', 1, 'done', 1, 1)`,
	} {
		if _, err := f.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	p := newPage(t, f)
	p.open()
	for _, bad := range []map[string]any{{"check": 5, "option": "chk-boom", "key": "k1234567"}, {"check": 0, "option": "chk-skip", "key": "k1234567"}, {"check": 5, "option": "chk-skip", "key": "k"}, {"check": 5, "option": "chk-skip", "key": "k1234567", "x": 1}} {
		if resp, b := p.do(http.MethodPost, teamCheckAPI, bad); resp.StatusCode != 400 {
			t.Errorf("%v: %d %s", bad, resp.StatusCode, b)
		}
	}
	var out map[string]string
	resp, b := p.do(http.MethodPost, teamCheckAPI, map[string]any{"check": 5, "option": "chk-skip", "key": "k1234567"})
	if resp.StatusCode != 200 || json.Unmarshal(b, &out) != nil || !strings.Contains(out["text"], "这次先不管") {
		t.Fatalf("skip %d %s", resp.StatusCode, b)
	}
	resp, b = p.do(http.MethodPost, teamCheckAPI, map[string]any{"check": 5, "option": "chk-dev", "key": "k7654321"})
	if resp.StatusCode != 200 || json.Unmarshal(b, &out) != nil || !strings.Contains(out["text"], "选了先不管") {
		t.Fatalf("dev after skip %d %s", resp.StatusCode, b)
	}
	if f.count(`SELECT COUNT(*) FROM team_task`) != 0 {
		t.Fatal("a need was made")
	}
}
