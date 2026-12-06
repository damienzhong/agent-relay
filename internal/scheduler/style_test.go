package scheduler

import (
	"fmt"
	"strings"
	"testing"

	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

// combo is one of the four combinations: Lark style (card buttons, quoted
// replies with parent_id) or DingTalk style (no buttons: long-press
// replies, and the "#n" text fallbacks when the quoted message is not
// known), times Kiro style (the hook blocks, the run ends, a continuation
// run follows the decision) or Codex style (the judge blocks until the
// decision).
type combo struct {
	ch im.ID
	ex task.Executor
}

func (c combo) String() string { return string(c.ch) + "-" + string(c.ex) }

var combos = []combo{{"lark", task.Kiro}, {"lark", task.Codex}, {"dingtalk", task.Kiro}, {"dingtalk", task.Codex}}

// decide sends the owner's decision the way the channel allows: Lark taps
// the button; DingTalk replies on the approval card, or with "同意 #n"
// when fallback is set.
func (f *fixture) decide(c combo, a task.ApprovalInfo, approve, fallback bool) {
	f.t.Helper()
	word := "不同意"
	if approve {
		word = "同意"
	}
	switch {
	case c.ch == "lark":
		f.approve(chatA, a, approve)
	case fallback:
		f.send(f.text(chatA, fmt.Sprintf("%s #%d", word, a.Number)))
	default:
		f.send(f.quoting(chatA, a.CardID, word))
	}
}

// followUp continues task t: a quoted reply on its latest card, or
// "#n 内容" when fallback is set.
func (f *fixture) followUp(t task.TaskInfo, text string, fallback bool) int64 {
	f.t.Helper()
	if fallback {
		f.send(f.text(chatA, fmt.Sprintf("#%d %s", t.Number, text)))
	} else {
		f.send(f.quoting(chatA, f.cardOf(f.lastRoundOf(t.ID)), text))
	}
	return f.lastRoundOf(t.ID)
}

func (f *fixture) lastRoundOf(taskID int64) int64 {
	var id int64
	f.db.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM round WHERE task_id=?`, taskID).Scan(&id)
	return id
}

// stopTask stops t: Lark's stop button, or 停止 on the task's card.
func (f *fixture) stopTask(c combo, t task.TaskInfo) {
	f.t.Helper()
	if c.ch == "lark" {
		f.send(f.button(chatA, im.Callback{Object: im.CallbackTask, ID: fmt.Sprint(t.ID), Option: im.OptionStop}))
		return
	}
	f.send(f.quoting(chatA, f.cardOf(f.lastRoundOf(t.ID)), "停止"))
}

// paused waits until the run is no longer running: a Kiro run ended paused,
// or a Codex judge is held on the approval.
func (f *fixture) settled(c combo, l *live) {
	f.t.Helper()
	if c.ex == task.Kiro {
		f.eventually("the Kiro run paused", func() bool {
			return f.str(`SELECT state FROM run WHERE id=?`, l.req.Run) == string(task.RunPausedForApproval)
		})
		return
	}
	f.eventually("the Codex judge held, the round clock stopped", func() bool {
		return f.count(`SELECT COUNT(*) FROM round r JOIN run x ON x.round_id = r.id WHERE x.id=? AND r.last_output_at IS NULL`, l.req.Run) == 1
	})
}

// continued returns the run that goes on after a decision: Kiro starts a
// continuation run; Codex goes on in the same run.
func (f *fixture) continued(c combo, l *live) *live {
	f.t.Helper()
	if c.ex == task.Kiro {
		return f.started(task.Kiro)
	}
	return l
}

func hasPrefix(s, p string) bool { return strings.HasPrefix(s, p) }

func checkf(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Errorf(format, args...)
	}
}
