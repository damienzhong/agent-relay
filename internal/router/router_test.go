package router

import (
	"testing"

	"agentrelay/internal/im"
)

func msg(text string) im.Event { return im.Event{Kind: im.EventMessage, Text: text} }

func button(object, id, round, option string) im.Event {
	return im.Event{Kind: im.EventCallback, Callback: &im.Callback{Object: object, ID: id, Round: round, Option: option}}
}

var (
	taskCard     = &Quote{Kind: QuoteTask, TaskID: 5, RoundID: 9}
	reminderCard = &Quote{Kind: "reminder", TaskID: 5}
	approvalCard = &Quote{Kind: "approval", TaskID: 5, ApprovalID: 3}
	conflictCard = &Quote{Kind: "conflict", TaskID: 5, PutBackID: 4}
	ideCard      = &Quote{Kind: QuoteIDENotice, IDESession: "sess-1"}
	verifyCard   = &Quote{Kind: "verify"}
)

func TestParseTable(t *testing.T) {
	file := im.Event{Kind: im.EventMessage, Attachments: []im.Attachment{{Kind: "image", ResourceKey: "img_1"}}}
	fileWithText := file
	fileWithText.Text = "同意"
	newWithFile := file
	newWithFile.Text = "/new"
	cases := []struct {
		name string
		ev   im.Event
		q    *Quote
		want Action
	}{
		// "/" commands: only the words of the table.
		{"/new", msg("/new"), nil, Action{Kind: NewNext}},
		{"/new content", msg("/new  修一下登录\n第二行"), nil, Action{Kind: NewTask, Text: "修一下登录\n第二行"}},
		{"/New capitalised", msg("/New"), nil, Action{Kind: NewNext}},
		{"/new with an image", newWithFile, nil, Action{Kind: NewTask}},
		{"/news is text", msg("/news"), nil, Action{Kind: Message, Text: "/news"}},
		{"a path is text", msg("/usr/local/bin 下面有什么"), nil, Action{Kind: Message, Text: "/usr/local/bin 下面有什么"}},
		{"/ws", msg("/ws"), nil, Action{Kind: Workspaces}},
		{"/ws name", msg("/ws 工作资料"), nil, Action{Kind: SwitchWorkspace, Text: "工作资料"}},
		{"/list", msg("/list"), nil, Action{Kind: ListSessions}},
		{"/use n", msg("/use 3"), nil, Action{Kind: UseSession, Arg: 3}},
		{"/use #n", msg("/use #3"), nil, Action{Kind: UseSession, Arg: 3}},
		{"/use alone", msg("/use"), nil, Action{Kind: Usage, Word: "/use"}},
		{"/use junk", msg("/use abc"), nil, Action{Kind: Usage, Word: "/use"}},
		{"/status", msg("/status"), nil, Action{Kind: Status}},
		{"/pause", msg("/pause"), nil, Action{Kind: Pause}},
		{"/resume", msg("/resume"), nil, Action{Kind: Resume}},
		{"/help", msg("/help"), nil, Action{Kind: Help}},
		{"帮助", msg(" 帮助 "), nil, Action{Kind: Help}},

		// Command words alone locate nothing: usage (停止 stops the default target).
		{"同意 alone", msg("同意"), nil, Action{Kind: Usage, Word: "同意"}},
		{"不同意 alone", msg("不同意"), nil, Action{Kind: Usage, Word: "不同意"}},
		{"放回 alone", msg("放回"), nil, Action{Kind: Usage, Word: "放回"}},
		{"先不放 alone", msg("先不放"), nil, Action{Kind: Usage, Word: "先不放"}},
		{"撤回 alone", msg("撤回"), nil, Action{Kind: Usage, Word: "撤回"}},
		{"都用 AI 的 alone", msg("都用 AI 的"), nil, Action{Kind: Usage, Word: "都用ai的"}},
		{"都保留我的 alone", msg("都保留我的"), nil, Action{Kind: Usage, Word: "都保留我的"}},
		{"都恢复 alone", msg("都恢复"), nil, Action{Kind: Usage, Word: "都恢复"}},
		{"都保留现在的 alone", msg("都保留现在的"), nil, Action{Kind: Usage, Word: "都保留现在的"}},
		{"同意 on a verify card", msg("同意"), verifyCard, Action{Kind: Usage, Word: "同意"}},
		{"停止 alone", msg("停止"), nil, Action{Kind: Stop, Source: SourceReply, Word: "停止"}},
		{"停止。", msg("停止。"), nil, Action{Kind: Stop, Source: SourceReply, Word: "停止"}},
		{"lone #n", msg("#12"), nil, Action{Kind: Usage, Word: "#"}},

		// Quoted cards.
		{"同意 on the approval card", msg("同意"), approvalCard, Action{Kind: Decide, Approve: true, TaskID: 5, ApprovalID: 3, Source: SourceReply, Word: "同意"}},
		{"不同意 on the approval card", msg("不同意"), approvalCard, Action{Kind: Decide, TaskID: 5, ApprovalID: 3, Source: SourceReply, Word: "不同意"}},
		{"同意 on the task card", msg("同意"), taskCard, Action{Kind: Decide, Approve: true, TaskID: 5, RoundID: 9, Source: SourceReply, Word: "同意"}},
		{"放回 on the task card", msg("放回"), taskCard, Action{Kind: PutBack, TaskID: 5, RoundID: 9, Source: SourceReply, Word: "放回"}},
		{"放回 on a reminder", msg("放回"), reminderCard, Action{Kind: PutBack, TaskID: 5, Source: SourceReply, Word: "放回"}},
		{"先不放 on the task card", msg("先不放"), taskCard, Action{Kind: NotNow, TaskID: 5, RoundID: 9, Source: SourceReply, Word: "先不放"}},
		{"撤回 on the task card", msg("撤回"), taskCard, Action{Kind: Undo, TaskID: 5, RoundID: 9, Source: SourceReply, Word: "撤回"}},
		{"都用 AI 改的 on the conflict card", msg("都用 AI 改的"), conflictCard, Action{Kind: Choose, Choice: ChoiceAI, TaskID: 5, PutBackID: 4, Source: SourceReply, Word: "都用ai改的"}},
		{"都保留现在的 on the conflict card", msg("都保留现在的"), conflictCard, Action{Kind: Choose, Choice: ChoiceMine, TaskID: 5, PutBackID: 4, Source: SourceReply, Word: "都保留现在的"}},
		{"停止 on the task card", msg("停止"), taskCard, Action{Kind: Stop, TaskID: 5, RoundID: 9, Source: SourceReply, Word: "停止"}},
		{"other text on the task card", msg("再加一段下周计划"), taskCard, Action{Kind: Message, TaskID: 5, Text: "再加一段下周计划"}},
		{"other text on a reminder", msg("再加一段"), reminderCard, Action{Kind: Message, TaskID: 5, Text: "再加一段"}},
		{"other text on the approval card", msg("为什么要推送"), approvalCard, Action{Kind: Message, TaskID: 5, Text: "为什么要推送"}},
		{"reply to an IDE push", msg("接着做"), ideCard, Action{Kind: IDEReply, Session: "sess-1", Text: "接着做"}},
		{"停止 on an IDE push", msg("停止"), ideCard, Action{Kind: Stop, Source: SourceReply, Word: "停止"}},
		{"text on a verify card", msg("你好"), verifyCard, Action{Kind: Message, Text: "你好"}},

		// "#n" text fallbacks.
		{"同意 #n", msg("同意 #12"), nil, Action{Kind: Decide, Approve: true, Number: 12, Source: SourceReply, Word: "同意"}},
		{"不同意 #n", msg("不同意#12"), nil, Action{Kind: Decide, Number: 12, Source: SourceReply, Word: "不同意"}},
		{"#n 放回", msg("#12 放回"), nil, Action{Kind: PutBack, Number: 12, Source: SourceReply, Word: "放回"}},
		{"#n 撤回", msg("＃12撤回"), nil, Action{Kind: Undo, Number: 12, Source: SourceReply, Word: "撤回"}},
		{"停止 #n", msg("停止 #12"), nil, Action{Kind: Stop, Number: 12, Source: SourceReply, Word: "停止"}},
		{"#n beats the quote", msg("#12 放回"), taskCard, Action{Kind: PutBack, Number: 12, Source: SourceReply, Word: "放回"}},
		{"#n 都用 AI 的", msg("#12 都用 AI 的"), nil, Action{Kind: Choose, Choice: ChoiceAI, Number: 12, Source: SourceReply, Word: "都用ai的"}},
		{"#n content", msg("#12 再加一段"), nil, Action{Kind: Message, Number: 12, Text: "再加一段"}},
		{"#n glued to ASCII is text", msg("#12abc"), nil, Action{Kind: Message, Text: "#12abc"}},
		{"trailing #n in a sentence is text", msg("修一下 #12"), nil, Action{Kind: Message, Text: "修一下 #12"}},

		// Plain messages and attachments.
		{"text", msg("把会议记录整理成周报"), nil, Action{Kind: Message, Text: "把会议记录整理成周报"}},
		{"command word inside a sentence", msg("停止服务器以后再部署"), nil, Action{Kind: Message, Text: "停止服务器以后再部署"}},
		{"attachment only", file, nil, Action{Kind: Message}},
		{"attachment on the task card", file, taskCard, Action{Kind: Message, TaskID: 5}},
		{"同意 with an attachment is a message", fileWithText, approvalCard, Action{Kind: Message, TaskID: 5, Text: "同意"}},
		{"empty", msg("  "), nil, Action{Kind: Ignore}},

		// Buttons.
		{"approve button", button(im.CallbackApproval, "3", "", im.OptionApprove), nil, Action{Kind: Decide, Approve: true, ApprovalID: 3, Source: SourceButton}},
		{"decline button", button(im.CallbackApproval, "3", "", im.OptionDecline), nil, Action{Kind: Decide, ApprovalID: 3, Source: SourceButton}},
		{"put back button", button(im.CallbackTask, "5", "9", im.OptionPutBack), nil, Action{Kind: PutBack, TaskID: 5, RoundID: 9, Source: SourceButton}},
		{"not now button", button(im.CallbackTask, "5", "9", im.OptionNotNow), nil, Action{Kind: NotNow, TaskID: 5, RoundID: 9, Source: SourceButton}},
		{"put back button without round", button(im.CallbackTask, "5", "", im.OptionPutBack), nil, Action{Kind: Ignore}},
		{"stop button", button(im.CallbackTask, "5", "", im.OptionStop), nil, Action{Kind: Stop, TaskID: 5, Source: SourceButton}},
		{"conflict ai button", button(im.CallbackPutBack, "4", "", im.OptionAI), nil, Action{Kind: Choose, Choice: ChoiceAI, PutBackID: 4, Source: SourceButton}},
		{"conflict mine button", button(im.CallbackPutBack, "4", "", im.OptionMine), nil, Action{Kind: Choose, Choice: ChoiceMine, PutBackID: 4, Source: SourceButton}},
		{"verify button", button(im.CallbackVerify, "v-1", "", ""), nil, Action{Kind: Verify, VerifyID: "v-1"}},
		{"forged id", button(im.CallbackApproval, "3 OR 1", "", im.OptionApprove), nil, Action{Kind: Ignore}},
		{"unknown option", button(im.CallbackApproval, "3", "", "maybe"), nil, Action{Kind: Ignore}},

		// Routing additions (design「入站路由」): white space and a trailing
		// full stop or exclamation mark are ignored, "/" commands ignore
		// case; "#n" conflict choices; 同意/不同意 on the task card; other
		// text on an approval or conflict card continues the task; a lone
		// "#n" gets the usage.
		{"/STATUS", msg("/STATUS"), nil, Action{Kind: Status}},
		{"/Status。", msg(" /Status。 "), nil, Action{Kind: Status}},
		{"/new!", msg("/new!"), nil, Action{Kind: NewNext}},
		{"/new content keeps its full stop", msg("/new 写周报。"), nil, Action{Kind: NewTask, Text: "写周报。"}},
		{"/ws n。", msg("/ws 2。"), nil, Action{Kind: SwitchWorkspace, Text: "2"}},
		{"/USE n！", msg("/USE 3！"), nil, Action{Kind: UseSession, Arg: 3}},
		{"帮助。", msg("帮助。"), nil, Action{Kind: Help}},
		{"同意！ on the approval card", msg(" 同意！ "), approvalCard, Action{Kind: Decide, Approve: true, TaskID: 5, ApprovalID: 3, Source: SourceReply, Word: "同意"}},
		{"不同意。 on the task card", msg("不同意。"), taskCard, Action{Kind: Decide, TaskID: 5, RoundID: 9, Source: SourceReply, Word: "不同意"}},
		{"同意 #n。", msg("同意 #12。"), nil, Action{Kind: Decide, Approve: true, Number: 12, Source: SourceReply, Word: "同意"}},
		{"#n 都保留我的", msg("#12 都保留我的"), nil, Action{Kind: Choose, Choice: ChoiceMine, Number: 12, Source: SourceReply, Word: "都保留我的"}},
		{"#n 都恢复", msg("#12 都恢复！"), nil, Action{Kind: Choose, Choice: ChoiceAI, Number: 12, Source: SourceReply, Word: "都恢复"}},
		{"#n 都保留现在的", msg("＃12都保留现在的"), nil, Action{Kind: Choose, Choice: ChoiceMine, Number: 12, Source: SourceReply, Word: "都保留现在的"}},
		{"都用 AI 的 #n", msg("都用 AI 的 #12"), nil, Action{Kind: Choose, Choice: ChoiceAI, Number: 12, Source: SourceReply, Word: "都用ai的"}},
		{"other text on the conflict card", msg("这两个文件我都改过"), conflictCard, Action{Kind: Message, TaskID: 5, Text: "这两个文件我都改过"}},
		{"lone #n。", msg("#12。"), nil, Action{Kind: Usage, Word: "#"}},
		{"lone full-width #n", msg("＃12"), nil, Action{Kind: Usage, Word: "#"}},
		{"放回 on a page", msg("放回"), &Quote{Kind: "page", TaskID: 5}, Action{Kind: PutBack, TaskID: 5, Source: SourceReply, Word: "放回"}},
		// Menu.
		{"menu list", im.Event{Kind: im.EventMenu, MenuKey: "list"}, nil, Action{Kind: ListSessions}},
		{"menu status", im.Event{Kind: im.EventMenu, MenuKey: "status"}, nil, Action{Kind: Status}},
		{"menu new", im.Event{Kind: im.EventMenu, MenuKey: "new"}, nil, Action{Kind: NewNext}},
		{"menu unknown", im.Event{Kind: im.EventMenu, MenuKey: "other"}, nil, Action{Kind: Ignore}},
	}
	for _, c := range cases {
		if got := Parse(c.ev, c.q); got != c.want {
			t.Errorf("%s:\n got  %+v\n want %+v", c.name, got, c.want)
		}
	}
}
