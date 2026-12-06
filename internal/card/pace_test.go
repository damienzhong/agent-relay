package card

import (
	"context"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

func running(b, taskID, roundID, cardID int64, steps ...string) scheduler.TaskCard {
	return scheduler.TaskCard{Chat: chatFor(b), CardID: cardID, ReplyTo: "om_owner", TaskID: taskID, Number: 5, RoundID: roundID,
		Executor: task.Kiro, Kind: task.KindPlain, State: scheduler.CardRunning, Steps: steps, Stop: true, Elapsed: 20 * time.Second}
}

// Guard test: a terminal update goes out at once and replaces the
// progress updates still waiting for their second; those are never sent.
func TestTerminalUpdateReplacesQueuedProgress(t *testing.T) {
	for _, b := range []int64{1, 2} {
		f := newFixture(t)
		taskID, roundID, cardID := f.newTask(b, 5, 1, "kiro")
		ch := chatFor(b).Channel
		f.notify(running(b, taskID, roundID, cardID, "读了 3 份会议记录"))
		f.notify(running(b, taskID, roundID, cardID, "读了 3 份会议记录", "正在写周报"))
		f.notify(running(b, taskID, roundID, cardID, "读了 3 份会议记录", "正在写周报", "在排版"))
		if got := len(f.outs[ch].ok()); got != 1 {
			t.Fatalf("%s: %d sends within the first second, want only the first", ch, got)
		}
		done := scheduler.TaskCard{Chat: chatFor(b), CardID: cardID, TaskID: taskID, Number: 5, RoundID: roundID, Executor: task.Kiro,
			Kind: task.KindPlain, State: scheduler.CardDone, Reply: "周报写好了。", PutBack: task.PutBackOffered,
			Files: []scheduler.FileChange{{Path: "周报/12月第1周.md", Change: "added"}}, Elapsed: 2*time.Minute + 40*time.Second}
		f.notify(done)
		calls := f.outs[ch].ok()
		if len(calls) != 2 || calls[1].op != "update_card" || !calls[1].at.Equal(calls[0].at) {
			t.Fatalf("%s: the terminal update did not go out at once: %+v", ch, ops(calls))
		}
		if calls[1].card.Title != "做完了" {
			t.Fatalf("%s: the update shows %q", ch, calls[1].card.Title)
		}
		f.advance(3*time.Second, 100*time.Millisecond)
		for _, c := range f.outs[ch].ok() {
			if strings.Contains(c.card.Body, "在排版") || strings.Contains(c.card.Body, "正在写周报") {
				t.Fatalf("%s: a replaced progress update was sent: %q", ch, c.card.Body)
			}
		}
		if n := len(f.outs[ch].ok()); n != 2 {
			t.Fatalf("%s: %d sends in all, want 2", ch, n)
		}
		if r := f.row(cardID); r.sent != r.desired || r.state != StateSent {
			t.Fatalf("%s: card row %+v", ch, r)
		}
	}
}

// Progress updates are at least a second apart.
func TestProgressUpdatesAreASecondApart(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 5, 1, "kiro")
	steps := []string{"第一步"}
	f.notify(running(1, taskID, roundID, cardID, steps...))
	for i := 0; i < 10; i++ {
		steps = append(steps, "又一步 "+string(rune('a'+i)))
		f.notify(running(1, taskID, roundID, cardID, steps...))
		f.advance(300*time.Millisecond, 100*time.Millisecond)
	}
	f.advance(2*time.Second, 100*time.Millisecond)
	calls := f.outs[Lark].ok()
	for i := 1; i < len(calls); i++ {
		if gap := calls[i].at.Sub(calls[i-1].at); gap < time.Second {
			t.Fatalf("progress updates %d and %d are %s apart", i-1, i, gap)
		}
	}
	if last := calls[len(calls)-1].card.Body; !strings.Contains(last, "又一步 j") {
		t.Fatalf("the latest progress was not delivered: %q", last)
	}
}

