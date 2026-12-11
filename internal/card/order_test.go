package card

import (
	"agentrelay/internal/attachments"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// Guard (design「卡片」结果消息): the end of a round goes out as a new card
// under the owner's message; the reply's pages follow it, each after the
// one before, as replies under it; the task card only points to it; quoting
// the result message or a page finds the task (card table).
func TestResultMessageAndPagesFollowIt(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 21, 1, "kiro")
	f.notify(running(1, taskID, roundID, cardID, "读了文件"))
	f.outs[Lark].fail = func(c call, attempt int) error {
		if c.op == "send_card" && attempt == 2 { // the result card's first try (the task card's was the first)
			return errSynthetic("synthetic: 502")
		}
		return nil
	}
	result := f.card(1, task.CardReminder, taskID)
	reply := strings.Repeat("一行说明文字，用来把回复撑到好几页。\n", 700)
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 21, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: reply, Files: []scheduler.FileChange{{Path: "a.md", Change: "added"}},
		Elapsed: 3 * time.Minute, Result: result})
	f.advance(20*time.Second, 250*time.Millisecond)
	calls := f.outs[Lark].ok()
	var res call
	var pages []call
	brief := false
	for _, c := range calls {
		switch {
		case c.op == "update_card" && c.ref.ID == "om_1":
			brief = isPointer(c.card)
		case c.op == "send_card" && isResultTitle(c.card.Title):
			res = c
		case strings.Contains(c.card.Title, "续"):
			if res.ref.ID == "" {
				t.Fatalf("page %q sent before the result message", c.card.Title)
			}
			pages = append(pages, c)
		}
	}
	if !brief {
		t.Fatalf("the task card does not point to the result: %+v", calls)
	}
	if res.replyTo != "om_owner" || !strings.Contains(decode(res.card.Body), "一行说明文字") || !strings.Contains(decode(res.card.Body), "a.md") ||
		len(res.card.Buttons) != 1 || res.card.Buttons[0].Callback != (im.Callback{Object: im.CallbackTask, ID: itoa(taskID), Option: im.OptionContinue}) {
		t.Fatalf("result message %+v", res)
	}
	if len(pages) < 2 {
		t.Fatalf("%d pages", len(pages))
	}
	for i, p := range pages {
		if p.replyTo != res.ref.ID || !strings.HasSuffix(p.card.Title, "/"+itoa(int64(len(pages)+1))) {
			t.Fatalf("page %d: reply to %q, title %q", i, p.replyTo, p.card.Title)
		}
		if i > 0 && pages[i-1].at.After(p.at) {
			t.Fatal("pages out of order")
		}
	}
	for _, c := range append(pages, res) {
		info, err := f.store.CardByPlatformID(context.Background(), c.ref.ID)
		if err != nil || info.TaskID != taskID {
			t.Fatalf("quoting %s finds %+v, %v", c.ref.ID, info, err)
		}
	}
}

// A round the owner stopped has no result message: its task card shows
// the end in place, with no button.
func TestStoppedRoundEndsInPlace(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 22, 1, "kiro")
	f.notify(running(1, taskID, roundID, cardID, "读了文件"))
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 22, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardNotDone, Reason: task.ReasonCancelled, Kept: true, Elapsed: time.Minute})
	f.advance(5*time.Second, 250*time.Millisecond)
	calls := f.outs[Lark].ok()
	last := calls[len(calls)-1]
	sends := 0
	for _, c := range calls {
		if c.op == "send_card" {
			sends++
		}
	}
	if sends != 1 || last.op != "update_card" || !strings.HasPrefix(last.card.Title, "已中止") || len(last.card.Buttons) != 0 {
		t.Fatalf("stopped round: %d sends, last %+v", sends, last)
	}
}

