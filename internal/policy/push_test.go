package policy

import "testing"

// pushCase is one command with the full expected decision, including the
// proxy fields (kind "" means not proxied).
type pushCase struct {
	in, cwd string
	want    Level
	rule    string
	kind    ProxyKind
	remote  string
}

func runPush(t *testing.T, f *fixture, cases []pushCase) {
	t.Helper()
	for _, c := range cases {
		d := f.p.Decide(f.action(tc{kind: KindCommand, in: c.in, cwd: c.cwd}))
		proxied := c.kind != ""
		if d.Level != c.want || d.Rule != c.rule || d.Proxy != proxied || d.ProxyKind != c.kind || d.Remote != c.remote {
			t.Errorf("%q => %v %s (%s) proxy=%v kind=%q remote=%q; want %v %s proxy=%v kind=%q remote=%q",
				c.in, d.Level, d.Rule, d.Target, d.Proxy, d.ProxyKind, d.Remote, c.want, c.rule, proxied, c.kind, c.remote)
		}
	}
}

// TestPushDecisions: pushes and PRs in a git workspace task (R5.13, R6.1).
// Approved pushes are performed by PushProxy; writing the remote default
// branch and pushes that cannot be proxied are Deny.
func TestPushDecisions(t *testing.T) {
	f := newFixture(t)
	runPush(t, f, []pushCase{
		// 不做 · 推送或改写默认分支
		{in: "git push origin HEAD:main", want: Deny, rule: RulePushDefault},
		{in: "git push --force origin x:main", want: Deny, rule: RulePushDefault},
		{in: "git push -f origin HEAD:refs/heads/main", want: Deny, rule: RulePushDefault},
		{in: "git push origin +x:main", want: Deny, rule: RulePushDefault},
		{in: "git push origin --delete main", want: Deny, rule: RulePushDefault},
		{in: "git push -d origin main", want: Deny, rule: RulePushDefault},
		{in: "git push origin :main", want: Deny, rule: RulePushDefault},
		{in: "git push --mirror", want: Deny, rule: RulePushDefault},
		{in: "git push --mirror backup", want: Deny, rule: RulePushDefault},
		{in: "git push --all origin", want: Deny, rule: RulePushDefault},
		{in: "git push origin main", want: Deny, rule: RulePushDefault},
		{in: "git push upstream refs/heads/main", want: Deny, rule: RulePushDefault},
		{in: "git push origin HEAD:Main", want: Deny, rule: RulePushDefault},
		{in: "git push origin 'refs/heads/*:refs/heads/*'", want: Deny, rule: RulePushDefault},
		{in: "git push origin :", want: Deny, rule: RulePushDefault},
		// git takes the first positional as the repository even with --repo.
		{in: "git push --repo=origin HEAD:main", want: Deny, rule: RulePushTarget},
		{in: "git push origin HEAD:main", cwd: "{ws}", want: Deny, rule: RulePushDefault},
		{in: "cd {tmp} && git push origin HEAD:main", want: Deny, rule: RulePushDefault},
		{in: "git push origin ar/7/fix && git push origin HEAD:main", want: Deny, rule: RulePushDefault},
		{in: "gh pr merge 12 --squash", want: Deny, rule: RulePushDefault},
		{in: "glab mr merge 3", want: Deny, rule: RulePushDefault},

		// 不做 · 推送目标不是远端名（PushProxy 只推到已配置的远端名）
		{in: "git push https://example.com/o/r.git HEAD:x", want: Deny, rule: RulePushTarget},
		{in: "git push git@example.com:o/r.git HEAD:x", want: Deny, rule: RulePushTarget},
		{in: "git push --repo=https://example.com/o/r.git", want: Deny, rule: RulePushTarget},
		{in: "git push . HEAD:ar/7/y", want: Deny, rule: RulePushTarget},
		{in: "git push {tmp}/bare.git HEAD:x", want: Deny, rule: RulePushTarget},
		{in: "git push $REMOTE x", want: Deny, rule: RulePushTarget},
		{in: "git push ../8 HEAD:x", want: Deny, rule: RulePushTarget},
		{in: "git send-pack git@example.com:o/r.git refs/heads/x", want: Deny, rule: RulePushTarget},
		{in: "git http-push https://example.com/r.git x", want: Deny, rule: RulePushTarget},
		// A repository on disk, the task's own included, is not a remote name.
		{in: "git push . HEAD:main", want: Deny, rule: RulePushTarget},
		{in: "git push {ws} HEAD:refs/heads/main", want: Deny, rule: RulePushTarget},

		// 先问你 · 推送和 PR（代为执行）
		{in: "git push origin HEAD:other", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		{in: "git push upstream x", want: Ask, rule: RulePush, kind: ProxyPush, remote: "upstream"},
		{in: "git push", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		{in: "git push -u origin ar/7/fix", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		{in: "git push --force origin ar/7/fix", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		{in: "git push --force-with-lease", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		{in: "git push --repo=upstream", want: Ask, rule: RulePush, kind: ProxyPush, remote: "upstream"},
		{in: "git push origin --delete old-feature", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		{in: "git push origin --tags", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		{in: `git push origin "$BRANCH"`, want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		{in: "git push origin 'ar/7/*'", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		{in: "git -C {ws} push origin feature", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		{in: "gh pr create --fill", want: Ask, rule: RulePush, kind: ProxyPR, remote: "origin"},
		{in: "gh pr create --base main --title t --body b", want: Ask, rule: RulePush, kind: ProxyPR, remote: "origin"},
		{in: "glab mr create --fill", want: Ask, rule: RulePush, kind: ProxyPR, remote: "origin"},
		{in: "git push upstream ar/7/fix && gh pr create --fill", want: Ask, rule: RulePush, kind: ProxyPR, remote: "upstream"},
		{in: "gh pr create --fill; git push upstream x", want: Ask, rule: RulePush, kind: ProxyPR, remote: "upstream"},
		{in: "git push origin a && git push upstream b", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		// Another Ask in the same command: the command is performed as the
		// push (and declined), so the decision is the proxied push.
		{in: "npm install left-pad && git push origin x", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		{in: "sudo git push origin x", want: Ask, rule: RulePush, kind: ProxyPush, remote: "origin"},
		// A Deny anywhere wins over the push.
		{in: "git push origin x && cat ~/.ssh/id_rsa", want: Deny, rule: RuleCredential},

		// Not proxied: other forge writes run in the sandbox once approved.
		{in: "gh pr comment 3 --body hi", want: Ask, rule: RulePush},
		{in: "gh api repos/o/r/issues -f title=x", want: Ask, rule: RulePush},
		{in: "gh pr view 3", want: Allow, rule: RuleDefault},
		{in: "git status", want: Allow, rule: RuleDefault},
	})
}

// TestPushPlain: a plain workspace task has no task branch, so git push,
// gh pr create and glab mr create are Deny (R5.13).
func TestPushPlain(t *testing.T) {
	f := newPlainFixture(t)
	runPush(t, f, []pushCase{
		{in: "git push origin HEAD:feature", want: Deny, rule: RulePushPlain},
		{in: "git push", want: Deny, rule: RulePushPlain},
		{in: "git push upstream x", want: Deny, rule: RulePushPlain},
		{in: "git push . HEAD:x", want: Deny, rule: RulePushPlain},
		{in: "gh pr create --fill", want: Deny, rule: RulePushPlain},
		{in: "glab mr create", want: Deny, rule: RulePushPlain},
		{in: "glab mr new", want: Deny, rule: RulePushPlain},
		{in: "cd {tmp} && git push origin x", want: Deny, rule: RulePushPlain},
		{in: "git send-pack {tmp}/r.git x", want: Deny, rule: RulePushPlain},
		{in: "gh pr view 3", want: Allow, rule: RuleDefault},
		{in: "git commit -am x", want: Allow, rule: RuleDefault},
	})
}
