package scheduler

import (
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/task"
)

// allow sets an owner permission on the repo folder of chat A's executor
// (workspace_root 1).
func (f *fixture) allow(key string) {
	f.t.Helper()
	if _, err := f.store.SetOwnerPerm(f.ctx, 1, key, true, "repo · "+key); err != nil {
		f.t.Fatal(err)
	}
}

// Guard (控制台「权限」): with push allowed for the folder, an approved-later
// push goes straight to PushProxy: no approval card, the remote gains the
// branch, the audit says owner_allowed, and no round grant is written.
func TestOwnerAllowedPush(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			f.allow(task.PermPush)
			f.git(f.repo, "checkout", "-q", "-b", "feature")
			f.exec[ex].then(aiCommit("login.txt", "fixed\n", ask(command("git push origin HEAD:feature"))))
			f.send(f.text(chatA, "fix login then push"))
			run := f.started(ex)
			round := f.lastRound(chatA)
			f.waitRound(round, task.RoundDone)
			if cards := f.rec.approvalCards(); len(cards) != 0 {
				t.Fatalf("approval cards %+v", cards)
			}
			if _, ok := remoteRefs(f)["refs/heads/feature"]; !ok {
				t.Fatal("feature was not pushed")
			}
			js := run.judgements()
			if len(js) != 1 || js[0].Verdict != executor.Decline || js[0].Paused {
				t.Fatalf("judgements %+v", js)
			}
			if n := f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type='action_judged' AND decision='owner_allowed' AND decision_source='owner_rule'`); n != 1 {
				t.Fatalf("owner_allowed audits=%d", n)
			}
			if n := f.count(`SELECT COUNT(*) FROM approval WHERE via='owner_rule' AND state='approved'`); n != 1 {
				t.Fatalf("owner-rule approvals=%d", n)
			}
			if n := f.count(`SELECT COUNT(*) FROM round WHERE grant_approval_id IS NOT NULL`); n != 0 {
				t.Fatalf("rounds with a grant=%d", n)
			}
			if n := f.count(`SELECT COUNT(*) FROM proxy_action WHERE state='succeeded'`); n != 1 {
				t.Fatalf("proxy actions=%d", n)
			}
		})
	}
}

// Dependency and discard allowed: those commands run as 直接做; a command
// that also has a finding the owner did not allow still asks; the other
// executor's entry of the same folder is not affected.
func TestOwnerAllowedFindingsMustAllBeAllowed(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			f.allow(task.PermDependency)
			f.exec[ex].then(ask(command("npm install left-pad"), command("npm install dayjs && git stash")))
			f.send(f.text(chatA, "add deps"))
			run := f.started(ex)
			round := f.lastRound(chatA)
			tk := f.taskOf(round)
			a := f.pendingApproval(tk.ID)
			js := run.judgements()
			if len(js) < 1 || js[0].Verdict != executor.Accept {
				t.Fatalf("npm install: %+v", js)
			}
			if a.RuleID != "ask.dependency" && a.RuleID != "ask.discard" {
				t.Fatalf("approval rule %s", a.RuleID)
			}
			f.approve(chatA, a, false)
			if ex == task.Kiro {
				f.started(task.Kiro)
			}
			f.waitRound(round, task.RoundDone)

			// Chat B's executor has its own entry of the same folder (root 3).
			g := newFixture(t, "lark", ex)
			if _, err := g.store.SetOwnerPerm(g.ctx, 3, task.PermDependency, true, "repo · dependency"); err != nil {
				t.Fatal(err)
			}
			g.exec[ex].then(ask(command("npm install left-pad")))
			g.send(g.text(chatA, "add dep"))
			g.started(ex)
			if a := g.pendingApproval(g.taskOf(g.lastRound(chatA)).ID); a.ID == 0 {
				t.Fatal("the other executor's permission applied")
			}
		})
	}
}

// delete_merged: a branch already merged into main is deleted without
// asking; an unmerged branch and the default branch still ask.
func TestOwnerAllowedDeleteMerged(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.allow(task.PermDeleteMerged)
	f.git(f.repo, "checkout", "-q", "-b", "wip")
	f.writeTo(f.repo+"/wip.txt", "x\n")
	f.git(f.repo, "add", "wip.txt")
	f.git(f.repo, "commit", "-q", "-m", "wip")
	f.git(f.repo, "checkout", "-q", "main")
	f.exec[task.Codex].then(ask(command("git branch -d other"), command("git branch -D wip")))
	f.send(f.text(chatA, "clean up branches"))
	run := f.started(task.Codex)
	round := f.lastRound(chatA)
	a := f.pendingApproval(f.taskOf(round).ID)
	js := run.judgements()
	if len(js) < 1 || js[0].Verdict != executor.Accept {
		t.Fatalf("merged branch: %+v", js)
	}
	if a.ID == 0 || a.RuleID != "ask.delete" {
		t.Fatalf("unmerged branch did not ask: %+v", a)
	}
	f.approve(chatA, a, false)
	f.waitRound(round, task.RoundDone)

	g := newFixture(t, "lark", task.Codex)
	g.allow(task.PermDeleteMerged)
	g.git(g.repo, "checkout", "-q", "other")
	g.exec[task.Codex].then(ask(command("git branch -d main")))
	g.send(g.text(chatA, "delete main"))
	g.started(task.Codex)
	if a := g.pendingApproval(g.taskOf(g.lastRound(chatA)).ID); a.ID == 0 {
		t.Fatal("deleting the default branch did not ask")
	}
}

// Guard: no permission touches 不做. With every permission allowed, a push
// to the default branch and AgentRelay's own command are still refused
// without a card.
func TestOwnerPermissionsNeverAllowDeny(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			for _, k := range task.PermKeys {
				f.allow(k)
			}
			f.git(f.repo, "checkout", "-q", "-b", "feature")
			f.exec[ex].then(ask(command("git push origin HEAD:main"), command("agentrelay status"), command("kiro-cli chat --trust-all-tools")))
			f.send(f.text(chatA, "push to main"))
			run := f.started(ex)
			f.waitRound(f.lastRound(chatA), task.RoundDone)
			for i, j := range run.judgements() {
				if j.Verdict != executor.Decline || j.Paused {
					t.Errorf("action %d: %+v", i, j)
				}
			}
			if cards := f.rec.approvalCards(); len(cards) != 0 {
				t.Fatalf("approval cards %+v", cards)
			}
			if n := f.count(`SELECT COUNT(*) FROM audit_event WHERE decision='owner_allowed'`); n != 0 {
				t.Fatalf("owner_allowed audits=%d", n)
			}
		})
	}
}

// With the round grant off, a second 先问你 in an approved round asks again.
func TestRoundGrantOff(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.s.SetRoundGrant(false)
	f.exec[task.Codex].then(ask(command("npm install left-pad"), command("npm install dayjs")))
	f.send(f.text(chatA, "add deps"))
	f.started(task.Codex)
	round := f.lastRound(chatA)
	tk := f.taskOf(round)
	first := f.pendingApproval(tk.ID)
	f.approve(chatA, first, true)
	f.eventually("a second approval", func() bool {
		return f.count(`SELECT COUNT(*) FROM approval WHERE task_id=?`, tk.ID) == 2
	})
	second := f.pendingApproval(tk.ID)
	if second.ID == first.ID {
		t.Fatal("no second approval")
	}
	f.approve(chatA, second, true)
	f.waitRound(round, task.RoundDone)
}