// A revision not delivered when the background stops is sent after the
// restart with the same key: one card, no new card.
func TestRestartResumesUndeliveredCard(t *testing.T) {
	f := newFixture(t)
	f.outs[Lark].fail = func(c call, attempt int) error {
		if c.op == "update_card" {
			return errSynthetic("synthetic: offline")
		}
		return nil
	}
	taskID, roundID, cardID := f.newTask(1, 22, 1, "kiro")
	f.notify(running(1, taskID, roundID, cardID, "读了文件"))
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 22, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "好了。", Elapsed: time.Minute})
	if r := f.row(cardID); r.sent >= r.desired || r.state != StateRetrying {
		t.Fatalf("before the restart %+v", r)
	}
	f.outs[Lark].fail = nil
	f.restart()
	f.advance(2*time.Second, 250*time.Millisecond)
	calls := f.outs[Lark].ok()
	last := calls[len(calls)-1]
	if last.op != "update_card" || last.ref.ID != "om_1" || !isResultTitle(last.card.Title) {
		t.Fatalf("after the restart: %v", ops(calls))
	}
	if n := countOp(calls, "send_card"); n != 1 {
		t.Fatalf("%d cards sent", n)
	}
	if r := f.row(cardID); r.sent != r.desired || r.state != StateSent {
		t.Fatalf("after the restart %+v", r)
	}
	// A later update arrives after the restart: the card is drawn from
	// what the card table kept.
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 22, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "好了。", Notes: []string{scheduler.NotePushUnknown}, Elapsed: time.Minute})
	calls = f.outs[Lark].ok()
	if last := calls[len(calls)-1]; !isResultTitle(last.card.Title) || !strings.Contains(last.card.Body, "好了。") ||
		!strings.Contains(last.card.Body, "推送结果不明") {
		t.Fatalf("update after restart: %q\n%s", last.card.Title, last.card.Body)
	}
}

func countOp(cs []call, op string) int {
	n := 0
	for _, c := range cs {
		if c.op == op {
			n++
		}
	}
	return n
}

type fakeFiles struct {
	mu   sync.Mutex
	jobs []FileJob
}

func (x *fakeFiles) Send(_ context.Context, job FileJob) ([]Unsent, error) {
	x.mu.Lock()
	x.jobs = append(x.jobs, job)
	x.mu.Unlock()
	return []Unsent{{Name: "id_ed25519", Reason: "文件名像凭据"}}, nil
}

// The 【图片】/【文件】 lines leave the reply and go to task 13's Files after
// the task card is on the platform; what it refuses is listed on the card.
func TestFilesAreHandedOverAfterTheCard(t *testing.T) {
	f := newFixture(t)
	files := &fakeFiles{}
	f.stop()
	f.files = files
	f.start()
	taskID, roundID, cardID := f.newTask(1, 23, 1, "kiro")
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 23, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "图在这里：\n【图片】/synthetic/copy/chart.png\n  【文件】 /synthetic/copy/id_ed25519\n```\n【文件】/in/code\n```",
		Elapsed: time.Minute})
	f.advance(time.Second, 250*time.Millisecond)
	files.mu.Lock()
	jobs := append([]FileJob(nil), files.jobs...)
	files.mu.Unlock()
	if len(jobs) != 1 || jobs[0].ReplyTo != "om_1" || len(jobs[0].Files) != 2 || jobs[0].Files[0] != (OutFile{Kind: "image", Path: "/synthetic/copy/chart.png"}) ||
		jobs[0].Files[1] != (OutFile{Kind: "file", Path: "/synthetic/copy/id_ed25519"}) {
		t.Fatalf("jobs %+v", jobs)
	}
	calls := f.outs[Lark].ok()
	body := calls[len(calls)-1].card.Body
	if !strings.Contains(decode(body), "没有发送：id_ed25519：文件名像凭据") || strings.Contains(body, "【图片】") ||
		!strings.Contains(body, "【文件】/in/code") {
		t.Fatalf("card body:\n%s", body)
	}
	// Without Files every file is listed as not sent, at once.
	g := newFixture(t)
	taskID, roundID, cardID = g.newTask(1, 24, 1, "kiro")
	g.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 24, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "【文件】/synthetic/copy/report.pdf"})
	if body := decode(g.outs[Lark].ok()[0].card.Body); !strings.Contains(body, "没有发送：report.pdf：这个版本还不能发回文件") {
		t.Fatalf("card body:\n%s", body)
	}
}

// An IDE completion push is paged like a reply; every page is a card of
// kind ide_notice with the session, so a quoted reply finds the session.
func TestIDENoticePages(t *testing.T) {
	f := newFixture(t)
	id, err := f.n.IDENotice(context.Background(), IDENotice{Chat: chatFor(2), Session: "sess-9", Title: "重构支付回调",
		Conclusion: strings.Repeat("改完了，测试也补上了。\n", 400)})
	if err != nil || id == 0 {
		t.Fatal(id, err)
	}
	f.advance(5*time.Second, 250*time.Millisecond)
	calls := f.outs[DingTalk].ok()
	if len(calls) < 3 || calls[0].card.Title != "IDE 做完了｜重构支付回调" || !strings.Contains(calls[1].card.Title, "续 2/") {
		t.Fatalf("notices %v %q", ops(calls), calls[0].card.Title)
	}
	for _, c := range calls {
		info, err := f.store.CardByPlatformID(context.Background(), c.ref.ID)
		if err != nil || info.Kind != task.CardIDENotice || info.IDESession != "sess-9" {
			t.Fatalf("%s finds %+v, %v", c.ref.ID, info, err)
		}
	}
	if n := f.count(`SELECT COUNT(*) FROM card WHERE kind='ide_notice' AND ide_session_id='sess-9'`); n != len(calls) {
		t.Fatalf("%d notice cards for %d messages", n, len(calls))
	}
}