// Guard test (假时钟): one Lark message gets at most 5 sends in any second,
// however many terminal updates arrive; the latest still arrives.
func TestLarkAtMostFiveUpdatesPerSecond(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 6, 2, "codex")
	update := func(i int) scheduler.TaskCard {
		return scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 6, RoundID: roundID, Executor: task.Codex,
			Kind: task.KindGit, State: scheduler.CardDone, Reply: "改好了。", Elapsed: time.Duration(100+i) * time.Second}
	}
	for i := 0; i < 12; i++ {
		f.notify(update(i))
	}
	f.advance(3*time.Second, 100*time.Millisecond)
	calls := f.outs[Lark].ok()
	for i := range calls {
		in := 0
		for _, c := range calls[i:] {
			if c.at.Sub(calls[i].at) < time.Second {
				in++
			}
		}
		if in > 5 {
			t.Fatalf("%d sends of one message within a second from %s: %v", in, calls[i].at.Format("15:04:05.000"), ops(calls))
		}
	}
	if len(calls) < 6 {
		t.Fatalf("only %d sends: the limiter should hold the 6th back, not drop it", len(calls))
	}
	if last := calls[len(calls)-1].card.Footer; !strings.Contains(last, "1 分 51 秒") {
		t.Fatalf("the last update was lost: %q", last)
	}
}

// With the system clock, paced progress updates still go out: a second
// apart, the latest one last.
func TestSystemClockDelivers(t *testing.T) {
	f := newFixture(t)
	f.stop()
	n, err := New(Config{DB: f.db, Store: f.store, Outbound: func(ch im.ID) im.Outbound { return f.outs[ch] }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- n.Run(ctx) }()
	defer func() { cancel(); <-done }()
	taskID, roundID, cardID := f.newTask(1, 5, 1, "kiro")
	n.Notify(ctx, running(1, taskID, roundID, cardID, "第一步"))
	time.Sleep(50 * time.Millisecond)
	n.Notify(ctx, running(1, taskID, roundID, cardID, "第一步", "第二步"))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(f.outs[Lark].ok()) < 2 {
		time.Sleep(20 * time.Millisecond)
	}
	calls := f.outs[Lark].ok()
	if len(calls) != 2 || !strings.Contains(calls[1].card.Body, "第二步") {
		t.Fatalf("calls %v", ops(calls))
	}
}

func ops(cs []call) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.op+"@"+c.at.Format("05.000"))
	}
	return out
}

// Guard test: DingTalk's cardBizId is made and stored before the first
// send, and every retry, also after a restart, uses it; an unsure send is
// checked with an update by that cardBizId before sending again.
func TestDingTalkRetryKeepsCardBizID(t *testing.T) {
	f := newFixture(t)
	f.outs[DingTalk].fail = func(c call, attempt int) error {
		if c.op == "send_card" && attempt <= 2 {
			return errBeforeSend
		}
		return nil
	}
	taskID, roundID, cardID := f.newTask(2, 8, 1, "codex")
	f.notify(running(2, taskID, roundID, cardID, "读了文件"))
	stored := f.row(cardID).platform
	if stored == "" {
		t.Fatal("no cardBizId stored before the first send")
	}
	f.restart()
	f.advance(10*time.Second, 250*time.Millisecond)
	var sends []call
	for _, c := range f.outs[DingTalk].snapshot() {
		switch c.op {
		case "send_card":
			sends = append(sends, c)
			if c.key != stored {
				t.Fatalf("a send used cardBizId %q, not the stored %q", c.key, stored)
			}
		case "update_card":
			if c.ref.ID != stored {
				t.Fatalf("an update used %q, not the stored cardBizId %q", c.ref.ID, stored)
			}
		}
	}
	if len(sends) != 3 || sends[2].err != nil {
		t.Fatalf("sends %v", ops(sends))
	}
	if r := f.row(cardID); r.platform != stored || r.sent != r.desired {
		t.Fatalf("card row %+v", r)
	}
}

var errBeforeSend = errSynthetic("synthetic: connection refused")

type errSynthetic string

func (e errSynthetic) Error() string { return string(e) }

