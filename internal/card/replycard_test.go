package card

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/card/lark"
	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// replyCardCases are the replies of replyCases plus the shapes only the
// cards have: a /list in one workspace and in two, a /status with the
// chat's line paused, a stale /ws button.
func replyCardCases() []scheduler.Reply {
	ws := task.WorkspaceInfo{ID: 1, Name: "huiying", Kind: task.KindGit}
	paused := &task.Status{Workspace: ws, IntakePaused: true, Lines: []task.LineStatus{
		{Channel: "lark", Executor: task.Kiro, State: "paused", Reason: task.PauseLoginExpired},
		{Channel: "dingtalk", Executor: task.Codex, State: "active"}}}
	one := &scheduler.SessionList{Executor: "Kiro", Text: "（文本版）", Items: []scheduler.SessionItem{
		{N: 1, ID: "sess-1", Title: "询问版本更新内容缺失", Workspace: "huiying", When: "今天 02:54", Current: true, IDEOpen: true, From: "Lark"},
		{N: 2, ID: "sess-2", Title: "排查 *收盘日报* 盈亏不一致问题 #3", Workspace: "huiying", When: "12-05 14:49"}}}
	two := &scheduler.SessionList{Executor: "Kiro", Text: "（文本版）", Items: []scheduler.SessionItem{
		{N: 1, ID: "sess-1", Title: "询问版本更新内容缺失", Workspace: "huiying", When: "今天 02:54"},
		{N: 2, ID: "sess-3", Title: "整理周报", Workspace: "notes", When: "昨天 18:58"}}}
	out := replyCases()
	return append(out,
		scheduler.Reply{Kind: scheduler.ReplyStatus, Status: paused},
		scheduler.Reply{Kind: scheduler.ReplySessions, Sessions: one},
		scheduler.Reply{Kind: scheduler.ReplySessions, Sessions: two},
		scheduler.Reply{Kind: scheduler.ReplySessions, Sessions: &scheduler.SessionList{Executor: "Kiro", Text: "已添加的工作区里还没有 Kiro 会话。"}},
		scheduler.Reply{Kind: scheduler.ReplyWorkspaceUnknown, Workspaces: []task.WorkspaceInfo{ws}, Current: 1},
	)
}

