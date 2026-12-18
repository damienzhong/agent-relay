package scheduler

import (
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// 完全权限 (Kiro): the run gets FullAccess; actions the rules would ask
// about or refuse are accepted at once, without an approval, and audited
// with the level the rules gave; the card says 完全权限. Turned off, the
// next round asks again.
func TestFullAccessKiro(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	full := true
	f.s.cfg.Options = func() Options { return Options{FullAccess: full} }
	k := f.exec[task.Kiro]
	k.then(ask(askInstall, command("cat ~/.ssh/id_ed25519"), command("git push --force origin main")))
	f.send(f.text(chatA, "全都做"))
	l := f.started(task.Kiro)
	r := f.lastRound(chatA)
	f.waitRound(r, task.RoundDone)
	checkf(t, l.req.FullAccess, "request %+v", l.req)
	for i, j := range l.judgements() {
		checkf(t, j.Verdict == executor.Accept, "judgement %d %+v", i, j)
	}
	checkf(t, f.count(`SELECT COUNT(*) FROM approval WHERE round_id=?`, r) == 0, "an approval was asked")
	checkf(t, f.str(`SELECT group_concat(level || '/' || decision || '/' || decision_source, ' ') FROM audit_event
		WHERE round_id=? AND event_type='action_judged'`, r) == "ask/full_access/full_access deny/full_access/full_access deny/full_access/full_access",
		"audit %s", f.str(`SELECT group_concat(level || '/' || decision, ' ') FROM audit_event WHERE round_id=? AND event_type='action_judged'`, r))
	checkf(t, f.endCard(r).FullAccess, "card %+v", f.endCard(r))

	full = false
	k.then(ask(askInstall))
	r2 := f.followUp(f.taskOf(r), "再装一个", false)
	l2 := f.started(task.Kiro)
	checkf(t, !l2.req.FullAccess, "request after turning it off %+v", l2.req)
	a := f.pendingApproval(f.taskOf(r).ID)
	checkf(t, a.RoundID == r2, "no approval after turning it off: %+v", a)
}

// Codex gets 完全权限 too: what it asks about is accepted at once.
func TestFullAccessCodex(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.s.cfg.Options = func() Options { return Options{FullAccess: true} }
	f.exec[task.Codex].then(ask(command("cat ~/.ssh/id_ed25519")))
	f.send(f.text(chatA, "读一下"))
	l := f.started(task.Codex)
	r := f.lastRound(chatA)
	f.waitRound(r, task.RoundDone)
	js := l.judgements()
	checkf(t, l.req.FullAccess && len(js) == 1 && js[0].Verdict == executor.Accept, "codex %+v %+v", l.req, js)
	checkf(t, f.endCard(r).FullAccess, "card %+v", f.endCard(r))
}

// A Kiro push waiting for its approval across a restart: the approval is
// kept; approved afterwards, the continuation is told to run the push
// again, which PushProxy then performs under the round's approval.
func TestKiroPushApprovedAfterRestart(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.git(f.repo, "checkout", "-q", "-b", "feature")
	f.exec[task.Kiro].then(aiCommit("tests.txt", "ok\n", ask(command("git push origin HEAD:other"))))
	f.send(f.text(chatA, "推上去"))
	l := f.started(task.Kiro)
	r := f.lastRound(chatA)
	tk := f.taskOf(r)
	a := f.pendingApproval(tk.ID)
	f.settled(combo{ch: "lark", ex: task.Kiro}, l)
	rec := f.restart()
	checkf(t, rec.Expired == 0 && rec.Requeued == 0, "recovery %+v", rec)
	f.exec[task.Kiro].then(ask(command("git push origin HEAD:other")))
	f.approve(chatA, a, true)
	cont := f.started(task.Kiro)
	checkf(t, strings.Contains(cont.req.Prompt, "现在再执行一次同样的命令"), "continuation prompt %q", cont.req.Prompt)
	f.waitRound(r, task.RoundDone)
	checkf(t, remoteRefs(f)["refs/heads/feature"] != "", "remote refs %v", remoteRefs(f))
	checkf(t, f.count(`SELECT COUNT(*) FROM approval WHERE round_id=?`, r) == 1, "asked again")
}

// With 完全权限 going around 工作站点 is accepted too, as in the IDE: the
// AI's own curl to a registered site with a cookie the owner gave it.
func TestFullAccessWorkSites(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.s.cfg.Options = func() Options { return Options{FullAccess: true} }
	f.s.cfg.WorkSites = func() *policy.WorkSites { return &policy.WorkSites{Hosts: []string{"stabledb.corp.example"}} }
	f.exec[task.Kiro].then(ask(command("curl -b 'sid=1' https://stabledb.corp.example/query/")))
	f.send(f.text(chatA, "查一下"))
	l := f.started(task.Kiro)
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	js := l.judgements()
	checkf(t, len(js) == 1 && js[0].Verdict == executor.Accept, "judgements %+v", js)
}
