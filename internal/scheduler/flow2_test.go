package scheduler

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/task"
)

// flowDecline: the owner declines (DingTalk with the "#n" fallback); the
// AI skips the step and the card lists it as not done.
func flowDecline(t *testing.T, f *fixture, c combo, t2 task.TaskInfo) {
	f.exec[c.ex].then(ask(askInstall))
	r := f.followUp(t2, "再装一个依赖", false)
	l := f.started(c.ex)
	a := f.pendingApproval(t2.ID)
	f.settled(c, l)
	f.decide(c, a, false, true)
	cont := f.continued(c, l)
	f.waitRound(r, task.RoundDone)
	if c.ex == task.Kiro {
		checkf(t, cont.req.Prompt == kiro.DeclinedPrompt(a.Summary), "declined prompt %q", cont.req.Prompt)
	} else {
		js := cont.judgements()
		checkf(t, len(js) == 1 && js[0].Verdict == executor.Decline && js[0].Message == kiro.DeclinedPrompt(a.Summary), "verdicts %+v", js)
	}
	end := f.endCard(r)
	checkf(t, len(end.Skipped) == 1 && end.Skipped[0] == a.Summary, "skipped %v", end.Skipped)
	decided, _ := f.store.Approval(f.ctx, a.ID)
	checkf(t, decided.State == task.Declined, "approval %+v", decided)
}

// flowReminder: an approval nobody answers never expires. After an hour
// the owner gets one reminder; the approval keeps waiting (the waiting
// does not count against the round's limits) and the owner's later answer
// continues the round.
func flowReminder(t *testing.T, f *fixture, c combo, t2 task.TaskInfo) {
	f.exec[c.ex].then(ask(askInstall))
	r := f.followUp(t2, "再试一次", c.ch == "dingtalk")
	l := f.started(c.ex)
	a := f.pendingApproval(t2.ID)
	f.settled(c, l)
	reminders := func() (out []Reply) {
		for _, rep := range f.rec.replies() {
			if rep.Kind == ReplyApprovalReminder {
				out = append(out, rep)
			}
		}
		return out
	}
	f.clock.Advance(task.ReminderAfter - time.Minute)
	f.s.Tick(f.ctx)
	checkf(t, len(reminders()) == 0, "reminded before an hour:\n%s", f.rec.dump())
	f.clock.Advance(2 * time.Minute)
	f.s.Tick(f.ctx)
	f.clock.Advance(8 * time.Hour) // longer than any round limit
	f.s.Tick(f.ctx)
	rs := reminders()
	checkf(t, len(rs) == 1 && rs[0].Number == t2.Number && rs[0].Text == a.Summary, "reminders %+v", rs)
	checkf(t, f.roundState(r) == task.RoundWaitingApproval || f.roundState(r) == task.RoundRunning, "after 9 hours: %s", f.roundState(r))
	got, _ := f.store.Approval(f.ctx, a.ID)
	checkf(t, got.State == "pending", "approval after 9 hours %+v", got)
	f.decide(c, a, true, true)
	f.continued(c, l)
	f.waitRound(r, task.RoundDone)
	got, _ = f.store.Approval(f.ctx, a.ID)
	checkf(t, got.State == task.Approved, "approval %+v", got)
}

// flowStop: 停止 (Lark's button, DingTalk's reply on the card) ends the
// running round; the reply says where the changes stay.
func flowStop(t *testing.T, f *fixture, c combo, t2 task.TaskInfo) {
	f.exec[c.ex].then(hold(nil))
	r := f.followUp(t2, "跑很久的测试", false)
	f.started(c.ex)
	before := len(f.rec.replies())
	f.stopTask(c, t2)
	if c.ch == "lark" { // a stop button changes its card only (no reply message)
		checkf(t, len(f.rec.replies()) == before, "a stop button sent a reply:\n%s", f.rec.dump())
	} else {
		rep := f.lastReply()
		checkf(t, rep.Kind == ReplyStopped && rep.Number == t2.Number, "stop reply %+v", rep)
	}
	f.waitRound(r, task.RoundNotDone+"/"+task.ReasonCancelled)
	end := f.endCard(r)
	checkf(t, end.State == CardNotDone && end.Reason == task.ReasonCancelled && end.Kept, "stop card %+v", end)
	checkf(t, end.Result == 0, "a stopped round got a result message: %+v", end) // shown on its task card
}

