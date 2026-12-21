package scheduler

import (
	"context"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// 「和 IDE 一样」 (Kiro, the owner's default): the run gets Loose; what the
// IDE would just do is accepted at once (a new dependency, a simulator
// command), and the owner's list is asked about instead of refused (a key
// read). Codex keeps its sandbox and its rules.
func TestLooseKiro(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.s.cfg.Options = func() Options { return Options{Loose: true} }
	k := f.exec[task.Kiro]
	k.then(ask(askInstall, command("xcrun simctl list devices"), command("cat ~/.ssh/id_ed25519")))
	f.send(f.text(chatA, "看看模拟器"))
	l := f.started(task.Kiro)
	r := f.lastRound(chatA)
	a := f.pendingApproval(f.taskOf(r).ID)
	checkf(t, l.req.Loose && !l.req.FullAccess, "request %+v", l.req)
	checkf(t, a.RoundID == r, "the key read was not asked about: %+v", a)
	js := l.judgements()
	checkf(t, len(js) >= 2 && js[0].Verdict == executor.Accept && js[1].Verdict == executor.Accept, "judgements %+v", js)
}

func TestLooseNotForCodex(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.s.cfg.Options = func() Options { return Options{Loose: true} }
	f.exec[task.Codex].then(ask(command("cat ~/.ssh/id_ed25519")))
	f.send(f.text(chatA, "读一下"))
	l := f.started(task.Codex)
	r := f.lastRound(chatA)
	f.waitRound(r, task.RoundDone)
	js := l.judgements()
	checkf(t, !l.req.Loose && len(js) == 1 && js[0].Verdict == executor.Decline, "codex %+v %+v", l.req, js)
}

type ownerErr string

func (e ownerErr) Error() string { return string(e) }
func (e ownerErr) Owner() string { return string(e) }

// 「/ws 项目名」 for a project not added yet: AddWorkspace adds it and the
// chat switches there; when it cannot, its reason is the reply.
func TestSwitchToAProjectNotAddedYet(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	var asked []string
	f.s.cfg.AddWorkspace = func(_ context.Context, exec task.Executor, q string) (int64, error) {
		asked = append(asked, string(exec)+":"+q)
		if q == "missing" {
			return 0, ownerErr("没找到叫「missing」的项目")
		}
		f.sql(`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at) VALUES (9, ?, 'huiying', '', 'plain', 'plain', '', 0)`, string(exec))
		f.sql(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, login_path, added_at) VALUES (9, 0, ?, 'plain', NULL, '', 0)`, f.plain)
		return 9, nil
	}
	f.send(f.text(chatA, "/ws huiying"))
	f.idle()
	r := f.lastReply()
	checkf(t, r.Kind == ReplyWorkspaceSwitched && r.Changed && r.Workspace != nil && r.Workspace.ID == 9, "reply %+v", r)
	checkf(t, f.count(`SELECT COUNT(*) FROM chat_state WHERE binding_id=1 AND current_workspace_id=9`) == 1, "the chat did not switch")
	f.send(f.text(chatA, "/ws missing"))
	f.idle()
	r = f.lastReply()
	checkf(t, r.Kind == ReplyWorkspaceUnknown && r.Reason == "没找到叫「missing」的项目", "reply %+v", r)
	checkf(t, len(asked) == 2 && asked[0] == "kiro:huiying", "asked %v", asked)
	// A workspace already added is switched to without asking.
	f.send(f.text(chatA, "/ws notes"))
	f.idle()
	checkf(t, len(asked) == 2 && f.lastReply().Kind == ReplyWorkspaceSwitched && !f.lastReply().Changed, "asked %v reply %+v", asked, f.lastReply())
}

// A group the owner turned to 直接做 under 「和 IDE 一样」 is accepted at
// once; passwords and keys are still asked about.
func TestLooseAllowGroup(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.s.cfg.Options = func() Options { return Options{Loose: true, LooseAllow: map[string]bool{"sudo": true}} }
	k := f.exec[task.Kiro]
	k.then(ask(command("sudo true"), command("cat ~/.ssh/id_ed25519")))
	f.send(f.text(chatA, "装一下"))
	l := f.started(task.Kiro)
	r := f.lastRound(chatA)
	a := f.pendingApproval(f.taskOf(r).ID)
	js := l.judgements()
	checkf(t, len(js) >= 1 && js[0].Verdict == executor.Accept, "sudo %+v", js)
	checkf(t, a.RoundID == r, "the key read was not asked about: %+v", a)
}

// An approval says what the AI wants to do itself: the command (credentials
// screened, one line), or the files with home as ~; the rule's category
// only when there is neither.
func TestDescribeAction(t *testing.T) {
	s := &Scheduler{cfg: Config{Home: "/Users/me"}}
	d := policy.Decision{Rule: policy.RuleDelete, Target: "rm: unknown"}
	if got := s.describeAction(d, policy.Action{Kind: policy.KindCommand, Command: "rm -rf $TMPDIR/build\n  && echo ok"}); got != SummaryCommand+"rm -rf $TMPDIR/build && echo ok" {
		t.Errorf("command: %q", got)
	}
	if got := s.describeAction(d, policy.Action{Kind: policy.KindCommand, Command: "curl -H 'Authorization: Bearer abcdefghijklmnopqrstuvwxyz0123' https://x"}); strings.Contains(got, "abcdefghijklmnop") {
		t.Errorf("token shown: %q", got)
	}
	if got := s.describeAction(d, policy.Action{Kind: policy.KindDelete, Paths: []string{"/Users/me/notes/a.txt", "/tmp/b"}}); got != "删除 ~/notes/a.txt、/tmp/b" {
		t.Errorf("paths: %q", got)
	}
	if got := s.describeAction(d, policy.Action{Kind: policy.KindTool, RawTool: "x"}); got != describe(d) {
		t.Errorf("fallback: %q", got)
	}
}

// A Kiro round without --model names the account's default model on its
// cards (「默认模型」 told the owner nothing); the run itself keeps no model.
func TestCardsNameTheDefaultModel(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	k := f.exec[task.Kiro]
	k.mu.Lock()
	k.defModel = "auto"
	k.mu.Unlock()
	k.then(reply("好了", 5, "", 0.1))
	f.send(f.text(chatA, "看看"))
	l := f.started(task.Kiro)
	r := f.lastRound(chatA)
	f.waitRound(r, task.RoundDone)
	checkf(t, l.req.Model == "", "request model %q", l.req.Model)
	checkf(t, f.endCard(r).Model == "auto", "card %+v", f.endCard(r))
}

// 「和 IDE 一样」 with every 直接做 group and every per-folder permission on:
// deleting the workspace or a folder that contains it, deleting all of /tmp,
// and throwing away the changes of another repository, still send an
// approval card; the
// workspace's own git and deleting in it are done at once.
func TestLooseAsksAncestorAndDiscardElsewhere(t *testing.T) {
	all := map[string]bool{policy.GroupPush: true, policy.GroupDeploy: true, policy.GroupUpload: true, policy.GroupDelete: true, policy.GroupSudo: true}
	for _, c := range []struct {
		name, cmd, rule string
	}{
		{"parent folder", "rm -rf {root}/", policy.RuleDeleteAncestor},
		{"parent folder relative", "cd {repo} && rm -rf ..", policy.RuleDeleteAncestor},
		{"the workspace itself", "rm -rf {repo}/", policy.RuleDeleteAncestor},
		{"parent folder wildcard", "cd {repo} && rm -rf ../*", policy.RuleDeleteAncestor},
		{"parent folder wildcard in the parent", "cd {root} && rm -rf rep*", policy.RuleDeleteAncestor},
		{"another repository", "git -C {root}/notes checkout -- .", policy.RuleDiscardOther},
		{"another repository relative", "cd {repo} && git -C ../notes clean -fd", policy.RuleDiscardOther},
		{"all of /tmp", "rm -rf /tmp/*", policy.RuleDeleteTmp},
		{"all of /private/tmp", "find /private/tmp -delete", policy.RuleDeleteTmp},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, "lark", task.Kiro)
			f.s.cfg.Options = func() Options { return Options{Loose: true, LooseAllow: all} }
			for _, k := range task.PermKeys {
				f.allow(k)
			}
			cmd := strings.NewReplacer("{root}", f.root, "{repo}", f.repo).Replace(c.cmd)
			f.exec[task.Kiro].then(ask(command("git reset --hard"), command("rm -rf ./build"), command(cmd)))
			f.send(f.text(chatA, "清理一下"))
			l := f.started(task.Kiro)
			r := f.lastRound(chatA)
			a := f.pendingApproval(f.taskOf(r).ID)
			// The approval is stored before the judge returns its verdict.
			f.eventually("three judgements", func() bool { return len(l.judgements()) == 3 })
			js := l.judgements()
			checkf(t, js[0].Verdict == executor.Accept && js[1].Verdict == executor.Accept, "judgements %+v", js)
			checkf(t, js[2].Verdict == executor.Decline && js[2].Paused, "%q: %+v", cmd, js[2])
			checkf(t, a.RoundID == r && a.RuleID == c.rule, "%q: approval %+v", cmd, a)
			checkf(t, len(f.rec.approvalCards()) == 1, "cards %+v", f.rec.approvalCards())
		})
	}
}
