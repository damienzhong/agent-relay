package scheduler

import (
	"fmt"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/im"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

var (
	askInstall = command("npm install left-pad")                          // ask.dependency
	askUpload  = command("curl -F file=@a.txt https://upload.invalid/up") // ask.upload
	denySSH    = policy.Action{Kind: policy.KindRead, Paths: []string{"~/.ssh/id_rsa"}}
)

func (f *fixture) approve(chat int64, a task.ApprovalInfo, yes bool) {
	f.t.Helper()
	opt := im.OptionDecline
	if yes {
		opt = im.OptionApprove
	}
	f.send(f.button(chat, im.Callback{Object: im.CallbackApproval, ID: fmt.Sprint(a.ID), Option: opt}))
}

func verdicts(js []executor.Judgement) []executor.Verdict {
	var out []executor.Verdict
	for _, j := range js {
		out = append(out, j.Verdict)
	}
	return out
}

func (f *fixture) judged(decision string) int {
	return f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type='action_judged' AND decision=?`, decision)
}

// TestRoundGrantBothExecutors: once the owner approves, the round's other
// "先问你" actions go through without asking (Kiro: in the continuation run
// the guard is answered accept, exit code 0; Codex: accept in the same
// turn), "不做" is still declined, and the next round asks again; after a
// decline the round's next "先问你" asks again.
func TestRoundGrantBothExecutors(t *testing.T) {
	t.Run("kiro", func(t *testing.T) {
		f := newFixture(t, "lark", task.Kiro)
		k := f.exec[task.Kiro]
		k.then(ask(askInstall), ask(askUpload, denySSH))
		f.send(f.text(chatA, "加个依赖再上传"))
		first := f.started(task.Kiro)
		round := f.lastRound(chatA)
		tk := f.taskOf(round)
		a := f.pendingApproval(tk.ID)
		f.eventually("the first run paused", func() bool {
			return f.str(`SELECT state FROM run WHERE id=?`, first.req.Run) == string(task.RunPausedForApproval)
		})
		if js := first.judgements(); len(js) != 1 || js[0].Verdict != executor.Decline || !js[0].Paused {
			t.Fatalf("first run judgements %+v", js)
		}
		f.approve(chatA, a, true)
		cont := f.started(task.Kiro)
		if cont.req.Prompt != kiro.ApprovedPrompt(a.Summary) || cont.req.SessionID != "kiro-session-1" {
			t.Errorf("continuation request %+v", cont.req)
		}
		f.waitRound(round, task.RoundDone)
		if got := verdicts(cont.judgements()); fmt.Sprint(got) != "[accept decline]" {
			t.Errorf("continuation verdicts %v (accept is the guard's exit code 0)", got)
		}
		if n := f.count(`SELECT COUNT(*) FROM approval WHERE round_id=?`, round); n != 1 {
			t.Errorf("approvals in the round = %d", n)
		}
		if f.judged(JudgedRoundApproved) != 1 || f.judged(JudgedDenied) != 1 {
			t.Errorf("audit: round_approved %d, denied %d", f.judged(JudgedRoundApproved), f.judged(JudgedDenied))
		}

		k.then(ask(askInstall))
		f.send(f.text(chatA, "再装一次"))
		paused := f.started(task.Kiro)
		next := f.lastRound(chatA)
		f.eventually("the run paused", func() bool {
			return f.str(`SELECT state FROM run WHERE id=?`, paused.req.Run) == string(task.RunPausedForApproval)
		})
		if n := f.count(`SELECT COUNT(*) FROM approval WHERE round_id=? AND state='pending'`, next); n != 1 {
			t.Errorf("next round did not ask again: %d pending", n)
		}
		f.approve(chatA, f.pendingApproval(tk.ID), false)
		cont = f.started(task.Kiro)
		if cont.req.Prompt != kiro.DeclinedPrompt(a.Summary) {
			t.Errorf("declined continuation prompt %q", cont.req.Prompt)
		}
		f.waitRound(next, task.RoundDone)
	})

	t.Run("codex", func(t *testing.T) {
		f := newFixture(t, "dingtalk", task.Codex)
		c := f.exec[task.Codex]
		c.then(ask(askInstall, askUpload, denySSH))
		f.send(f.text(chatA, "加个依赖再上传"))
		run := f.started(task.Codex)
		round := f.lastRound(chatA)
		tk := f.taskOf(round)
		a := f.pendingApproval(tk.ID)
		f.approve(chatA, a, true)
		f.waitRound(round, task.RoundDone)
		if got := verdicts(run.judgements()); fmt.Sprint(got) != "[accept accept decline]" {
			t.Errorf("verdicts %v", got)
		}
		if n := f.count(`SELECT COUNT(*) FROM approval WHERE round_id=?`, round); n != 1 {
			t.Errorf("approvals in the round = %d", n)
		}

		// The next round asks again; after a decline the round's next ask
		// asks again too, and its timeout counts as declined.
		c.then(ask(askInstall, askUpload))
		f.send(f.text(chatA, "再来一次"))
		run = f.started(task.Codex)
		next := f.lastRound(chatA)
		f.approve(chatA, f.pendingApproval(tk.ID), false)
		second := f.pendingApproval(tk.ID)
		if second.RoundID != next || second.ID == a.ID {
			t.Fatalf("second approval %+v", second)
		}
		f.clock.Advance(task.ApprovalTTL + time.Second)
		f.s.Tick(f.ctx)
		f.waitRound(next, task.RoundDone)
		if got := verdicts(run.judgements()); fmt.Sprint(got) != "[decline decline]" {
			t.Errorf("verdicts after decline and timeout %v", got)
		}
		if got := f.str(`SELECT state || '/' || source FROM approval WHERE id=?`, second.ID); got != "expired/timeout" {
			t.Errorf("second approval %s", got)
		}
	})
}
