package card

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/attachments"
	"agentrelay/internal/executor"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// The welcome text of interaction-v4 scene A, word for word.
func TestWelcomeIsSceneA(t *testing.T) {
	want := "绑定好了。我在你 Mac 上的「工作资料」文件夹里帮你干活。\n\n" +
		"AI 直接在这个文件夹里改文件，改动马上生效，没有副本，也不能一键撤回。做完我把改了哪些文件发给你。\n\n" +
		"可以这样说：\n· 把这周的会议记录整理成一页周报\n· 把「报价」里的几张表合成一张，按客户排序\n· 看看合同草稿里有没有前后矛盾的地方\n\n" +
		"发出后 1–2 秒内会出现卡片；没出现，说明 Mac 没开或没联网。想停下，发「停止」。"
	if got := Welcome(Lark, "工作资料", task.KindPlain); got != want {
		t.Fatalf("welcome:\n%s\nwant:\n%s", got, want)
	}
	if got := Welcome(DingTalk, "repo", task.KindGit); !strings.Contains(got, "当前的分支上改") || strings.Contains(got, "放回") {
		t.Fatalf("git welcome:\n%s", got)
	}
}

// 帮助 is scene M's text plus the commands requirements added (R5.9).
func TestHelpHasSceneMAndNewCommands(t *testing.T) {
	ws := &task.WorkspaceInfo{ID: 1, Name: "工作资料", Kind: task.KindPlain}
	got := replyText(scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyHelp, Workspace: ws})
	for _, line := range []string{"直接说要做什么就行，我在「工作资料」里干活。", "· AI 直接改这个文件夹里的文件，改动马上生效",
		"· 装软件、上传到网上、改文件夹以外的东西、丢掉没提交的改动，会先问你", "· 发「停止」：停下最近一件", "· 长按卡片回复：接着改",
		"· 发出后没出卡片：Mac 没开或没联网", "/new", "/ws", "/status", "/list", "/use", "/pause", "/resume"} {
		if !strings.Contains(got, line) {
			t.Errorf("help has no %q:\n%s", line, got)
		}
	}
}

// The test result line: passed, failed with the exit code, or 看不出 when
// the command line's exit code is not the test command's.
func TestTestResultLine(t *testing.T) {
	for exit, want := range map[int]string{0: "go test 通过", 1: "go test 没通过（退出码 1）", executor.ExitUnknown: "go test：看不出结果"} {
		if got := testLine(&testView{Command: "go test", ExitCode: exit}); got != want {
			t.Errorf("exit %d: %q, want %q", exit, got, want)
		}
	}
}

// A decided approval card says who decided when, or why it lapsed, and
// its button is off.
func TestApprovalDecisions(t *testing.T) {
	p := pen{d: larkDialect, loc: time.UTC}
	at := time.Date(2026, 12, 7, 16, 5, 0, 0, time.UTC).UnixMilli()
	for _, c := range []struct {
		state, source, title, body string
	}{
		{"approved", "button", "等你确认", "**已同意，正在继续**\n\n你在 16:05 同意了。"},
		{"declined", "reply", "等你确认", "**已不同意**\n\n你在 16:05 不同意，这一步不做。"},
		{"expired", "timeout", "等你确认", "**已不同意**\n\n当时没回，按不同意处理，这一步没做。"},
		{"expired", "stop", "等你确认", "**已失效**\n\n任务停下了，这个确认已失效。"},
		{"expired", "restart", "等你确认", "**已失效**\n\n后台重启过，这个确认已失效。AI 需要时会重新问你。"},
	} {
		got := p.approval(&approvalView{ApprovalID: 1, Number: 15, State: c.state, Source: c.source, DecidedAtMs: at,
			Summary: "新增依赖（npm install）", RuleID: "ask.dependency"})
		if got.Title != c.title || !strings.Contains(got.Body, c.body) || len(got.Buttons) != 0 || got.Status != "decided" {
			t.Errorf("%s/%s: %q %q %+v", c.state, c.source, got.Title, got.Body, got.Buttons)
		}
	}
}