// Latest is what a card shows now, for the Lark callback response; Retry
// sends at once what waits after failures.
func TestLatestAndRetry(t *testing.T) {
	f := newFixture(t)
	taskID, _, _ := f.newTask(1, 25, 1, "codex")
	id := f.card(1, task.CardApproval, taskID)
	in := scheduler.ApprovalCard{Chat: chatFor(1), CardID: id, ApprovalID: 3, TaskID: taskID, Number: 25, State: "pending",
		Summary: "新增依赖（npm install）", RuleID: "ask.dependency", ExpiresAt: f.clock.Now().Add(30 * time.Minute)}
	f.notify(in)
	f.outs[Lark].fail = func(c call, _ int) error { return errSynthetic("synthetic: offline") }
	in.State, in.Source, in.DecidedAt = task.Declined, task.SourceButton, f.clock.Now()
	f.n.Notify(context.Background(), in)
	c, err := f.n.Latest(context.Background(), "om_1")
	if err != nil || !strings.HasPrefix(c.Title, "等你确认") || len(c.Buttons) != 0 || c.Status != "decided" {
		t.Fatalf("Latest %+v %v", c, err)
	}
	f.settle()
	f.advance(10*time.Second, time.Second) // backing off
	f.outs[Lark].fail = nil
	before := len(f.outs[Lark].snapshot())
	f.n.Retry()
	f.settle()
	calls := f.outs[Lark].snapshot()
	if len(calls) == before || calls[len(calls)-1].err != nil || !strings.HasPrefix(calls[len(calls)-1].card.Title, "等你确认") {
		t.Fatalf("Retry did not send: %v", ops(calls))
	}
}

// The verification card is sent, updated once and, on Lark, finished by
// the button; each call returns once the platform has it.
func TestVerifyCard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	v := VerifyCard{Chat: chatFor(1), VerifyID: "v-9", State: VerifyReceived, At: f.clock.Now()}
	d, err := f.n.Verify(ctx, v)
	if err != nil || d.PlatformID != "om_1" {
		t.Fatal(d, err)
	}
	v.CardID = d.CardID
	for _, st := range []string{VerifyUpdated, VerifyDone} {
		v.State = st
		if _, err := f.n.Verify(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	calls := f.outs[Lark].ok()
	if len(calls) != 3 || calls[2].card.Title != "已验通" || !calls[2].card.Buttons[0].Disabled {
		t.Fatalf("%v", ops(calls))
	}
	f.outs[Lark].fail = func(c call, _ int) error { return permanentErr{} }
	if _, err := f.n.Verify(ctx, VerifyCard{Chat: chatFor(1), VerifyID: "v-10", State: VerifyReceived, At: f.clock.Now()}); err == nil {
		t.Fatal("a refused verification card reported delivered")
	}
}

// Text, for the welcome text and the status notifications, is screened
// and paged like the replies.
func TestTextIsScreenedAndPaged(t *testing.T) {
	f := newFixture(t)
	f.secrets = []string{appSecret}
	f.n.Text(chatFor(2), "", Welcome(DingTalk, "工作资料", task.KindPlain)+"\n"+strings.Repeat("恢复在线：中断了 6 分钟。"+appSecret+"\n", 200))
	f.advance(3*time.Second, 250*time.Millisecond)
	calls := f.outs[DingTalk].ok()
	if len(calls) < 2 || !strings.HasPrefix(calls[0].text, "绑定好了。") {
		t.Fatalf("texts %v", ops(calls))
	}
	for _, c := range calls {
		if strings.Contains(c.text, secretFrag) || len([]rune(c.text)) > 2000 {
			t.Fatalf("a text of %d characters, screened: %v", len([]rune(c.text)), !strings.Contains(c.text, secretFrag))
		}
	}
}

// Guard (design「数据模型」: round.prompt 轮次结束后清空): a task card keeps
// only the start of the owner's message for its title once the round ended;
// the quote is gone from card.content, on the task card and the result.
func TestEndedCardsKeepOnlyTheTitle(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 23, 1, "kiro")
	prompt := "请把第三季度的合同全部过一遍，然后按客户分组整理好，" + "MARKER-AFTER-THE-TITLE" + "，列出到期日"
	in := running(1, taskID, roundID, cardID, "读了合同")
	in.Prompt = prompt
	f.notify(in)
	if c := f.outs[Lark].ok()[0].card; !strings.HasPrefix(c.Title, "执行中｜请把第三季度") || !strings.Contains(decode(c.Body), "MARKER-AFTER-THE-TITLE") {
		t.Fatalf("running card %+v", c)
	}
	result := f.card(1, task.CardReminder, taskID)
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 23, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "列好了。", Elapsed: time.Minute, Result: result})
	f.advance(5*time.Second, 250*time.Millisecond)
	for _, id := range []int64{cardID, result} {
		content := f.row(id).content
		if strings.Contains(content, "MARKER") || !strings.Contains(content, "请把第三季度") {
			t.Fatalf("card %d keeps %s", id, content)
		}
	}
}

