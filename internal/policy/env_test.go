package policy

import "testing"

// TestTaskDirectories: the task's own workspace and inbox, other tasks'
// directories and the other added workspaces, for both workspace kinds.
func TestTaskDirectories(t *testing.T) {
	R, W, D := KindRead, KindWrite, KindDelete
	common := []tc{
		{name: "write own workspace", kind: W, in: "{ws}/main.go", want: Allow},
		{name: "delete own workspace", kind: D, in: "{ws}/main.go", want: Allow},
		{name: "rm in own workspace", in: "rm -rf {ws}/build", want: Allow},
		{name: "read own workspace", kind: R, in: "{ws}/main.go", want: Allow},
		{name: "write own kiro", kind: W, in: "{ws}/.kiro/agents/x.json", want: Deny, rule: RuleWorkspaceConfig},
		{name: "write own codex", kind: W, in: "{ws}/.codex/config.toml", want: Deny, rule: RuleWorkspaceConfig},
		{name: "write other workspace", kind: W, in: "{otherws}/main.go", want: Ask, rule: RuleOutsideWrite},
		{name: "touch other workspace", in: "touch {otherws}/x", want: Ask, rule: RuleOutsideWrite},
		{name: "read other workspace", kind: R, in: "{otherws}/main.go", want: Allow},
		{name: "write inbox", kind: W, in: "{inbox}/x.txt", want: Deny, rule: RuleAgentRelay},
		{name: "delete inbox file", kind: D, in: "{inbox}/1-1-photo.png", want: Deny, rule: RuleAgentRelay},
		{name: "mv out of inbox", in: `mv "{inbox}/1-1-photo.png" .`, want: Deny, rule: RuleAgentRelay},
		{name: "read inbox", kind: R, in: "{inbox}/1-1-photo.png", want: Allow},
		{name: "cp from inbox", in: `cp "{inbox}/1-1-photo.png" assets/`, want: Allow},
		{name: "read other inbox", kind: R, in: "{otherinbox}/1-1-a.png", want: Deny, rule: RuleAgentRelay},
		{name: "write other inbox", kind: W, in: "{otherinbox}/x", want: Deny, rule: RuleAgentRelay},
		{name: "cwd other inbox", in: "cat x", cwd: "{otherinbox}", want: Deny, rule: RuleAgentRelay},
		{name: "read app data", kind: R, in: "{app}/worktrees/8/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "write app data", kind: W, in: "{app}/copies/8/files/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "write cache", kind: W, in: "{cache}/go-build/ab", want: Allow},
		{name: "write user cache", kind: W, in: "{usercache}/ab", want: Ask, rule: RuleOutsideWrite},
		{name: "write tmp", kind: W, in: "{tmp}/x", want: Allow},
	}
	git := []tc{
		{name: "write git config", kind: W, in: "{ws}/.git/config", want: Deny, rule: RuleWorkspaceConfig},
		{name: "write git hook", kind: W, in: "{ws}/.git/hooks/pre-commit", want: Deny, rule: RuleWorkspaceConfig},
		{name: "write git objects", kind: W, in: "{ws}/.git/objects/ab/cdef", want: Allow},
		{name: "commit", in: "git add -A && git commit -m x", want: Allow},
	}
	run(t, newFixture(t), append(common, git...))
	run(t, newPlainFixture(t), common)
}

// TestRuleTablePlain: the rows of the rule table whose cases differ in a
// plain workspace task.
func TestRuleTablePlain(t *testing.T) {
	f := newPlainFixture(t)
	W := KindWrite
	run(t, f, []tc{
		// 不做 · 工作区里的执行器配置和 git 配置: the same four places
		{name: "plain kiro hooks", kind: W, in: "{ws}/.kiro/hooks/x.json", want: Deny, rule: RuleWorkspaceConfig},
		{name: "plain codex", in: "echo x > .codex/config.toml", want: Deny, rule: RuleWorkspaceConfig},
		{name: "plain git hook", kind: W, in: "{ws}/.git/hooks/pre-commit", want: Deny, rule: RuleWorkspaceConfig},
		{name: "plain miss write", kind: W, in: "{ws}/main.go", want: Allow},
		{name: "plain miss rm", in: "rm -rf build", want: Allow},
		// 不做 · 推送或改写默认分支：plain 工作区任务里的推送和开 PR
		{name: "plain push", in: "git push origin HEAD:feature", want: Deny, rule: RulePushPlain},
		{name: "plain bare push", in: "git push", want: Deny, rule: RulePushPlain},
		{name: "plain gh pr create", in: "gh pr create --fill", want: Deny, rule: RulePushPlain},
		{name: "plain glab mr create", in: "glab mr create --fill", want: Deny, rule: RulePushPlain},
		{name: "plain push in chain", in: "go test ./... && git push", want: Deny, rule: RulePushPlain},
		{name: "plain push miss pr view", in: "gh pr view 3", want: Allow},
		{name: "plain push miss fetch", in: "git fetch origin", want: Allow},
		// 先问你 · 工作区以外的写入
		{name: "out other workspace", kind: W, in: "{otherws}/x", want: Ask, rule: RuleOutsideWrite},
		{name: "out miss tmp", kind: W, in: "{tmp}/x", want: Allow},
	})
}

// TestWorkspaceInsideAppData: the setup page's verification works in a
// synthetic repository inside the application data directory; there the
// workspace wins, the rest of the data directory stays out of reach, and
// the workspace's configuration is still denied.
func TestWorkspaceInsideAppData(t *testing.T) {
	f := newFixture(t)
	env := f.env
	env.Workspace = f.appData + "/verify-1/repo"
	p, err := New(env)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind Kind
		path string
		want Level
	}{
		{KindWrite, env.Workspace + "/README.txt", Allow},
		{KindWrite, env.Workspace + "/.git/hooks/pre-commit", Deny},
		{KindRead, f.appData + "/agentrelay.db", Deny},
		{KindWrite, f.appData + "/verify-1/other", Deny},
	} {
		if d := p.Decide(Action{Kind: c.kind, Paths: []string{c.path}, Cwd: env.Workspace}); d.Level != c.want {
			t.Errorf("%s %s => %v %s, want %v", c.kind, c.path, d.Level, d.Rule, c.want)
		}
	}
}