// replyCases are every text reply kind with the fields it uses.
func replyCases() []scheduler.Reply {
	ws := task.WorkspaceInfo{ID: 1, Name: "工作资料", Kind: task.KindPlain}
	repo := task.WorkspaceInfo{ID: 2, Name: "repo", Kind: task.KindGit, DefaultBranch: "main"}
	app := task.WorkspaceInfo{ID: 3, Name: "app", Kind: task.KindGit, Folders: []task.FolderInfo{
		{RealPath: "/Users/synthetic/api", Kind: task.KindGit}, {RealPath: "/Users/synthetic/web", Kind: task.KindPlain}}}
	st := &task.Status{Workspace: ws, CurrentTask: 12, Tasks: []task.TaskStatus{{Number: 12, State: "running", Queued: 1},
		{Number: 13, State: "waiting_approval"}}, Lines: []task.LineStatus{{Channel: "lark", Executor: task.Kiro, State: "active"},
		{Channel: "dingtalk", Executor: task.Codex, State: "paused", Reason: task.PauseLoginExpired}}}
	return []scheduler.Reply{
		{Kind: scheduler.ReplyHelp, Workspace: &ws},
		{Kind: scheduler.ReplyHelp, Workspace: &repo, Executor: task.Kiro},
		{Kind: scheduler.ReplyUsage, Word: "同意"},
		{Kind: scheduler.ReplyUsage, Word: "#"}, {Kind: scheduler.ReplyUsage, Word: "/use"},
		{Kind: scheduler.ReplyNewNext},
		{Kind: scheduler.ReplyWorkspaces, Workspaces: []task.WorkspaceInfo{ws, repo, app}, Current: 1},
		{Kind: scheduler.ReplyWorkspaceSwitched, Workspace: &repo},
		{Kind: scheduler.ReplyWorkspaceUnknown, Text: "资料", Workspaces: []task.WorkspaceInfo{ws, repo}, Current: 1},
		{Kind: scheduler.ReplyStatus, Status: st},
		{Kind: scheduler.ReplyIntakePaused},
		{Kind: scheduler.ReplyPaused, Changed: true}, {Kind: scheduler.ReplyPaused},
		{Kind: scheduler.ReplyResumed, Changed: true}, {Kind: scheduler.ReplyResumed},
		{Kind: scheduler.ReplyLinePaused, Reason: task.PauseLoginExpired},
		{Kind: scheduler.ReplyLinePaused, Reason: task.PauseDependencyMissing, Executor: task.Kiro},
		{Kind: scheduler.ReplyWorkspaces, Executor: task.Kiro},
		{Kind: scheduler.ReplyKindUnverified, Workspace: &ws, Executor: task.Codex},
		{Kind: scheduler.ReplyWorkspaceRemoved, Number: 9},
		{Kind: scheduler.ReplyNoWorkspace},
		{Kind: scheduler.ReplyNotFound, Number: 30}, {Kind: scheduler.ReplyNotFound},
		{Kind: scheduler.ReplyStopped, Number: 18, Running: []int64{16, 17}},
		{Kind: scheduler.ReplyStopped, Number: 14, CancelledQueued: 2},
		{Kind: scheduler.ReplyNothingToStop}, {Kind: scheduler.ReplyNothingToStop, Number: 12, Running: []int64{16}},
		{Kind: scheduler.ReplyNoApproval, Number: 12},
		{Kind: scheduler.ReplyAlreadyDecided, Number: 15, Decision: task.Approved, Source: task.SourceButton},
		{Kind: scheduler.ReplyAlreadyDecided, Number: 15, Decision: task.Expired, Source: task.SourceTimeout},
		{Kind: scheduler.ReplySessions, Text: "1. repo · 重构支付回调 · 12月7日 10:02"},
		{Kind: scheduler.ReplyUnavailable, Word: "/list"},
		{Kind: scheduler.ReplyFilesNotReceived, Number: 12, Files: []attachments.Refusal{{Name: "合同.pdf", Kind: "file", Reason: attachments.ReasonTooLarge}}},
		{Kind: scheduler.ReplyWorkspaceMoved, Workspace: &repo}, {Kind: scheduler.ReplyWorkspaceMoved},
		{Kind: scheduler.ReplyNotice, Word: scheduler.NoticeStarted, Text: "AgentRelay 已在这台 Mac 上线。发 /status 看现在的状态。\n后台停之前没做完的 1 个任务已重新排队，接着做。"},
		{Kind: scheduler.ReplyNotice, Word: scheduler.NoticeMissing, Text: "依赖检查：kiro-cli 找不到。"},
		{Kind: scheduler.ReplyNotice, Word: scheduler.NoticeRestored, Text: "依赖已恢复。"},
		{Kind: scheduler.ReplyNotice, Word: scheduler.NoticeDaily, Text: "每日状态：过去 24 小时 3 件事。"},
	}
}