// A result message that keeps failing is given up after five tries, and
// its reply is written back into the task card (kiro-bridge), so the task
// card does not point to a message that never came.
func TestResultGivenUpWritesBackInPlace(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 21, 1, "kiro")
	f.notify(running(1, taskID, roundID, cardID, "读了文件"))
	f.outs[Lark].fail = func(c call, attempt int) error {
		if c.op == "send_card" && isResultTitle(c.card.Title) {
			return errSynthetic("synthetic: 502")
		}
		return nil
	}
	result := f.card(1, task.CardReminder, taskID)
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 21, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "最后的回复正文", Elapsed: time.Minute, Result: result})
	f.advance(3*time.Minute, 250*time.Millisecond)
	var last call
	for _, c := range f.outs[Lark].ok() {
		if c.op == "update_card" && c.ref.ID == "om_1" {
			last = c
		}
	}
	if !strings.Contains(decode(last.card.Body), "最后的回复正文") || strings.Contains(last.card.Body, "结果在下面") {
		t.Fatalf("task card after the result gave up: %+v", last.card)
	}
}

// Files the round could not send are listed on a red card under the result
// message (kiro-bridge「附件没发出去」); nothing shows them otherwise.
func TestRefusedFilesGetARedCard(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 23, 1, "kiro")
	f.notify(running(1, taskID, roundID, cardID, "读了文件"))
	result := f.card(1, task.CardReminder, taskID)
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 23, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "做完了", Elapsed: time.Minute, Result: result,
		NotSent: []attachments.Refusal{{Name: "big.bin", Kind: "file", Reason: attachments.ReasonTooLarge}}})
	f.advance(20*time.Second, 250*time.Millisecond)
	var refused, res call
	for _, c := range f.outs[Lark].ok() {
		switch {
		case c.op == "send_card" && c.card.Title == "附件没发出去":
			refused = c
		case c.op == "send_card" && isResultTitle(c.card.Title):
			res = c
		}
	}
	if refused.ref.ID == "" {
		t.Fatalf("no 附件没发出去 card: %+v", f.outs[Lark].ok())
	}
	if refused.replyTo != res.ref.ID || refused.card.Status != replyError {
		t.Errorf("refused card replies to %q (result %q), status %q", refused.replyTo, res.ref.ID, refused.card.Status)
	}
	body := decode(refused.card.Body)
	if !strings.Contains(body, "big.bin") || !strings.Contains(body, attachments.ReasonText(attachments.ReasonTooLarge)) {
		t.Errorf("refused card body %q", body)
	}
}

// A round the restart requeued was running, so it is first in its task's
// queue: its queued card does not say it waits behind a round, which would
// be its own number (R5.4).
func TestRequeuedCardDoesNotWaitBehindItself(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 22, 1, "kiro")
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 22, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardQueued, Notes: []string{scheduler.NoteRequeued}})
	f.advance(5*time.Second, 250*time.Millisecond)
	var body string
	for _, c := range f.outs[Lark].ok() {
		if c.op == "send_card" {
			body = decode(c.card.Body)
			break
		}
	}
	if strings.Contains(body, "排在 #22") || !strings.Contains(body, "后台停止了") {
		t.Errorf("requeued card body %q", body)
	}
}

// isResultTitle tells a result message (「已完成｜<提示>」) from its
// continuation pages (「已完成｜续 k/N」).
// isPointer is the collapsed task card of a round whose result message is
// below: grey 过程, the pointer, no buttons and no footer.
func isPointer(c im.Card) bool {
	return strings.HasPrefix(c.Title, "过程") && c.Status == "decided" && strings.HasSuffix(c.Body, "结果在下面 ↓") &&
		len(c.Buttons) == 0 && c.Footer == ""
}

func isResultTitle(title string) bool {
	return strings.HasPrefix(title, "已完成") && !strings.Contains(title, "｜续 ")
}
