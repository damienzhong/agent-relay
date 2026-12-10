package card

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/scheduler"
)

// An unknown "/" word gets a red card with the help text (kiro-bridge); the
// paused intake reply is grey; the /use usage is a red card naming /list.
func TestCommandCardColorsAndTitles(t *testing.T) {
	same := func(s string) string { return s }
	r := scheduler.Reply{Chat: scheduler.Chat{Channel: Lark, ChatID: "chat-a"}, Kind: scheduler.ReplyUnknown, Word: "/xxx"}
	c, ok := replyCard(r, same)
	if !ok || c.Title != "不认识的命令" || c.Status != replyError || !strings.Contains(decode(c.Body), "/new") {
		t.Errorf("unknown command card %+v", c)
	}
	r = scheduler.Reply{Chat: scheduler.Chat{Channel: Lark, ChatID: "chat-a"}, Kind: scheduler.ReplyIntakePaused}
	if c, _ := replyCard(r, same); c.Status != replyQuiet {
		t.Errorf("paused reply status %q, want grey", c.Status)
	}
	r = scheduler.Reply{Chat: scheduler.Chat{Channel: Lark, ChatID: "chat-a"}, Kind: scheduler.ReplyUsage, Word: "/use"}
	if c, _ := replyCard(r, same); c.Title != "编号不对" || c.Status != replyError || !strings.Contains(decode(c.Body), "/list") {
		t.Errorf("/use usage card %+v", c)
	}
}

// A notice keeps its **bold** labels and escapes the rest; the daily status
// is red while a dependency is missing (kiro-bridge).
func TestNoticeBoldAndDailyColor(t *testing.T) {
	bracket := func(s string) string {
		if s == "" {
			return ""
		}
		return "[" + s + "]"
	}
	if got := noticeBody("**任务**：2 个 *x*\n**依赖**：缺 Lark", bracket); got != "**[任务]**[：2 个 *x*]\n**[依赖]**[：缺 Lark]" {
		t.Errorf("noticeBody = %q", got)
	}
	same := func(s string) string { return s }
	c, _ := replyCard(scheduler.Reply{Chat: scheduler.Chat{Channel: Lark, ChatID: "chat-a"}, Kind: scheduler.ReplyNotice,
		Word: scheduler.NoticeDailyMissing, Text: "**依赖**：缺 Lark"}, same)
	if c.Title != "每日状态" || c.Status != replyError {
		t.Errorf("daily status with a missing dependency: %q %q", c.Title, c.Status)
	}
}

// The IDE push's footer shows the session's model, or a dash when unknown
// (kiro-bridge: IDE · workspace · session title · model).
func TestIDEFooterShowsTheModel(t *testing.T) {
	p := pen{d: larkDialect, loc: time.UTC}
	with := p.notice(&noticeView{Title: "修登录页", Text: "好了", Page: 1, Pages: 1, Workspace: "kiro-default-workspace", Model: "claude-opus-5.5"})
	without := p.notice(&noticeView{Title: "修登录页", Text: "好了", Page: 1, Pages: 1, Workspace: "kiro-default-workspace"})
	if !strings.HasSuffix(with.Footer, "· claude-opus-5.5") || !strings.HasSuffix(without.Footer, "· -") {
		t.Errorf("footers %q / %q", with.Footer, without.Footer)
	}
}