// Every command reply on Lark is a card (design「卡片」指令回复); the
// cards are kept in testdata/lark/replies/ for review (-update rewrites).
func TestLarkReplyCards(t *testing.T) {
	dir := filepath.Join("testdata", "lark", "replies")
	if *update {
		os.RemoveAll(dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i, r := range replyCardCases() {
		r.Chat = chatFor(1)
		c, ok := replyCard(r, same)
		if !ok {
			t.Errorf("%s: no card", r.Kind)
			continue
		}
		if c.Title == "" || c.Body == "" && len(c.Rows) == 0 {
			t.Errorf("%s: empty card %+v", r.Kind, c)
		}
		raw, err := lark.Card(c)
		if err != nil {
			t.Fatalf("%s: %v", r.Kind, err)
		}
		var pretty bytes.Buffer
		json.Indent(&pretty, raw, "", "  ")
		pretty.WriteByte('\n')
		path := filepath.Join(dir, fmt.Sprintf("%02d-%s.json", i+1, r.Kind))
		if *update {
			if err := os.WriteFile(path, pretty.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(pretty.Bytes(), want) {
			t.Errorf("%s differs:\n%s", path, pretty.String())
		}
	}
}

// The /status card names only the chat's line (R5.12); /list rows carry
// the session IDs, the subtitle the one workspace; /ws gives every
// workspace but the current one a 切换.
func TestLarkReplyCardContent(t *testing.T) {
	cs := replyCardCases()
	for i := range cs {
		cs[i].Chat = chatFor(1)
	}
	n := len(cs)
	status, _ := replyCard(cs[n-5], same)
	if s := decode(status.Body); strings.Contains(s, "钉钉") || strings.Contains(s, "Codex") ||
		!strings.Contains(s, "Lark · Kiro") || !strings.Contains(s, "Kiro 的登录过期了") || status.Status != replyInfo {
		t.Errorf("status card %+v", status)
	}
	one, _ := replyCard(cs[n-4], same)
	if one.Title != "会话列表" || one.Subtitle != "huiying" || len(one.Rows) != 2 ||
		one.Rows[1].Button == nil || one.Rows[1].Button.Callback != (im.Callback{Object: im.CallbackSession, ID: "sess-2"}) ||
		strings.Contains(one.Rows[0].Note, "huiying") || !strings.Contains(decode(one.Rows[1].Text), "*收盘日报*") ||
		decode(one.Rows[0].Note) != "IDE 开着 · Lark · 今天 02:54" || decode(one.Rows[1].Note) != "12-05 14:49" ||
		!strings.HasSuffix(one.Rows[0].Text, " <font color='green'>当前</font>") || strings.Contains(one.Rows[1].Text, "当前") {
		t.Errorf("one-workspace list %+v", one)
	}
	two, _ := replyCard(cs[n-3], same)
	if two.Subtitle != "" || !strings.Contains(two.Rows[1].Note, "notes") || two.Footer != "也可以发 /use 编号；原来的会话记录不会被改动" {
		t.Errorf("two-workspace list %+v", two)
	}
	var wsReply scheduler.Reply
	for _, r := range cs {
		if r.Kind == scheduler.ReplyWorkspaces && len(r.Workspaces) > 0 {
			wsReply = r
		}
	}
	list, _ := replyCard(wsReply, same)
	for _, row := range list.Rows {
		current := strings.HasPrefix(row.Text, "**1. ")
		if current != (row.Button == nil) {
			t.Errorf("/ws row %+v", row)
		}
		if row.Button != nil && row.Button.Callback.Object != im.CallbackWorkspace {
			t.Errorf("/ws button %+v", row.Button)
		}
	}
}

// On Lark a command reply goes out as one card under the owner's message,
// retried with its key; on DingTalk as text; a card over one page goes
// out as text pages.
func TestLarkReplySentAsCard(t *testing.T) {
	f := newFixture(t)
	f.outs[Lark].fail = func(c call, attempt int) error {
		if c.op == "send_card" && attempt == 1 {
			return unsureErr{}
		}
		return nil
	}
	st := &task.Status{Workspace: task.WorkspaceInfo{ID: 1, Name: "huiying", Kind: task.KindGit},
		Lines: []task.LineStatus{{Channel: "lark", Executor: task.Kiro, State: "active"}, {Channel: "dingtalk", Executor: task.Codex, State: "active"}}}
	f.notify(scheduler.Reply{Chat: chatFor(1), ReplyTo: "om_owner", Kind: scheduler.ReplyStatus, Status: st},
		scheduler.Reply{Chat: chatFor(2), ReplyTo: "ding_owner", Kind: scheduler.ReplyStatus, Status: st})
	f.advance(10*time.Second, 500*time.Millisecond)
	calls := f.outs[Lark].snapshot()
	if len(calls) != 2 || calls[0].op != "send_card" || calls[1].op != "send_card" || calls[0].key == "" ||
		calls[0].key != calls[1].key || calls[1].replyTo != "om_owner" || calls[1].card.Title != "当前状态" {
		t.Fatalf("lark calls %+v", calls)
	}
	if n := f.count(`SELECT COUNT(*) FROM card`); n != 0 {
		t.Errorf("%d reply cards registered", n)
	}
	ding := f.outs[DingTalk].ok()
	if len(ding) != 1 || ding[0].op != "send_text" || !strings.Contains(ding[0].text, "线路：钉钉 · Codex") || strings.Contains(ding[0].text, "Lark") {
		t.Fatalf("dingtalk calls %+v", ding)
	}
	f.notify(scheduler.Reply{Chat: chatFor(1), ReplyTo: "om_owner", Kind: scheduler.ReplySessions,
		Text: strings.Repeat("很长的回复。", 1000)})
	f.advance(10*time.Second, 500*time.Millisecond)
	var texts int
	for _, c := range f.outs[Lark].ok() {
		if c.op == "send_text" {
			texts++
		}
	}
	if texts < 2 {
		t.Errorf("an over-long reply went out as %d text pages", texts)
	}
}
