package setup

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/idesessions"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// chatConsole is a backend that takes console messages.
type chatConsole struct {
	fakeConsole
	sent []scheduler.ConsoleMessage
	f    *fixture
}

// RoundSteps: round 62 is running with these steps (the scheduler's).
func (c *chatConsole) RoundSteps(id int64) ([]string, int) {
	if id != 62 {
		return nil, 0
	}
	return []string{"读代码", "跑测试 token=ghp_abcdefghijklmnopqrstuvwxyz0123456789AB", "改好了\n第二行"}, 7
}

func (c *chatConsole) SendConsole(ctx context.Context, bind int64, m scheduler.ConsoleMessage) (scheduler.ConsoleSent, error) {
	c.mu.Lock()
	c.sent = append(c.sent, m)
	c.mu.Unlock()
	if m.Text == "暂停" {
		return scheduler.ConsoleSent{}, scheduler.ConsoleRefused("已暂停接活，这条没有做。")
	}
	return scheduler.ConsoleSent{TaskID: 77, Number: 7}, nil
}

// fakeIDESessions has one Kiro IDE session.
type fakeIDESessions struct{ used []string }

func (i *fakeIDESessions) ConsoleSessions(context.Context) ([]idesessions.ConsoleSession, error) {
	return []idesessions.ConsoleSession{{ID: "s-1", Title: "排查登录\n第二行", WorkspaceID: 1, Workspace: "my-app", Updated: time.UnixMilli(5)}}, nil
}
func (i *fakeIDESessions) ConsoleTurns(_ context.Context, id string) (idesessions.ConsoleSession, []idesessions.Turn, error) {
	if id != "s-1" {
		return idesessions.ConsoleSession{}, nil, idesessions.ErrNoSession
	}
	return idesessions.ConsoleSession{ID: id, Title: "排查登录"}, []idesessions.Turn{{User: "为什么登录失败", Last: "token 过期了。\n\n## 证据\n日志第 3 行"}}, nil
}
func (i *fakeIDESessions) ConsoleUse(_ context.Context, _ int64, id, _ string) (int64, string, error) {
	i.used = append(i.used, id)
	return 900, "", nil
}

func TestSplitAnswer(t *testing.T) {
	for _, c := range []struct{ in, text, detail string }{
		{"结论。\n\n## 证据\n步骤", "结论。", "步骤"},
		{"结论。\n\n**证据**：\n步骤", "结论。", "步骤"},
		{"只有结论", "只有结论", ""},
		{"## 证据\n全是证据", "## 证据\n全是证据", ""},
	} {
		if text, detail := splitAnswer(c.in); text != c.text || detail != c.detail {
			t.Errorf("%q: %q %q", c.in, text, detail)
		}
	}
}

