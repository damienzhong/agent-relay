package setup

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/team"
)

// A proposal in a conversation: the panel's teams (a module with product
// and development members only), 确认开工 makes a need for the product
// member with the conversation as its material and marks the conversation
// 交给团队; 就在这里接着聊 sends the round's message again; each only once.
func TestConsolePlan(t *testing.T) {
	f, p, project := teamFixture(t)
	cc := &chatConsole{f: f}
	f.svc.SetConsole(cc)
	handoff := filepath.Join(f.root, ".kiro-out", "plan-handoff")
	mustDir(t, handoff)
	members := []team.Member{
		{Name: "产品", Role: "product", Deliverable: "设计稿", Prompt: "出方案和设计稿", Tool: "kiro"},
		{Name: "研发", Role: "dev", Deliverable: "实现", Prompt: "实现", Tool: "kiro"},
		{Name: "验收", Role: "qa", Deliverable: "验收报告", Prompt: "验收", Tool: "kiro"},
	}
	p.post(t, teamAPI, team.Change{Action: "create", Name: "骑牛记账本", ModuleName: "研发", Project: project, Handoff: handoff, Members: members}, 200)
	ts, _ := team.List(context.Background(), f.db)
	if len(ts) != 1 || len(ts[0].Modules[0].Members) != 3 {
		t.Fatalf("teams %+v", ts)
	}
	tm, mod := ts[0], ts[0].Modules[0]
	choice, ok := f.svc.TeamFor(context.Background(), []string{project})
	if !ok || choice.TeamID != tm.ID || choice.ModuleID != mod.ID || choice.Name != "骑牛记账本 · 研发" {
		t.Fatalf("TeamFor %+v %v", choice, ok)
	}
	if _, ok := f.svc.TeamFor(context.Background(), []string{f.root}); ok {
		t.Fatal("a folder without a team has one")
	}

	var bind, ws int64
	f.db.QueryRow(`SELECT id FROM binding LIMIT 1`).Scan(&bind)
	f.db.QueryRow(`SELECT id FROM workspace LIMIT 1`).Scan(&ws)
	now := f.clock.Now().UnixMilli()
	for _, q := range []string{
		`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source, last_activity_at, created_at)
			VALUES (70, 70, 'lark', ?1, 1, 'kiro', 1, ?2, 'message', ?3, ?3)`,
		`INSERT INTO round (id, task_id, kind, state, created_at, ended_at) VALUES (71, 70, 'initial', 'done', ?3, ?3)`,
		`INSERT INTO round (id, task_id, kind, state, created_at, ended_at) VALUES (72, 70, 'follow_up', 'done', ?3, ?3)`,
		`INSERT INTO conv_message (task_id, round_id, role, source, text, created_at) VALUES (70, 71, 'owner', 'console', '导出的文件名乱码了', ?3)`,
		`INSERT INTO conv_message (task_id, round_id, role, text, state, created_at) VALUES (70, 71, 'ai', '改好了。' || char(10) || char(10) || '## 证据' || char(10) || '细节', 'done', ?3)`,
		`INSERT INTO conv_message (task_id, round_id, role, source, text, created_at) VALUES (70, 72, 'owner', 'console', '安卓也加个分享到微信', ?3)`,
		`INSERT INTO conv_message (task_id, round_id, role, text, state, created_at) VALUES (70, 72, 'ai', '**这个比较大了**：要出方案。', 'done', ?3)`,
		`INSERT INTO conv_plan (task_id, round_id, state, reason, goal, carry, team_id, module_id, created_at, updated_at)
			VALUES (70, 72, 'proposed', '要出方案和设计稿', '安卓导出加分享到微信', '乱码已修好', ?4, ?5, ?3, ?3)`,
	} {
		if _, err := f.db.Exec(q, bind, ws, now, tm.ID, mod.ID); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var v ChatView
	_, b := p.do(http.MethodGet, chatAPI+"?task=70", nil)
	if json.Unmarshal(b, &v) != nil || len(v.Messages) != 4 || v.Messages[3].Plan == nil || len(v.Messages[3].Plan.Choices) != 1 ||
		v.Messages[3].Plan.Choices[0].Module != "研发" || len(v.Messages[3].Plan.Choices[0].Members) != 3 {
		t.Fatalf("view %s", b)
	}

	post := func(body map[string]any) (int, map[string]any) {
		resp, b := p.do(http.MethodPost, planAPI, body)
		var out map[string]any
		json.Unmarshal(b, &out)
		return resp.StatusCode, out
	}
	hand := map[string]any{"key": "abcdefgh12", "task_id": 70, "round_id": 72, "op": "hand", "goal": "安卓和鸿蒙导出加「分享到微信」", "team_id": tm.ID, "module_id": mod.ID}
	if code, out := post(map[string]any{"key": "abcdefgh12", "task_id": 70, "round_id": 72, "op": "hand", "team_id": tm.ID, "module_id": 999}); code != http.StatusConflict {
		t.Fatalf("another module: %d %v", code, out)
	}
	code, out := post(hand)
	if code != 200 || out["work"] != "T-1" {
		t.Fatalf("hand: %d %v", code, out)
	}
	w, err := team.GetWork(context.Background(), f.db, tm.ID, 1, handoff)
	if err != nil || w.SourceKind != "need" || !strings.Contains(w.Goal, "安卓和鸿蒙导出加「分享到微信」") || !strings.Contains(w.Goal, "乱码已修好") || w.Step.Member.Name != "产品" {
		t.Fatalf("need %+v %v", w, err)
	}
	var md []byte
	filepath.WalkDir(filepath.Join(handoff, "agentrelay", "materials"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".md") {
			md, _ = os.ReadFile(path)
		}
		return nil
	})
	if !strings.Contains(string(md), "导出的文件名乱码了") || !strings.Contains(string(md), "改好了。") || strings.Contains(string(md), "细节") || strings.Contains(string(md), "这个比较大了") {
		t.Fatalf("conversation file %q", md)
	}
	if code, _ := post(hand); code != http.StatusConflict {
		t.Fatalf("handed twice: %d", code)
	}
	var l ChatList
	_, b = p.do(http.MethodGet, chatAPI, nil)
	if json.Unmarshal(b, &l) != nil || len(l.Chats) == 0 || l.Chats[0].Handed != "T-1" {
		t.Fatalf("list %s", b)
	}

	// 就在这里接着聊 on another proposal: the round's message goes again.
	f.db.Exec(`INSERT INTO round (id, task_id, kind, state, created_at, ended_at) VALUES (73, 70, 'follow_up', 'done', ?, ?)`, now, now)
	f.db.Exec(`INSERT INTO conv_message (task_id, round_id, role, source, text, created_at) VALUES (70, 73, 'owner', 'console', '再做个导出到网盘', ?)`, now)
	f.db.Exec(`INSERT INTO conv_plan (task_id, round_id, state, reason, goal, created_at, updated_at) VALUES (70, 73, 'proposed', 'r', 'g', ?, ?)`, now, now)
	if code, out := post(map[string]any{"key": "keepkeep01", "task_id": 70, "round_id": 73, "op": "keep"}); code != 200 {
		t.Fatalf("keep: %d %v", code, out)
	}
	last := cc.sent[len(cc.sent)-1]
	if last.TaskID != 70 || last.Text != "再做个导出到网盘" {
		t.Fatalf("kept message %+v", last)
	}
	if settled, _ := f.tasks.Settled(context.Background(), 70); !settled {
		t.Fatal("not settled")
	}
}
