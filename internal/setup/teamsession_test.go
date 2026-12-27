package setup

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/idesessions"
)

// memberIDE reads one Kiro session, k-1, for 进入成员会话.
type memberIDE struct{ fakeIDESessions }

func (i *memberIDE) ConsoleTurns(_ context.Context, id string) (idesessions.ConsoleSession, []idesessions.Turn, error) {
	if id != "k-1" {
		return idesessions.ConsoleSession{}, nil, idesessions.ErrNoSession
	}
	return idesessions.ConsoleSession{ID: id}, []idesessions.Turn{
		{User: "读交接包，按设计稿实现", Last: "录音页做好了 token=ghp_abcdefghijklmnopqrstuvwxyz0123456789。\n\n## 证据\nflutter test 通过"},
	}, nil
}

// 进入成员会话: the member, its latest dispatch and its session's turns
// (screened); a member of another tool says where its session is; an
// unknown member is 404. Reading sends nothing.
func TestMemberSession(t *testing.T) {
	f := newFixture(t)
	f.svc.SetIDE(&memberIDE{})
	now := f.clock.Now().UnixMilli()
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project) VALUES (1, '骑牛记账本', '/p/huiying')`,
		`INSERT INTO team_module (id, team_id, name) VALUES (10, 1, '研发')`,
		`INSERT INTO team_member (id, module_id, name, role, deliverable, prompt, tool, per_task, daily) VALUES (5, 10, 'App', 'dev', '代码', '', 'kiro', 0, 0)`,
		`INSERT INTO team_member (id, module_id, name, role, deliverable, prompt, tool, per_task, daily) VALUES (6, 10, '验收', 'qa', '报告', '', 'codex', 0, 0)`,
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, created_at, updated_at)
			VALUES (3, 1, 10, '鸿蒙录音页', '需求', '', '', 'v1', 'digest', 'local', '', 1, 1, '[]', 'd3', 'running', ?1, ?1)`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (7, 3, 'acceptance', 5, '{}', 1, 'v1', 'waiting_report')`,
		`INSERT INTO team_attempt (id, step_id, n, mode, state, created_at) VALUES (8, 7, 1, 'manual', 'started', ?1)`,
		`INSERT INTO team_run (task_id, attempt_id, member_id, tool, session_id, session_key, write_dir, state, created_at, started_at, last_at, last_step)
			VALUES (3, 8, 5, 'kiro', 'k-1', 'key', '/w', 'sent', ?1, ?1, ?1, '改 module.json5 token=ghp_abcdefghijklmnopqrstuvwxyz0123456789')`,
		`INSERT INTO team_run (task_id, attempt_id, member_id, tool, session_id, session_key, write_dir, state, created_at)
			VALUES (3, 8, 6, 'codex', 'thread-9', 'key2', '/w', 'ended', ?1)`,
		`INSERT INTO team_member (id, module_id, name, role, deliverable, prompt, tool, per_task, daily) VALUES (7, 10, '设计', 'product', '稿', '', 'claude', 0, 0)`,
		`INSERT INTO team_member (id, module_id, name, role, deliverable, prompt, tool, per_task, daily) VALUES (9, 10, '运维', 'custom', '报告', '', 'kiro', 0, 0)`,
		`INSERT INTO team_retro (task_id, team_id, member_id, state, session_id, started_at) VALUES (3, 1, 7, 'done', '5f1e3d0a-ff52-4936-9c3c-6f651f685b92', ?1)`,
		`INSERT INTO team_check (team_id, member_id, kind, due_at, state, session_id, started_at) VALUES (1, 9, 'daily', ?1, 'running', 'k-1', ?1)`,
	} {
		if _, err := f.db.Exec(q, now); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	p := newPage(t, f)
	p.open()
	get := func(id string) (int, MemberSession, []byte) {
		resp, b := p.do(http.MethodGet, teamSessionAPI+"?member="+id, nil)
		var v MemberSession
		json.Unmarshal(b, &v)
		return resp.StatusCode, v, b
	}
	code, v, b := get("5")
	if code != 200 || v.Member.Name != "App" || v.Member.Team != "骑牛记账本" || v.Member.Module != "研发" || v.Session != "k-1" || v.Bound ||
		!v.Running || v.Run == nil || v.Run.Code != "T-3" || v.Run.Title != "鸿蒙录音页" || strings.Contains(v.Run.Step, "ghp_") ||
		len(v.Turns) != 2 || v.Turns[0].Role != "owner" || v.Turns[1].Detail != "flutter test 通过" || strings.Contains(string(b), "ghp_") {
		t.Fatalf("kiro member: %d %s", code, b)
	}
	// Codex and Claude Code members: read from the files the tool keeps
	// (thread-9 is not there yet: said so).
	code, v, b = get("6")
	if code != 200 || v.Running || v.Session != "thread-9" || len(v.Turns) != 0 || !strings.Contains(v.Unread, "读不出") {
		t.Fatalf("codex member, no file: %d %s", code, b)
	}
	thread := filepath.Join(f.home, ".codex", "sessions", "2026", "12", "25", "rollout-2026-12-25T09-00-00-thread-9.jsonl")
	mustDir(t, filepath.Dir(thread))
	os.WriteFile(thread, []byte(`{"type":"session_meta","payload":{"id":"thread-9"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>cwd</environment_context>"}]}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"按任务包测录音页"}]}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"先看看"}]}}
{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"测完了，2 项通过 token=ghp_abcdefghijklmnopqrstuvwxyz0123456789"}}
`), 0o600)
	code, v, b = get("6")
	if code != 200 || len(v.Turns) != 2 || v.Turns[0].Text != "按任务包测录音页" || !strings.HasPrefix(v.Turns[1].Text, "测完了") || strings.Contains(string(b), "ghp_") || v.Unread != "" {
		t.Fatalf("codex member: %d %s", code, b)
	}
	// A retro in a Claude Code session after its last dispatch (none).
	claude := filepath.Join(f.home, ".claude", "projects", "-w", "5f1e3d0a-ff52-4936-9c3c-6f651f685b92.jsonl")
	mustDir(t, filepath.Dir(claude))
	os.WriteFile(claude, []byte(`{"type":"user","message":{"role":"user","content":"写这次复盘"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Read"}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"..."}]}}
{"type":"assistant","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"子任务"}]}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"卡在设计稿审了两轮。"}]}}
`), 0o600)
	code, v, b = get("7")
	if code != 200 || v.Other == nil || v.Other.Kind != "retro" || !strings.Contains(v.Other.Title, "复盘 T-3") || len(v.Turns) != 2 || v.Turns[1].Text != "卡在设计稿审了两轮。" {
		t.Fatalf("claude member's retro: %d %s", code, b)
	}
	// A check running in a Kiro session: shown, and it counts as running.
	code, v, b = get("9")
	if code != 200 || v.Other == nil || v.Other.Kind != "check" || !strings.HasPrefix(v.Other.Title, "每日检查 · ") || !v.Running || v.Session != "k-1" || len(v.Turns) != 2 {
		t.Fatalf("check member: %d %s", code, b)
	}
	if code, _, b = get("404"); code != http.StatusNotFound {
		t.Fatalf("unknown member: %d %s", code, b)
	}
	if resp, _ := p.do(http.MethodPut, teamSessionAPI+"?member=5", map[string]string{}); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("put: %d", resp.StatusCode)
	}

	// 插一句话: kept for its next dispatch and shown as waiting; the same
	// key again is the same aside; an empty one is refused in words.
	post := func(body map[string]any) (int, MemberSession, []byte) {
		resp, b := p.do(http.MethodPost, teamSessionAPI, body)
		var v MemberSession
		json.Unmarshal(b, &v)
		return resp.StatusCode, v, b
	}
	code, v, b = post(map[string]any{"member": 5, "text": "先别等我，识别那块留个接口", "key": "a1"})
	if code != 200 || len(v.Asides) != 1 || v.Asides[0].Text != "先别等我，识别那块留个接口" || v.Asides[0].Run != 0 {
		t.Fatalf("aside: %d %s", code, b)
	}
	if code, v, b = post(map[string]any{"member": 5, "text": "先别等我，识别那块留个接口", "key": "a1"}); code != 200 || len(v.Asides) != 1 {
		t.Fatalf("aside again: %d %s", code, b)
	}
	if code, _, b = post(map[string]any{"member": 5, "text": "  ", "key": "a2"}); code != http.StatusConflict || !strings.Contains(string(b), "先写一句") {
		t.Fatalf("empty aside: %d %s", code, b)
	}
	if code, _, b = post(map[string]any{"member": 5, "text": "x", "key": "a3", "extra": 1}); code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d %s", code, b)
	}
}

// 手机成员会话卡片（⑲）：手上的活、上一步、最近几轮各一行（遮掉密钥）；看全文是
// 最近一轮的全文；找不到成员说清楚。只读。
func TestMemberPhone(t *testing.T) {
	f := newFixture(t)
	f.svc.SetIDE(&memberIDE{})
	now := f.clock.Now().UnixMilli()
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project) VALUES (1, '骑牛记账本', '/p/huiying')`,
		`INSERT INTO team_module (id, team_id, name) VALUES (10, 1, '研发')`,
		`INSERT INTO team_member (id, module_id, name, role, deliverable, prompt, tool, per_task, daily) VALUES (5, 10, 'App', 'dev', '代码', '', 'kiro', 0, 0)`,
		`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, created_at, updated_at)
			VALUES (3, 1, 10, '鸿蒙录音页', '需求', '', '', 'v1', 'digest', 'local', '', 1, 1, '[]', 'd3', 'running', ?1, ?1)`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (7, 3, 'acceptance', 5, '{}', 1, 'v1', 'waiting_report')`,
		`INSERT INTO team_attempt (id, step_id, n, mode, state, created_at) VALUES (8, 7, 1, 'manual', 'started', ?1)`,
		`INSERT INTO team_run (task_id, attempt_id, member_id, tool, session_id, session_key, write_dir, state, created_at, started_at, last_at, last_step)
			VALUES (3, 8, 5, 'kiro', 'k-1', 'key', '/w', 'sent', ?1, ?1, ?1, '打鸿蒙包、装到模拟器')`,
	} {
		if _, err := f.db.Exec(q, now); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	title, text, running, err := f.svc.MemberPhone(t.Context(), 5, false)
	if err != nil || title != "App 的会话" || !running || !strings.Contains(text, "**骑牛记账本 · 研发** · 正在做") || !strings.Contains(text, "**手上的活**：T-3 鸿蒙录音页（正在做）") ||
		!strings.Contains(text, "**上一步**：打鸿蒙包、装到模拟器") || !strings.Contains(text, "· 录音页做好了") || strings.Contains(text, "ghp_") || !strings.Contains(text, "长按这张卡片回复") {
		t.Fatalf("card %q %v %v", text, running, err)
	}
	if _, full, _, _ := f.svc.MemberPhone(t.Context(), 5, true); !strings.Contains(full, "录音页做好了") || strings.Contains(full, "ghp_") || !strings.Contains(full, "看会话") {
		t.Fatalf("full %q", full)
	}
	if _, _, _, err := f.svc.MemberPhone(t.Context(), 404, false); err == nil {
		t.Fatal("unknown member")
	}
}
