package card

import (
	"strings"
	"testing"

	"agentrelay/internal/card/lark"
	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
)

// A need's design card (P2.3.2): the three buttons name the version (an
// old card's tap is told apart), 批准并生成指令 when the team works in the
// IDE only, no buttons for questions answered on the computer; the values
// go to Lark and back.
func TestTeamDesignButtons(t *testing.T) {
	for _, c := range []struct {
		count   int
		title   string
		buttons string
		options string
	}{
		{2 * scheduler.TeamDesignStep, "请审核设计稿", "查看设计稿|提出修改|批准设计并开发", "design-v2|revise-v2|approve-v2"},
		{3*scheduler.TeamDesignStep | scheduler.TeamManual, "请审核设计稿", "查看设计稿|提出修改|批准并生成指令", "design-v3|revise-v3|approve-v3"},
		{1*scheduler.TeamDesignStep | scheduler.TeamQuestion, "有问题等你决定", "", ""},
		{4*scheduler.TeamDesignStep | scheduler.TeamPlan, "方案等你审核", "看方案要点|提出修改|批准方案", "design-v4|revise-v4|approve-v4"},
	} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamDesign, Reason: "轻舟账本 / T-19 · 邀请家人一起记账",
			Text: "**第 2 版设计稿**\n仅限第 2 版，不含推送、合并或发布。", Number: 19, Count: c.count}
		card, ok := replyCard(r, func(s string) string { return s })
		var texts, opts []string
		for _, b := range card.Buttons {
			texts, opts = append(texts, b.Text), append(opts, b.Callback.Option)
			v, err := lark.Value(b.Callback)
			if err != nil {
				t.Fatalf("value of %q: %v", b.Text, err)
			}
			raw := map[string]any{}
			for k, x := range v {
				raw[k] = x
			}
			if back, err := lark.ParseValue(raw); err != nil || back != b.Callback || back.ID != "19" || back.Object != im.CallbackTeam {
				t.Fatalf("round trip of %q: %+v %v", b.Text, back, err)
			}
		}
		if !ok || card.Title != c.title || strings.Join(texts, "|") != c.buttons || strings.Join(opts, "|") != c.options || !strings.Contains(card.Body, "轻舟账本 / T-19") {
			t.Fatalf("count %d: card %+v", c.count, card)
		}
	}
	for _, bad := range []string{"approve", "approve-v0", "approve-v", "merge-v2", "approve-v2x"} {
		if im.TeamOption(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A need's product card (P2.3.3): the buttons name the product version,
// 通过体验 says the version; none when the version cannot be passed.
func TestTeamProductButtons(t *testing.T) {
	for _, c := range []struct {
		count   int
		buttons string
		options string
	}{
		{2 * scheduler.TeamDesignStep, "查看成品|反馈修改|通过体验，交给测试 v2", "preview-v2|feedback-v2|pass-v2"},
		{1*scheduler.TeamDesignStep | scheduler.TeamManual, "查看成品|反馈修改|通过并生成测试指令 v1", "preview-v1|feedback-v1|pass-v1"},
		{3*scheduler.TeamDesignStep | scheduler.TeamNoPass, "查看成品|反馈修改", "preview-v3|feedback-v3"},
		{2*scheduler.TeamDesignStep | scheduler.TeamSolo, "查看成品|反馈修改|看过了，同意合进 main v2", "preview-v2|feedback-v2|pass-v2"},
	} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamProduct, Reason: "轻舟账本 / T-19 · 邀请家人一起记账",
			Text: "**成品第 2 版**\n仅送测第 2 版，不含发布授权。", Number: 19, Count: c.count}
		card, ok := replyCard(r, func(s string) string { return s })
		var texts, opts []string
		for _, b := range card.Buttons {
			texts, opts = append(texts, b.Text), append(opts, b.Callback.Option)
			if !im.TeamOption(b.Callback.Option) {
				t.Fatalf("option %q refused", b.Callback.Option)
			}
		}
		if !ok || card.Title != "请体验成品" || strings.Join(texts, "|") != c.buttons || strings.Join(opts, "|") != c.options || !strings.Contains(card.Body, "仅送测第 2 版") {
			t.Fatalf("count %d: card %+v", c.count, card)
		}
	}
	for _, bad := range []string{"pass", "pass-v0", "merge-v2", "pass-v2x", "release-v1"} {
		if im.TeamOption(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// P2.3.3 04D: a product file that did not arrive gets 查看成品 and
// 重新发送原件, which name the version and the file.
func TestTeamResendButtons(t *testing.T) {
	r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamResend, Reason: "轻舟账本 / T-19 · 邀请家人一起记账",
		Text: "**录屏没有送达** · 成品第 2 版\n只补发这一个原件", Number: 19, Count: 2*scheduler.TeamDesignStep + 3}
	card, ok := replyCard(r, func(s string) string { return s })
	var texts, opts []string
	for _, b := range card.Buttons {
		texts, opts = append(texts, b.Text), append(opts, b.Callback.Option)
		if !im.TeamOption(b.Callback.Option) {
			t.Fatalf("option %q refused", b.Callback.Option)
		}
	}
	if !ok || card.Title != "附件没有送达" || strings.Join(texts, "|") != "查看成品|重新发送原件" || strings.Join(opts, "|") != "preview-v2|resend-v2-3" || !strings.Contains(card.Body, "只补发这一个原件") {
		t.Fatalf("card %+v", card)
	}
	for _, bad := range []string{"resend", "resend-v2", "resend-v0-1", "resend-v2-0", "resend-v2-3x"} {
		if im.TeamOption(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A test loop's result cards (P2.3.4): the buttons name the check step;
// 需要你决定 gets one button per option; on DingTalk the same notice is
// text that says to go back to the computer.
func TestTeamAssessButtons(t *testing.T) {
	for _, c := range []struct {
		count   int
		title   string
		buttons string
		options string
	}{
		{12*scheduler.TeamAssessStep + 0, "问题已修复", "查看修复前后对照", "assess-v12"},
		{12*scheduler.TeamAssessStep + 1 + 2*8, "需要你决定", "选项 1|选项 2", "rule-v12-o1|rule-v12-o2"},
		{12*scheduler.TeamAssessStep + 2, "建议暂缓 · 需要补验", "看证据|安排补验", "assess-v12|supp-v12"},
		{12*scheduler.TeamAssessStep + 3, "暂缓上线", "看证据|交给研发处理", "assess-v12|todev-v12"},
		{12*scheduler.TeamAssessStep + 4, "建议上线", "查看上线评估", "assess-v12"},
	} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamAssess, Reason: "轻舟账本 / T-19 · 成品第 3 版",
			Text: "**建议上线**\n钉钉上没有按钮：回到电脑处理。", ButtonText: "**建议上线**", Number: 19, Count: c.count}
		card, ok := replyCard(r, func(s string) string { return s })
		var texts, opts []string
		for _, b := range card.Buttons {
			texts, opts = append(texts, b.Text), append(opts, b.Callback.Option)
			if !im.TeamOption(b.Callback.Option) {
				t.Fatalf("option %q refused", b.Callback.Option)
			}
		}
		if !ok || card.Title != c.title || strings.Join(texts, "|") != c.buttons || strings.Join(opts, "|") != c.options {
			t.Fatalf("count %d: %+v", c.count, card)
		}
		r.Chat.Channel = DingTalk
		card, _ = replyCard(r, func(s string) string { return s })
		if len(card.Buttons) != 0 || !strings.Contains(card.Body, "回到电脑") {
			t.Fatalf("dingtalk %+v", card)
		}
	}
	for _, bad := range []string{"rule-v12-o5", "assess-v0", "release-v3", "merge-v3", "todev-v12x"} {
		if im.TeamOption(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A release card (P3): the buttons name the release, and the ones that
// act carry the first 7 hex digits of the plan digest (an old card's tap is
// told apart); 确认回滚 only when the rollback can run; DingTalk gets the
// text only. The values go to Lark and back.
func TestTeamReleaseButtons(t *testing.T) {
	const d7 = 0x3f9a21c
	count := func(rel, variant int) int { return rel<<32 | d7<<4 | variant }
	for _, c := range []struct {
		count   int
		title   string
		buttons string
		options string
	}{
		{count(4, 0), "等待你批准发布", "查看发布计划", "relview-v4"},
		{count(4, 1), "确认发布", "暂不发布|批准合并并发布", "relno-v4-3f9a21c|relok-v4-3f9a21c"},
		{count(4, 2), "上线验证通过", "查看发布报告", "relview-v4"},
		{count(4, 3), "线上异常 · 建议回滚", "查看回滚方案", "relrb-v4"},
		{count(5, 4), "确认回滚", "人工接管|确认回滚", "relman-v5-3f9a21c|relok-v5-3f9a21c"},
		{count(5, 4) | 8, "确认回滚", "人工接管", "relman-v5-3f9a21c"},
		{count(5, 5), "应用已回滚", "查看恢复报告", "relview-v5"},
		{count(4, 6), "发布状态", "查看状态", "relview-v4"},
	} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamRelease, Reason: "轻舟账本 / T-24 / R-24-1",
			Text: "**等待你批准发布** · 邀请家人一起记账", Number: 24, Count: c.count}
		card, ok := replyCard(r, func(s string) string { return s })
		var texts, opts []string
		for _, b := range card.Buttons {
			texts, opts = append(texts, b.Text), append(opts, b.Callback.Option)
			if !im.TeamOption(b.Callback.Option) {
				t.Fatalf("option %q not accepted", b.Callback.Option)
			}
			v, err := lark.Value(b.Callback)
			if err != nil {
				t.Fatalf("value of %q: %v", b.Text, err)
			}
			raw := map[string]any{}
			for k, x := range v {
				raw[k] = x
			}
			if back, err := lark.ParseValue(raw); err != nil || back != b.Callback || back.ID != "24" || back.Object != im.CallbackTeam {
				t.Fatalf("round trip of %q: %+v %v", b.Text, back, err)
			}
		}
		if !ok || card.Title != c.title || strings.Join(texts, "|") != c.buttons || strings.Join(opts, "|") != c.options || !strings.Contains(card.Body, "R-24-1") {
			t.Fatalf("count %x: card %+v", c.count, card)
		}
		r.Chat = chatFor(2)
		if card, _ := replyCard(r, func(s string) string { return s }); len(card.Buttons) != 0 {
			t.Fatalf("DingTalk got buttons %+v", card.Buttons)
		}
	}
	for _, bad := range []string{"relok-v4", "relok-v0-3f9a21c", "relok-v4-3F9A21C", "relok-v4-3f9a21", "reldeploy-v4", "relok-v4-3f9a21c-x"} {
		if im.TeamOption(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// 团队进度通知：卡片上有看进度、暂停、先做这个，按钮带着任务号（从第一行认）。
func TestTeamProgressButtons(t *testing.T) {
	r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamProgress, Text: "AI 团队 · T-12 开始了\n分享到微信"}
	card, ok := replyCard(r, func(s string) string { return s })
	var opts []string
	for _, b := range card.Buttons {
		opts = append(opts, b.Text+"="+b.Callback.ID+"/"+b.Callback.Option)
	}
	if !ok || strings.Join(opts, "|") != "看进度=12/w-progress|进会话看=12/w-watch|暂停=12/w-pause|先做这个=12/w-first" || teamOf(r) != 12 {
		t.Fatalf("%v %v", ok, opts)
	}
	if teamOf(scheduler.Reply{Kind: scheduler.ReplyNotice, Word: scheduler.NoticeStarted, Text: "AI 团队 · T-3"}) != 0 {
		t.Fatal("not a team notice")
	}
}

// 长期团队的汇报：越线时有「交给研发」「先不管」，每周小结有建议时是「交给研发排」
// 「知道了」，处理过的只剩「证据 ▾」；每张都有「证据 ▾」；卡片记成负的检查编号，长按回复能找到它。
func TestTeamCheckCard(t *testing.T) {
	for _, c := range []struct {
		count int
		want  string
	}{{scheduler.TeamCheckOver, "交给研发=7/chk-dev|先不管=7/chk-skip|证据 ▾=7/chk-ev"}, {scheduler.TeamCheckAdvice, "交给研发排=7/chk-dev|知道了=7/chk-skip|证据 ▾=7/chk-ev"},
		{scheduler.TeamCheckOver | scheduler.TeamCheckDecided, "证据 ▾=7/chk-ev"}, {0, "证据 ▾=7/chk-ev"}} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamCheck, Reason: "骑牛记运维 · 每日检查", Text: "闪退率 0.31%，越线", Number: 7, Count: c.count}
		card, ok := replyCard(r, func(s string) string { return s })
		var opts []string
		for _, b := range card.Buttons {
			opts = append(opts, b.Text+"="+b.Callback.ID+"/"+b.Callback.Option)
			if !im.TeamOption(b.Callback.Option) {
				t.Errorf("option %q not accepted", b.Callback.Option)
			}
		}
		if !ok || card.Title != "骑牛记运维 · 每日检查" || strings.Join(opts, "|") != c.want || teamOf(r) != -7 {
			t.Errorf("%d: %v %q %v %d", c.count, ok, card.Title, opts, teamOf(r))
		}
		if c.count&scheduler.TeamCheckOver != 0 && c.count&scheduler.TeamCheckDecided == 0 && card.Status != replyWarn {
			t.Errorf("status %q", card.Status)
		}
	}
}

// 复盘卡片：有等确认的提议时带「全部采纳」「都不要」，没有就不带；长按不认成协作任务。
func TestTeamRetroCard(t *testing.T) {
	for _, c := range []struct {
		count int
		want  string
	}{{2, "全部采纳=9/retro-ok|都不要=9/retro-no"}, {0, ""}} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamRetro, Reason: "复盘 · 鸿蒙语音记账", Text: "用时 3 小时", Number: 9, Count: c.count}
		card, ok := replyCard(r, func(s string) string { return s })
		var opts []string
		for _, b := range card.Buttons {
			opts = append(opts, b.Text+"="+b.Callback.ID+"/"+b.Callback.Option)
			if !im.TeamOption(b.Callback.Option) {
				t.Errorf("option %q not accepted", b.Callback.Option)
			}
		}
		if !ok || card.Title != "复盘 · 鸿蒙语音记账" || strings.Join(opts, "|") != c.want || teamOf(r) != 0 {
			t.Errorf("%d: %v %q %v", c.count, ok, card.Title, opts)
		}
	}
}

// 手机进成员会话：会话卡片有「刷新」「看全文」，读到了的卡片有「进会话看」「好」，
// 都指向这位成员；卡片记成成员会话的编号，长按回复能找到；列成员的卡片每人一个按钮。
func TestTeamMemberCards(t *testing.T) {
	for reason, want := range map[string]string{"App 的会话": "刷新=5/m-watch|看全文=5/m-full", "App 读到了你插的话": "进会话看=5/m-watch|好=5/m-ok"} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamMember, Reason: reason, Text: "**研发**", Number: 5}
		card, ok := replyCard(r, func(s string) string { return s })
		var opts []string
		for _, b := range card.Buttons {
			opts = append(opts, b.Text+"="+b.Callback.ID+"/"+b.Callback.Option)
			if !im.TeamOption(b.Callback.Option) {
				t.Errorf("option %q not accepted", b.Callback.Option)
			}
		}
		if !ok || card.Title != reason || strings.Join(opts, "|") != want || teamOf(r) != -(1<<40+5) {
			t.Errorf("%s: %v %v %d", reason, ok, opts, teamOf(r))
		}
	}
	r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamMembers, Reason: "团队成员", Text: "x", Choices: []string{"5:App", "6:服务端", "bad"}}
	card, _ := replyCard(r, func(s string) string { return s })
	if len(card.Buttons) != 2 || card.Buttons[0].Text != "进 App" || card.Buttons[1].Callback.ID != "6" || card.Buttons[1].Callback.Option != "m-watch" {
		t.Fatalf("members %+v", card.Buttons)
	}
	if !im.TeamOption("w-watch") {
		t.Fatal("w-watch refused")
	}
}