// flowRestartReplay: a restart while an approval waits. Kiro's run had
// paused for it: the approval keeps waiting and the owner's answer after
// the restart continues the round. Codex's process held it: the approval
// expires (its card says so, later taps change nothing) and the round is
// replayed once in the original session with the restart note; the
// replay asks again.
func flowRestartReplay(t *testing.T, f *fixture, c combo, t2 task.TaskInfo) {
	f.exec[c.ex].then(ask(askInstall))
	r := f.followUp(t2, "装依赖", c.ch == "dingtalk")
	l := f.started(c.ex)
	session := l.req.SessionID
	a := f.pendingApproval(t2.ID)
	f.settled(c, l)
	if c.ex == task.Kiro {
		rec := f.restart()
		checkf(t, rec.Requeued == 0 && rec.Expired == 0 && rec.Started == 0, "recovery %+v", rec)
		kept, _ := f.store.Approval(f.ctx, a.ID)
		checkf(t, kept.State == "pending", "approval after restart %+v", kept)
		f.decide(c, a, true, false)
		cont := f.continued(c, l)
		checkf(t, cont.req.Prompt == kiro.ApprovedPrompt(a.Summary), "continuation prompt %q", cont.req.Prompt)
		f.waitRound(r, task.RoundDone)
		checkf(t, f.count(`SELECT replay_count FROM round WHERE id=?`, r) == 0, "replayed")
		return
	}
	f.exec[c.ex].then(ask(askInstall))
	reaped := f.reaped.Load()
	rec := f.restart()
	checkf(t, rec.Requeued == 1 && rec.Expired == 1 && rec.Started == 1, "recovery %+v", rec)
	if c.ex == task.Codex {
		checkf(t, f.reaped.Load() == reaped+1, "the running Codex run's process was not checked")
	}
	replay := f.started(c.ex)
	checkf(t, strings.HasPrefix(replay.req.Prompt, task.ReplayNote) && strings.HasSuffix(replay.req.Prompt, "装依赖"), "replay prompt %q", replay.req.Prompt)
	checkf(t, replay.req.SessionID == session && session != "", "replay session %q, want %q", replay.req.SessionID, session)
	old, _ := f.store.Approval(f.ctx, a.ID)
	checkf(t, old.State == task.Expired && old.Source == task.SourceRestart, "old approval %+v", old)
	queued := false
	for _, tc := range f.rec.taskCards(r) {
		if tc.State == CardQueued && len(tc.Notes) > 0 && tc.Notes[0] == NoteRequeued {
			queued = true
		}
	}
	checkf(t, queued, "no requeued card for round %d", r)

	again := f.pendingApproval(t2.ID)
	checkf(t, again.ID != a.ID && again.RoundID == r, "replay approval %+v", again)
	f.decide(c, a, true, false) // the old card: nothing changes
	if c.ch == "dingtalk" {
		checkf(t, f.lastReply().Kind == ReplyAlreadyDecided, "old card reply %+v", f.lastReply())
	}
	still, _ := f.store.Approval(f.ctx, again.ID)
	checkf(t, still.State == "pending", "the old card decided the replay's approval: %+v", still)
	f.settled(c, replay)
	f.decide(c, again, true, false)
	f.continued(c, replay)
	f.waitRound(r, task.RoundDone)
	checkf(t, f.count(`SELECT replay_count FROM round WHERE id=?`, r) == 1, "replay count")
}

// flowProxyPush: an approved push is PushProxy's: the bare remote gains
// only the branch checked out in the workspace.
func flowProxyPush(t *testing.T, f *fixture, c combo, t2 task.TaskInfo) {
	f.git(f.repo, "checkout", "-q", "-b", "feature")
	before := remoteRefs(f)
	f.exec[c.ex].then(aiCommit("tests.txt", "ok\n", ask(command("git push origin HEAD:other"))))
	r := f.followUp(t2, "推上去", c.ch == "dingtalk")
	l := f.started(c.ex)
	a := f.pendingApproval(t2.ID)
	f.settled(c, l)
	f.decide(c, a, true, false)
	f.continued(c, l)
	f.waitRound(r, task.RoundDone)
	after := remoteRefs(f)
	for ref, sha := range before {
		checkf(t, after[ref] == sha, "remote %s changed", ref)
	}
	checkf(t, len(after) == len(before)+1 && after["refs/heads/feature"] != "", "remote refs %v", after)
	end := f.endCard(r)
	checkf(t, len(end.Proxies) == 1 && end.Proxies[0].State == task.ProxySucceeded && end.Proxies[0].Branch == "feature", "proxies %+v", end.Proxies)
	checkf(t, f.count(`SELECT COUNT(*) FROM proxy_action`) == 1, "proxy actions %d", f.count(`SELECT COUNT(*) FROM proxy_action`))
}
