package card

import (
	"context"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// A running card before its first step says only what it continues: no
// empty step list, and no quote of a message the title shows whole; a
// message longer than the title is quoted. The model is left out until it
// is known.
func TestRunningCardBeforeTheFirstStep(t *testing.T) {
	p := pen{d: larkDialect, loc: time.UTC}
	v := &taskView{TaskID: 1, Number: 13, Executor: "kiro", State: "running", Stop: true, FollowUp: true,
		Title: "先2后1", Quote: "先2后1"}
	c := p.task(v)
	if c.Body != "" || c.Subtitle != "#13" {
		t.Fatalf("body:\n%s\nsubtitle %q", c.Body, c.Subtitle)
	}
	// DingTalk has no second header line: the body says what it continues.
	v.Conv = "骑牛记产品多维度分析报告"
	if c := (pen{d: dingDialect, loc: time.UTC}).task(v); c.Subtitle != "" || !strings.Contains(c.Body, "接着 #13「骑牛记产品多维度分析报告」做") {
		t.Fatalf("dingtalk: subtitle %q body:\n%s", c.Subtitle, c.Body)
	}
	if strings.Contains(c.Footer, "默认模型") {
		t.Fatalf("footer names a model before it is known: %q", c.Footer)
	}
	long := "你来分析下最新版的控制台，从用户角度分析下，你觉得怎么样？还有需要优化的地方吗"
	v = &taskView{TaskID: 1, Number: 13, Executor: "kiro", State: "running", Stop: true, Title: titleOf(long), Quote: long}
	if c = p.task(v); !strings.Contains(c.Body, "> "+long) {
		t.Fatalf("a long message is not quoted:\n%s", c.Body)
	}
	if len(c.Buttons) != 1 || c.Buttons[0].Text != "中止" {
		t.Fatalf("buttons = %+v, want one 中止", c.Buttons)
	}
	if strings.Contains(c.Footer, "先2后1") {
		t.Fatalf("footer repeats the title: %q", c.Footer)
	}
}

// A queued card keeps its two lines above the button too.
func TestQueuedCardKeepsLinesAboveButton(t *testing.T) {
	p := pen{d: larkDialect, loc: time.UTC}
	v := &taskView{TaskID: 1, Number: 13, Executor: "kiro", State: "queued", FollowUp: true,
		Title: "先2后1", Quote: "先2后1", Model: "claude-opus-5.5", Effort: "medium"}
	c := p.task(v)
	for _, w := range []string{"排在 #13 正在做的那一轮之后"} {
		if !strings.Contains(c.Body, w) {
			t.Fatalf("queued body lacks %q:\n%s", w, c.Body)
		}
	}
}

// The footer names the model: Kiro's Auto says it picks one per request
// and does not say which; a model id is shown as it is.
func TestFooterNamesTheModel(t *testing.T) {
	p := pen{d: larkDialect, loc: time.UTC}
	for model, want := range map[string]string{
		"auto":            "模型 Auto（Kiro 每次自动挑，不告诉具体是哪个）",
		"claude-opus-5.5": "claude-opus-5.5",
		"":                "默认模型",
	} {
		f := p.footer(&taskView{Executor: "kiro", Model: model, State: "done"})
		if !strings.Contains(f, want) {
			t.Errorf("model %q: footer %q", model, f)
		}
	}
}

// Every card of a task names its conversation on the header's second
// line, like an IDE tab: 「#n · 新会话」 on the first round of a task a
// message began, then the first message's title on the later rounds'
// cards (task, result, approval and continuation pages alike); an
// imported session shows its own title from the first card on.
func TestCardsNameTheirConversation(t *testing.T) {
	f := newFixture(t)
	taskID, r1, c1 := f.newTask(1, 2, 1, "kiro")
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: c1, TaskID: taskID, Number: 2, RoundID: r1, Executor: "kiro",
		State: scheduler.CardRunning, Prompt: "骑牛记产品多维度分析报告，写成一份文档"})
	r2 := f.newRound(taskID)
	f.exec(`UPDATE round SET kind='follow_up' WHERE id=?`, r2)
	c2, err := f.store.RegisterCard(f.ctx, task.CardInput{Kind: task.CardTask, TaskID: taskID, RoundID: r2, Channel: "lark", ChatID: chatOf(1)})
	if err != nil {
		t.Fatal(err)
	}
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: c2, TaskID: taskID, Number: 2, RoundID: r2, Executor: "kiro",
		State: scheduler.CardRunning, FollowUp: true, Prompt: "把这报告发给我看看"})
	approval := f.card(1, task.CardApproval, taskID)
	f.notify(scheduler.ApprovalCard{Chat: chatFor(1), CardID: approval, ApprovalID: 31, TaskID: taskID, Number: 2, RoundID: r2, State: "pending",
		Summary: "上传到网络服务（curl）", ExpiresAt: f.clock.Now().Add(30 * time.Minute)})
	subs := map[string]string{}
	for _, c := range f.outs[Lark].ok() {
		subs[c.card.Title] = c.card.Subtitle
	}
	want := map[string]string{
		"执行中｜骑牛记产品多维度分析报告，写成一份文档": "#2 · 新会话",
		"执行中｜把这报告发给我看看":           "#2 · 骑牛记产品多维度分析报告，写成一份文档",
		"等你确认｜把这报告发给我看看":          "#2 · 骑牛记产品多维度分析报告，写成一份文档",
	}
	for title, sub := range want {
		if got, ok := subs[title]; !ok || got != sub {
			t.Errorf("%s: subtitle %q, want %q (cards %v)", title, got, sub, subs)
		}
	}

	// An imported session: its title, from its first card on.
	f.n.cfg.SessionTitle = func(_ context.Context, exec task.Executor, id string) string {
		switch {
		case exec == task.Kiro && id == "sess_synthetic":
			return "IDE 里的会话标题\n第二行"
		case exec == task.Kiro && id == "sess_message_synthetic":
			return "列出文件夹文件清单"
		}
		return ""
	}
	imp, r3, c3 := f.newTask(1, 3, 1, "kiro")
	f.exec(`UPDATE task SET source='session_import', session_id='sess_synthetic' WHERE id=?`, imp)
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: c3, TaskID: imp, Number: 3, RoundID: r3, Executor: "kiro",
		State: scheduler.CardRunning, FollowUp: true, Prompt: "接着做"})
	var got string
	for _, c := range f.outs[Lark].ok() {
		if c.card.Title == "执行中｜接着做" {
			got = c.card.Subtitle
		}
	}
	if got != "#3 · IDE 里的会话标题 第二行" {
		t.Fatalf("imported session's subtitle %q", got)
	}

	// A task a message began, once Kiro titled its session: that title,
	// as Kiro IDE lists the session.
	msg, r4, c4 := f.newTask(1, 4, 1, "kiro")
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: c4, TaskID: msg, Number: 4, RoundID: r4, Executor: "kiro",
		State: scheduler.CardRunning, Prompt: "把这个文件夹里的文件列个清单，每个写一句是什么"})
	f.exec(`UPDATE task SET session_id='sess_message_synthetic' WHERE id=?`, msg) // the first run made it
	r5 := f.newRound(msg)
	c5, err := f.store.RegisterCard(f.ctx, task.CardInput{Kind: task.CardTask, TaskID: msg, RoundID: r5, Channel: "lark", ChatID: chatOf(1)})
	if err != nil {
		t.Fatal(err)
	}
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: c5, TaskID: msg, Number: 4, RoundID: r5, Executor: "kiro",
		State: scheduler.CardRunning, FollowUp: true, Prompt: "再挑一份写成三条要点"})
	f.advance(3*time.Second, 100*time.Millisecond) // a Lark chat takes a few sends a second
	got = ""
	for _, c := range f.outs[Lark].ok() {
		if c.card.Title == "执行中｜再挑一份写成三条要点" {
			got = c.card.Subtitle
		}
	}
	if got != "#4 · 列出文件夹文件清单" {
		t.Fatalf("a message task subtitle after Kiro titled the session %q", got)
	}
}
