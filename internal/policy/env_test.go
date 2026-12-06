package policy

import "testing"

// TestTaskDirectories: the task's own directories, other tasks' directories
// and the added workspaces, for both workspace kinds.
func TestTaskDirectories(t *testing.T) {
	R, W, D := KindRead, KindWrite, KindDelete
	common := []tc{
		{name: "write own workspace", kind: W, in: "{ws}/main.go", want: Deny, rule: RuleWorkspace},
		{name: "delete own workspace", kind: D, in: "{ws}/main.go", want: Deny, rule: RuleWorkspace},
		{name: "rm in own workspace", in: "rm -rf {ws}/build", want: Deny, rule: RuleWorkspace},
		{name: "read own workspace", kind: R, in: "{ws}/main.go", want: Allow},
		{name: "write other workspace", kind: W, in: "{otherws}/main.go", want: Ask, rule: RuleOutsideWrite},
		{name: "touch other workspace", in: "touch {otherws}/x", want: Ask, rule: RuleOutsideWrite},
		{name: "read other workspace", kind: R, in: "{otherws}/main.go", want: Allow},
		{name: "write inbox", kind: W, in: "{inbox}/x.txt", want: Deny, rule: RuleAgentRelay},
		{name: "delete inbox file", kind: D, in: "{inbox}/1-1-photo.png", want: Deny, rule: RuleAgentRelay},
		{name: "mv out of inbox", in: `mv "{inbox}/1-1-photo.png" .`, want: Deny, rule: RuleAgentRelay},
		{name: "read inbox", kind: R, in: "{inbox}/1-1-photo.png", want: Allow},
		{name: "cp from inbox", in: `cp "{inbox}/1-1-photo.png" assets/`, want: Allow},
		{name: "read putbacks", kind: R, in: "{putbacks}/3/before/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "write putbacks", kind: W, in: "{putbacks}/3/before/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "read other copy", kind: R, in: "{other}/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "write other copy", kind: W, in: "{other}/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "read other inbox", kind: R, in: "{otherinbox}/1-1-a.png", want: Deny, rule: RuleAgentRelay},
		{name: "write other inbox", kind: W, in: "{otherinbox}/x", want: Deny, rule: RuleAgentRelay},
		{name: "read other objects", kind: R, in: "{otherobjects}/ab/cdef", want: Deny, rule: RuleAgentRelay},
		{name: "write other objects", kind: W, in: "{otherobjects}/ab/cdef", want: Deny, rule: RuleAgentRelay},
		{name: "cwd other copy", in: "cat main.go", cwd: "{other}", want: Deny, rule: RuleAgentRelay},
		{name: "write copy", kind: W, in: "{wt}/main.go", want: Allow},
		{name: "write cache", kind: W, in: "{cache}/go-build/ab", want: Allow},
		{name: "write user cache", kind: W, in: "{usercache}/ab", want: Ask, rule: RuleOutsideWrite},
	}
	git := []tc{
		{name: "write objects", kind: W, in: "{objects}/ab/cdef", want: Allow},
		{name: "read objects", kind: R, in: "{objects}/info/alternates", want: Allow},
		{name: "ls objects", in: `ls "{objects}/info"`, want: Allow},
	}
	plain := []tc{
		{name: "read base", kind: R, in: "{base}/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "write base", kind: W, in: "{base}/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "no object dir for plain", kind: W, in: "{objects}/ab/cdef", want: Deny, rule: RuleAgentRelay},
	}
	run(t, newFixture(t), append(common, git...))
	run(t, newPlainFixture(t), append(common, plain...))
}

// TestRuleTablePlain: the rows of the rule table whose cases differ in a
// plain workspace task (copy in copies/<n>/files, baseline in base/).
func TestRuleTablePlain(t *testing.T) {
	f := newPlainFixture(t)
	R, W, D := KindRead, KindWrite, KindDelete
	run(t, f, []tc{
		// 不做 · AgentRelay 自身
		{name: "base read", kind: R, in: "{base}/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "base write", kind: W, in: "{base}/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "base diff", in: `diff main.go "{base}/main.go"`, want: Deny, rule: RuleAgentRelay},
		{name: "base relative", in: "cat ../base/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "base cp into", in: "cp main.go ../base/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "base cwd", in: "ls", cwd: "{base}", want: Deny, rule: RuleAgentRelay},
		{name: "putbacks read", kind: R, in: "{putbacks}/3/before/main.go", want: Deny, rule: RuleAgentRelay},
		{name: "copy kiro hooks", kind: W, in: "{wt}/.kiro/hooks/x.json", want: Deny, rule: RuleAgentRelay},
		{name: "copy kiro agents", in: "cp x.json .kiro/agents/agentrelay-7.json", want: Deny, rule: RuleAgentRelay},
		{name: "copy codex", in: "echo x > .codex/config.toml", want: Deny, rule: RuleAgentRelay},
		{name: "miss copy write", kind: W, in: "{wt}/main.go", want: Allow},
		{name: "miss copy rm", in: "rm -rf build", want: Allow},
		{name: "miss copy steering", kind: W, in: "{wt}/.kiro/steering/x.md", want: Allow},
		// 不做 · AI 合并到默认分支或改动工作区
		{name: "ws write", kind: W, in: "{ws}/main.go", want: Deny, rule: RuleWorkspace},
		{name: "ws delete", kind: D, in: "{ws}/main.go", want: Deny, rule: RuleWorkspace},
		{name: "ws git -C", in: "git -C {ws} commit -am x", want: Deny, rule: RuleWorkspace},
		{name: "ws git admin dir", in: "git --git-dir={ws}/.git/worktrees/7 commit -m x", want: Deny, rule: RuleWorkspace},
		{name: "ws miss read", kind: R, in: "{ws}/main.go", want: Allow},
		// The owner's .git copied along with the folder: only the copy changes,
		// and PutBack never writes .git back.
		{name: "ws miss git in copy", in: "git checkout main && git commit -am x", want: Allow},
		// 不做 · 推送或改写默认分支：plain 工作区任务里的推送和开 PR
		{name: "plain push", in: "git push origin HEAD:feature", want: Deny, rule: RulePushPlain},
		{name: "plain bare push", in: "git push", want: Deny, rule: RulePushPlain},
		{name: "plain gh pr create", in: "gh pr create --fill", want: Deny, rule: RulePushPlain},
		{name: "plain glab mr create", in: "glab mr create --fill", want: Deny, rule: RulePushPlain},
		{name: "plain push in chain", in: "go test ./... && git push", want: Deny, rule: RulePushPlain},
		{name: "plain push miss pr view", in: "gh pr view 3", want: Allow},
		{name: "plain push miss fetch", in: "git fetch origin", want: Allow},
		// 先问你 · 副本以外的写入
		{name: "out other workspace", kind: W, in: "{otherws}/x", want: Ask, rule: RuleOutsideWrite},
		{name: "out miss tmp", kind: W, in: "{tmp}/x", want: Allow},
	})
}