// An unsure DingTalk send that did make the card is found by updating it
// with the cardBizId: no second card.
func TestDingTalkUnsureSendIsReconciled(t *testing.T) {
	f := newFixture(t)
	f.outs[DingTalk].fail = func(c call, attempt int) error {
		if c.op == "send_card" && attempt == 1 {
			return unsureErr{}
		}
		return nil
	}
	taskID, roundID, cardID := f.newTask(2, 8, 1, "codex")
	f.notify(running(2, taskID, roundID, cardID, "读了文件"))
	f.advance(5*time.Second, 250*time.Millisecond)
	calls := f.outs[DingTalk].snapshot()
	if len(calls) != 2 || calls[0].op != "send_card" || calls[1].op != "update_card" || calls[1].err != nil {
		t.Fatalf("calls %v", ops(calls))
	}
}

// A Lark send whose outcome is unknown is retried with the same uuid
// while the platform still knows it, then the card is marked unknown and
// not sent again.
func TestLarkUnsureCreate(t *testing.T) {
	f := newFixture(t)
	f.outs[Lark].fail = func(c call, attempt int) error {
		if c.op == "send_card" {
			return unsureErr{}
		}
		return nil
	}
	taskID, roundID, cardID := f.newTask(1, 2, 1, "kiro")
	f.notify(running(1, taskID, roundID, cardID, "读了文件"))
	f.advance(55*time.Minute, 30*time.Second)
	var keys = map[string]bool{}
	for _, c := range f.outs[Lark].snapshot() {
		keys[c.key] = true
	}
	if len(keys) != 1 {
		t.Fatalf("sends used %d uuids", len(keys))
	}
	if r := f.row(cardID); r.state != StateUnknown {
		t.Fatalf("state %q after the uuid's hour, want unknown", r.state)
	}
	n := len(f.outs[Lark].snapshot())
	f.advance(10*time.Minute, time.Minute)
	if len(f.outs[Lark].snapshot()) != n {
		t.Fatal("an unknown card was sent again")
	}

}

// Guard test: a Lark card more than 14 days old gets a text reply instead
// of the update, under the card; a change that only greys out buttons
// sends nothing.
func TestLarkTooOldCardSendsText(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 12, 1, "kiro")
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 12, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "做好了。", PutBack: task.PutBackOffered,
		Files: []scheduler.FileChange{{Path: "a.md", Change: "added"}}, Elapsed: time.Minute})
	f.clock.Advance(15 * 24 * time.Hour)
	f.notify(scheduler.Superseded{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 12})
	if n := len(f.outs[Lark].snapshot()); n != 1 {
		t.Fatalf("%d calls: buttons greyed out on an old card should send nothing", n)
	}
	f.notify(scheduler.TaskPutBack{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 12, State: task.RecordDone,
		TaskState: task.PutBackDone, At: f.clock.Now(), Written: []string{"a.md"}})
	calls := f.outs[Lark].snapshot()
	last := calls[len(calls)-1]
	if last.op != "send_text" || last.replyTo != "om_1" || !strings.Contains(last.text, "#12 已放回") {
		t.Fatalf("calls %v, last %+v", ops(calls), last)
	}
	if r := f.row(cardID); r.state != StateExpired || r.sent != r.desired {
		t.Fatalf("card row %+v", r)
	}
	// The platform may say so itself (230031): the same text.
	f2 := newFixture(t)
	taskID, roundID, cardID = f2.newTask(1, 13, 1, "kiro")
	f2.outs[Lark].fail = func(c call, _ int) error {
		if c.op == "update_card" {
			return tooOldErr{}
		}
		return nil
	}
	f2.notify(running(1, taskID, roundID, cardID, "读了文件"))
	f2.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 13, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardNotDone, Reason: task.ReasonCancelled, Kept: true, Elapsed: time.Minute})
	f2.settle()
	calls = f2.outs[Lark].snapshot()
	if last := calls[len(calls)-1]; last.op != "send_text" || !strings.Contains(last.text, "#13 没做完") {
		t.Fatalf("calls %v", ops(calls))
	}
}
