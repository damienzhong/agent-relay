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

// flowTimeout: an approval nobody answers expires after 30 minutes as
// declined (the waiting does not count against the round's limits).
func flowTimeout(t *testing.T, f *fixture, c combo, t2 task.TaskInfo) {
	f.exec[c.ex].then(ask(askInstall))
	r := f.followUp(t2, "再试一次", c.ch == "dingtalk")
	l := f.started(c.ex)
	a := f.pendingApproval(t2.ID)
	f.settled(c, l)
	f.clock.Advance(task.ApprovalTTL - time.Minute)
	f.s.Tick(f.ctx)
	checkf(t, f.roundState(r) == task.RoundWaitingApproval || f.roundState(r) == task.RoundRunning, "before 30 minutes: %s", f.roundState(r))
	f.clock.Advance(2 * time.Minute)
	f.s.Tick(f.ctx)
	cont := f.continued(c, l)
	f.waitRound(r, task.RoundDone)
	got, _ := f.store.Approval(f.ctx, a.ID)
	checkf(t, got.State == task.Expired && got.Source == task.SourceTimeout, "approval %+v", got)
	if c.ex == task.Kiro {
		checkf(t, cont.req.Prompt == kiro.DeclinedPrompt(a.Summary), "timeout prompt %q", cont.req.Prompt)
	} else {
		// Codex: decline, with the same words as Kiro's continuation for
		// turn/steer (design「确认请求」).
		js := cont.judgements()
		checkf(t, len(js) == 1 && js[0].Verdict == executor.Decline && js[0].Message == kiro.DeclinedPrompt(a.Summary), "timeout verdicts %+v", js)
	}
	cards := f.rec.approvalCards()
	checkf(t, cards[len(cards)-1].State == task.Expired && cards[len(cards)-1].Source == task.SourceTimeout, "approval card %+v", cards[len(cards)-1])
	f.eventually("the end in a result message (design「卡片」结果消息)", func() bool {
		for _, n := range f.rec.intents() {
			if tc, ok := n.(TaskCard); ok && tc.RoundID == r && tc.State == CardDone && tc.Result != 0 && tc.Result != tc.CardID {
				return f.count(`SELECT COUNT(*) FROM card WHERE id=? AND kind='reminder'`, tc.Result) == 1
			}
		}
		return false
	})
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

// flowRestartReplay: a restart while an approval waits expires it (its
// card says so, later taps change nothing) and replays the round once in
// the original session with the restart note; the replay asks again.
func flowRestartReplay(t *testing.T, f *fixture, c combo, t2 task.TaskInfo) {
	f.exec[c.ex].then(ask(askInstall))
	r := f.followUp(t2, "装依赖", c.ch == "dingtalk")
	l := f.started(c.ex)
	session := l.req.SessionID
	a := f.pendingApproval(t2.ID)
	f.settled(c, l)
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