// 对话's list, an open conversation and sending, over the page's session.
func TestConsoleChats(t *testing.T) {
	f := newFixture(t)
	f.activeLine()
	cc := &chatConsole{f: f}
	f.svc.SetConsole(cc)
	ide := &fakeIDESessions{}
	f.svc.SetIDE(ide)
	var bind, ws int64
	f.db.QueryRow(`SELECT id FROM binding LIMIT 1`).Scan(&bind)
	f.db.QueryRow(`SELECT id FROM workspace LIMIT 1`).Scan(&ws)
	now := f.clock.Now().UnixMilli()
	for _, q := range []string{
		`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source, last_activity_at, created_at)
			VALUES (60, 60, 'lark', ?1, 1, 'kiro', 1, ?2, 'message', ?3, ?3)`,
		`INSERT INTO round (id, task_id, kind, state, created_at, ended_at) VALUES (61, 60, 'initial', 'done', ?3, ?3)`,
		`INSERT INTO card (channel, kind, task_id, chat_id, content, updated_at) VALUES ('lark', 'task', 60, 'c', '{"v":1,"task":{"round_id":61,"title":"旧的标题","state":"done","result_card":2}}', ?3)`,
		// The answer of a round that ended is in its result message, not its task card.
		`INSERT INTO card (channel, kind, task_id, chat_id, content, updated_at) VALUES ('lark', 'reminder', 60, 'c', '{"v":1,"task":{"round_id":61,"title":"旧的标题","first":"旧的结论","state":"done"}}', ?3)`,
		`INSERT INTO round (id, task_id, kind, state, created_at) VALUES (62, 60, 'follow_up', 'running', ?3)`,
	} {
		if _, err := f.db.Exec(q, bind, ws, now); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := f.tasks.AddOwnerMessage(context.Background(), 60, 62, task.ConvConsole, "接着改 token=ghp_abcdefghijklmnopqrstuvwxyz0123456789"); err != nil {
		t.Fatal(err)
	}
	p := newPage(t, f)
	p.open()

	var l ChatList
	resp, b := p.do(http.MethodGet, chatAPI, nil)
	if resp.StatusCode != 200 || json.Unmarshal(b, &l) != nil {
		t.Fatalf("list: %d %s", resp.StatusCode, b)
	}
	if len(l.Chats) != 1 || l.Chats[0].Title != "旧的标题" || l.Chats[0].State != "running" || !l.CanSend || len(l.Places) == 0 ||
		len(l.Sessions) != 1 || l.Sessions[0].Title != "排查登录" {
		t.Fatalf("list %s", b)
	}

	var v ChatView
	resp, b = p.do(http.MethodGet, chatAPI+"?task=60", nil)
	if resp.StatusCode != 200 || json.Unmarshal(b, &v) != nil {
		t.Fatalf("view: %d %s", resp.StatusCode, b)
	}
	if len(v.Messages) != 3 || !v.Messages[0].Earlier || v.Messages[1].Text != "旧的结论" || strings.Contains(v.Messages[2].Text, "ghp_") ||
		v.Live == nil || v.Live.State != "running" || v.Live.StepCount != 7 || len(v.Live.Steps) != 3 ||
		strings.Contains(v.Live.Steps[1], "ghp_") || v.Live.Steps[2] != "改好了" {
		t.Fatalf("view %s", b)
	}

	var iv IDEView
	resp, b = p.do(http.MethodGet, chatAPI+"?session=s-1", nil)
	if resp.StatusCode != 200 || json.Unmarshal(b, &iv) != nil || len(iv.Turns) != 2 || iv.Turns[1].Text != "token 过期了。" || iv.Turns[1].Detail != "日志第 3 行" {
		t.Fatalf("IDE view: %d %s", resp.StatusCode, b)
	}
	if resp, _ := p.do(http.MethodGet, chatAPI+"?session=gone", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a gone session: %d", resp.StatusCode)
	}

	send := func(body map[string]any) (int, map[string]any) {
		resp, b := p.do(http.MethodPost, chatAPI, body)
		var out map[string]any
		json.Unmarshal(b, &out)
		return resp.StatusCode, out
	}
	code, out := send(map[string]any{"key": "a", "workspace_id": ws, "text": " 看看日志 ",
		"files": []map[string]string{{"name": "截图.png", "kind": "image", "data": base64.StdEncoding.EncodeToString([]byte("png"))}}})
	if code != 200 || out["task_id"].(float64) != 77 {
		t.Fatalf("send: %d %v", code, out)
	}
	m := cc.sent[0]
	if m.Text != "看看日志" || m.WorkspaceID != ws || len(m.Files) != 1 || string(m.Files[0].Data) != "png" || m.Files[0].Kind != "image" {
		t.Fatalf("sent %+v", m)
	}
	if code, out := send(map[string]any{"key": "b", "text": "暂停"}); code != http.StatusConflict || !strings.Contains(out["error"].(string), "暂停") {
		t.Fatalf("refused: %d %v", code, out)
	}
	// An IDE session: taken over first, then the message continues it.
	if code, _ := send(map[string]any{"key": "c", "session": "s-1", "text": "接着查"}); code != 200 || len(ide.used) != 1 || cc.sent[len(cc.sent)-1].TaskID != 900 {
		t.Fatalf("IDE send: %d %v %+v", code, ide.used, cc.sent)
	}
	if code, _ := send(map[string]any{"text": "没有 key"}); code != http.StatusConflict {
		t.Fatalf("no key: %d", code)
	}
	// Writes need the page's anti-forgery token, as every other.
	if resp, _ := p.do(http.MethodPost, chatAPI, map[string]any{"key": "d", "text": "x"}, withCSRF("")); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("no CSRF: %d", resp.StatusCode)
	}
}

// chatWait: the list says what a conversation waits on the owner for.
func TestChatWait(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	cases := map[string]string{"needs_owner": "要你回到电脑前", "waiting_approval": "要你点头", "done": "", "running": ""}
	for state, want := range cases {
		if got := f.svc.chatWait(ctx, task.Conversation{TaskID: 404, State: state}); got != want {
			t.Errorf("%s: %q, want %q", state, got, want)
		}
	}
}