// 管家的卡片：推荐有「就这么办」「回电脑配」，记成推荐的编号（长按回复能找到）；
// 要你定的每个选项一个按钮；回答没有按钮。
func TestButlerCards(t *testing.T) {
	e := func(s string) string { return s }
	r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamButler, Reason: "管家 · 按这件事推荐的", Text: "骑牛记", Number: 3, Count: scheduler.ButlerRec, Choices: []string{"招产品，开始"}}
	card, ok := replyCard(r, e)
	var opts []string
	for _, b := range card.Buttons {
		opts = append(opts, b.Text+"="+b.Callback.ID+"/"+b.Callback.Option)
		if !im.TeamOption(b.Callback.Option) {
			t.Errorf("option %q not accepted", b.Callback.Option)
		}
	}
	if !ok || strings.Join(opts, "|") != "招产品，开始=3/br-ok|回电脑配=3/br-pc" || teamOf(r) != -(1<<41+3) {
		t.Fatalf("rec %v %d", opts, teamOf(r))
	}
	r = scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamButler, Reason: "管家 · 要你定", Text: "x", Number: 9, Count: scheduler.ButlerAsk, Choices: []string{"就这样", "T-12 先做"}}
	card, _ = replyCard(r, e)
	if len(card.Buttons) != 2 || card.Buttons[1].Callback.Option != "bn-1" || card.Buttons[1].Callback.ID != "9" || !im.TeamOption("bn-1") || im.TeamOption("bn-4") || teamOf(r) != 0 {
		t.Fatalf("ask %+v", card.Buttons)
	}
	r.Count, r.Choices, r.Number = scheduler.ButlerSaid, nil, 0
	if card, _ = replyCard(r, e); len(card.Buttons) != 0 {
		t.Fatalf("said %+v", card.Buttons)
	}
	// 管家直接答 (17a ⑩): 在电脑上看表.
	r.Number = 5
	if card, _ = replyCard(r, e); len(card.Buttons) != 1 || card.Buttons[0].Text != "在电脑上看表" || !im.TeamOption(card.Buttons[0].Callback.Option) {
		t.Fatalf("answer %+v", card.Buttons)
	}
}

