package card

import (
	"strings"
	"testing"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// An IDE push to a group has no 在这个会话里继续: only the owner's private
// chat takes it.
func TestIDENoticeInGroupHasNoButton(t *testing.T) {
	f := newFixture(t)
	p := f.n.pen(Lark, "oc_group")
	if c := p.notice(&noticeView{Title: "修登录页", Text: "好了", Page: 1, Pages: 1, CardID: 9}); len(c.Buttons) != 1 {
		t.Fatalf("private chat: %+v", c.Buttons)
	}
	if c := p.notice(&noticeView{Title: "修登录页", Text: "好了", Page: 1, Pages: 1, CardID: 9, Group: true}); len(c.Buttons) != 0 {
		t.Fatalf("group: %+v", c.Buttons)
	}
}

// The status card ends with the daily status's lines, labels in bold.
func TestStatusCardWithStatusLines(t *testing.T) {
	r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyStatus, Status: &task.Status{}, Text: "**代理**：开着\n**依赖**：都在"}
	c, ok := replyCard(r, func(s string) string { return s })
	if !ok || c.Title != "当前状态" || !strings.HasSuffix(c.Body, "\n**代理**：开着\n**依赖**：都在") {
		t.Fatalf("card %+v", c)
	}
	if s := replyText(r); !strings.HasSuffix(s, "\n代理：开着\n依赖：都在") {
		t.Fatalf("text %q", s)
	}
}
