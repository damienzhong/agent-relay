package card

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// A title keeps the first 24 characters of the owner's message: line
// breaks become spaces, nothing is collapsed and no ellipsis is added
// (kiro-bridge).
func TestTitleOfKeepsTwentyFourCharactersPlain(t *testing.T) {
	long := []rune("一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十")
	got := titleOf("第一行\n" + string(long) + "后面")
	want := "第一行 " + string(long[:20])
	if got != want || strings.Contains(got, "…") {
		t.Errorf("titleOf = %q, want %q", got, want)
	}
}

// A round that timed out is an error (出错了, red); a round the owner
// stopped is 已中止 (grey).
func TestErrorAndStoppedTitles(t *testing.T) {
	cases := []struct {
		reason, title, status string
	}{
		{task.ReasonTimedOut, "出错了", "error"},
		{task.ReasonCancelled, "已中止", "stopped"},
	}
	for _, c := range cases {
		f := newFixture(t)
		taskID, roundID, cardID := f.newTask(1, 31, 1, "kiro")
		f.notify(running(1, taskID, roundID, cardID, "读了文件"))
		f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 31, RoundID: roundID, Executor: task.Kiro,
			Kind: task.KindPlain, State: scheduler.CardNotDone, Reason: c.reason, Kept: true, Elapsed: time.Minute})
		f.advance(5*time.Second, 250*time.Millisecond)
		calls := f.outs[Lark].ok()
		last := calls[len(calls)-1].card
		if !strings.HasPrefix(last.Title, c.title) || last.Status != c.status {
			t.Errorf("reason %s: title %q status %q, want %s %s", c.reason, last.Title, last.Status, c.title, c.status)
		}
	}
}

// A Kiro round refused before it started, for commands in the folder the
// owner has not allowed yet, asks the owner to come back to the computer:
// it is not an error of the AI, and nothing was done to keep.
func TestKiroConfigRefusalAsksForTheOwner(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 32, 1, "kiro")
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 32, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardNotDone, Reason: task.ReasonFailed, ErrorCode: kiro.ErrConfigInWorkspace})
	f.advance(5*time.Second, 250*time.Millisecond)
	calls := f.outs[Lark].ok()
	last := calls[len(calls)-1].card
	if !strings.HasPrefix(last.Title, "需要你回到电脑前") || last.Status != "needs_owner" {
		t.Errorf("title %q status %q", last.Title, last.Status)
	}
	if strings.Contains(last.Body, "已做的改动") || strings.Contains(last.Body, "钩子") || !strings.Contains(last.Body, "允许") {
		t.Errorf("body %q", last.Body)
	}
}