// 只读的活交上来（17a ⑫）：不叫「请体验成品」；选做法 · 在电脑上看，调研报告是收下报告。
func TestReadProductCard(t *testing.T) {
	e := func(s string) string { return s }
	for _, c := range []struct {
		count        int
		title, texts string
	}{
		{1*scheduler.TeamDesignStep | scheduler.TeamRead, "交上来了 · 只读", "选做法=pick-v1|在电脑上看=preview-v1"},
		{1*scheduler.TeamDesignStep | scheduler.TeamRead | scheduler.TeamNoPass, "交上来了 · 只读", "在电脑上看=preview-v1"},
		{2*scheduler.TeamDesignStep | scheduler.TeamRead | scheduler.TeamSolo, "调研报告交上来了", "收下报告=pass-v2|在电脑上看=preview-v2"},
	} {
		r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamProduct, Reason: "骑牛记 / T-13 交上来了 · 只读", Text: "做到了：梳理", Number: 13, Count: c.count}
		card, _ := replyCard(r, e)
		var got []string
		for _, b := range card.Buttons {
			got = append(got, b.Text+"="+b.Callback.Option)
			if !im.TeamOption(b.Callback.Option) {
				t.Fatalf("option %q refused", b.Callback.Option)
			}
		}
		if card.Title != c.title || strings.Join(got, "|") != c.texts {
			t.Fatalf("%d: %q %v", c.count, card.Title, got)
		}
	}
}

// 改需求的卡片（⑪）：按新计划做、先不加、做完这个再加，都指向这件任务；长按回复也找得到它。
func TestChangeCard(t *testing.T) {
	r := scheduler.Reply{Chat: chatFor(1), Kind: scheduler.ReplyNotice, Word: scheduler.NoticeTeamChange, Reason: "AI 团队 · T-7",
		Text: "需求变了，计划要重排。\n要返工：\n· 方案\n多花约 36 分钟", Number: 7}
	card, ok := replyCard(r, func(s string) string { return s })
	var opts []string
	for _, b := range card.Buttons {
		opts = append(opts, b.Text+"="+b.Callback.ID+"/"+b.Callback.Option)
		if !im.TeamOption(b.Callback.Option) {
			t.Errorf("option %q not accepted", b.Callback.Option)
		}
	}
	if !ok || card.Title != "需求变了，计划要重排" || strings.Contains(card.Body, "需求变了") || !strings.Contains(card.Body, "多花约 36 分钟") ||
		strings.Join(opts, "|") != "按新计划做=7/w-replan|先不加=7/w-drop|做完这个再加=7/w-later" || teamOf(r) != 7 {
		t.Fatalf("%v %+v %v %d", ok, card, opts, teamOf(r))
	}
}
