package card

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// Guard (lark-bridge-alignment R1.4): after the owner approved, the round
// goes on in a new task card that answers the approval card and carries the
// old card's title; the old card collapses to 「等你确认｜…」 pointing down,
// without buttons, and ignores later updates.
func TestApprovedRoundMovesToANewCard(t *testing.T) {
	f := newFixture(t)
	ch := chatFor(1)
	taskID, roundID, old := f.newTask(1, 12, 1, "kiro")
	first := running(1, taskID, roundID, old, "读了 3 份会议记录")
	first.Prompt = "把这周的会议记录整理成一页周报"
	f.notify(first)
	approval := f.card(1, task.CardApproval, taskID)
	f.notify(scheduler.ApprovalCard{Chat: ch, CardID: approval, ApprovalID: 31, TaskID: taskID, Number: 12, State: "pending",
		Summary: "推送和 PR（git push）", RuleID: "ask.push", ExpiresAt: f.clock.Now().Add(30 * time.Minute), ReplyTo: "om_owner", RoundID: roundID})
	approvalMsg := f.row(approval).platform
	if approvalMsg == "" {
		t.Fatal("approval card not delivered")
	}

	moved := running(1, taskID, roundID, old, "读了 3 份会议记录")
	moved.Moved, moved.StepCount = true, 1
	next := running(1, taskID, roundID, f.card(1, task.CardTask, taskID), "读了 3 份会议记录")
	next.From, next.Under, next.StepCount = old, approval, 1
	f.notify(moved, next)

	var oldLast, created *call
	calls := f.outs[ch.Channel].ok()
	for i := range calls {
		c := &calls[i]
		switch {
		case c.op == "update_card" && c.ref.ID == f.row(old).platform:
			oldLast = c
		case c.op == "send_card" && c.replyTo == approvalMsg:
			created = c
		}
	}
	if oldLast == nil || oldLast.card.Title != "等你确认｜把这周的会议记录整理成一页周报" || oldLast.card.Status != "decided" ||
		!strings.Contains(oldLast.card.Body, "进度在下面的卡片里") || len(oldLast.card.Buttons) != 0 {
		t.Fatalf("old card %+v", oldLast)
	}
	if created == nil || created.card.Title != "执行中｜把这周的会议记录整理成一页周报" || len(created.card.Buttons) != 1 {
		t.Fatalf("new card %+v", created)
	}

	n := len(f.outs[ch.Channel].ok())
	late := running(1, taskID, roundID, old, "又一步")
	f.notify(late)
	for _, c := range f.outs[ch.Channel].ok()[n:] {
		if c.ref.ID == f.row(old).platform {
			t.Fatalf("the moved card got an update: %+v", c)
		}
	}
}