// Every reply kind has a text; the texts the design fixes are exact; all
// of them are kept in testdata/replies-*.txt for review (-update
// rewrites).
func TestReplyTexts(t *testing.T) {
	exact := map[string]string{
		"intake_paused": "已暂停接单，发 /resume 恢复",
		"line_paused":   "AI 助手的登录过期了，还没恢复，这条也处理不了。回到电脑后双击 AgentRelay.app，按页面提示处理。",
		"stopped":       "好，#18 已停下。已做的改动留在工作区，没有推送。\n还在做：#16、#17。",
		"not_found":     "这里没有 #30。发 /status 看看现在在做的事。",
	}
	for _, b := range []int64{1, 2} {
		var all strings.Builder
		seen := map[string]bool{}
		for _, r := range replyCases() {
			r.Chat = chatFor(b)
			got := replyText(r)
			if got == "" {
				t.Errorf("%s: no text", r.Kind)
			}
			if want, ok := exact[string(r.Kind)]; ok && !seen[string(r.Kind)] && b == 1 && got != want {
				t.Errorf("%s: %q, want %q", r.Kind, got, want)
			}
			seen[string(r.Kind)] = true
			fmt.Fprintf(&all, "## %s\n%s\n\n", r.Kind, got)
		}
		path := filepath.Join("testdata", "replies-"+string(chatFor(b).Channel)+".txt")
		if *update {
			if err := os.WriteFile(path, []byte(all.String()), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if all.String() != string(want) {
			t.Errorf("replies differ from %s:\n%s", path, all.String())
		}
	}
}

// /status names only the chat's own line, and replies name its executor
// (R5.12): a Lark chat on Kiro hears nothing of the DingTalk Codex line.
func TestStatusOnlyThisLine(t *testing.T) {
	st := &task.Status{Workspace: task.WorkspaceInfo{ID: 1, Name: "huiying", Kind: task.KindGit},
		Lines: []task.LineStatus{{Channel: "dingtalk", Executor: task.Codex, State: "active"},
			{Channel: "lark", Executor: task.Kiro, State: "paused", Reason: task.PauseLoginExpired}}}
	lark := replyText(scheduler.Reply{Kind: scheduler.ReplyStatus, Status: st, Chat: scheduler.Chat{Channel: Lark}})
	if strings.Contains(lark, "钉钉") || strings.Contains(lark, "Codex") || !strings.Contains(lark, "线路：Lark · Kiro 暂停（Kiro 的登录过期了）") {
		t.Errorf("lark /status:\n%s", lark)
	}
	ding := replyText(scheduler.Reply{Kind: scheduler.ReplyStatus, Status: st, Chat: scheduler.Chat{Channel: DingTalk}})
	if strings.Contains(ding, "Lark") || strings.Contains(ding, "Kiro") || !strings.Contains(ding, "线路：钉钉 · Codex 正常") {
		t.Errorf("dingtalk /status:\n%s", ding)
	}
	help := replyText(scheduler.Reply{Kind: scheduler.ReplyHelp, Executor: task.Kiro, Chat: scheduler.Chat{Channel: Lark},
		Workspace: &st.Workspace})
	if strings.Contains(help, "AI") || !strings.Contains(help, "Kiro 直接在当前分支上改") {
		t.Errorf("help:\n%s", help)
	}
}

// The offline note says the gap in the card's time zone: the times alone
// within a day, with the dates across days; a broken one is not shown.
func TestOfflineNoteText(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(day, h, m int) int64 { return time.Date(2026, 12, day, h, m, 0, 0, loc).UnixMilli() }
	for in, want := range map[string]string{
		fmt.Sprintf("%s%d-%d", scheduler.NoteOfflinePrefix, at(16, 6, 53), at(16, 7, 25)): "这台 Mac 06:53 → 07:25 离线了约 32 分钟（睡眠或后台停过），这段时间发的消息可能没收到，没回复的话重发一次。",
		fmt.Sprintf("%s%d-%d", scheduler.NoteOfflinePrefix, at(15, 22, 10), at(16, 9, 0)): "这台 Mac 12-15 22:10 → 12-16 09:00 离线了约 10 小时 50 分钟（睡眠或后台停过），这段时间发的消息可能没收到，没回复的话重发一次。",
		scheduler.NoteOfflinePrefix + "x-1":                                               "",
		fmt.Sprintf("%s%d-%d", scheduler.NoteOfflinePrefix, at(16, 7, 25), at(16, 6, 53)): "",
	} {
		if got := noteTextAt(in, loc); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// The handoff notes carry the context usage; anything else after the
// prefix is not shown.
func TestHandoffNoteTexts(t *testing.T) {
	for in, want := range map[string]string{
		scheduler.NoteHandoffPrefix + "62":       "上下文到了 62%，先让原会话写交接说明，再换到新会话接着做。",
		scheduler.NoteHandoffDonePrefix + "62":   "上下文到了 62%，已换到新会话接着做；原会话还在会话列表里。",
		scheduler.NoteHandoffFailedPrefix + "62": "上下文到了 62%，交接没成功，仍在原会话里做。",
		scheduler.NoteHandoffPrefix + "x<b>":     "",
		scheduler.NoteResumeLost:                 "原会话无法恢复，已重新开始。",
	} {
		if got := noteText(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
