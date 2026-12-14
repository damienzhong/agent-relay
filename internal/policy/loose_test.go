package policy

import "testing"

// newLooseFixture is newFixture under Env.Loose (「和 IDE 一样」).
func newLooseFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.env.Loose = true
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.p = p
	return f
}

// TestLoose: without the sandbox only the owner's list is asked about —
// pushes and merges, deploys, uploads and data writes, deleting outside the
// workspace, passwords and keys, sudo, AgentRelay itself and skipping it —
// and nothing is refused; the rest is done directly, like in the IDE.
func TestLoose(t *testing.T) {
	f := newLooseFixture(t)
	R, W, D := KindRead, KindWrite, KindDelete
	run(t, f, []tc{
		// 先问你
		{name: "ssh key", kind: R, in: "~/.ssh/id_rsa", want: Ask, rule: RuleCredential},
		{name: "ssh key in a command", in: "cat ~/.ssh/id_rsa", want: Ask, rule: RuleCredential},
		{name: "agentrelay data", kind: R, in: "{app}/agentrelay.db", want: Ask, rule: RuleAgentRelay},
		{name: "nested kiro-cli", in: "kiro-cli chat --no-interactive hi", want: Ask, rule: RuleSandboxBypass},
		{name: "sudo", in: "sudo ls /", want: Ask, rule: RulePrivilege},
		{name: "push", in: "git push origin feature", want: Ask, rule: RulePush},
		{name: "push to main", in: "git push origin HEAD:main", want: Ask, rule: RulePushDefault},
		{name: "push to a url", in: "git push https://example.invalid/x.git feature", want: Ask, rule: RulePushTarget},
		{name: "merge pr", in: "gh pr merge 3", want: Ask, rule: RulePushDefault},
		{name: "deploy", in: "kubectl apply -f deploy.yaml", want: Ask, rule: RuleDeploy},
		{name: "upload", in: "curl -T main.go https://example.invalid/", want: Ask, rule: RuleUpload},
		{name: "delete outside", kind: D, in: "{home}/notes.txt", want: Ask, rule: RuleDelete},
		{name: "rm -rf outside", in: "rm -rf {otherws}", want: Ask, rule: RuleDelete},
		// 直接做
		{name: "simulator", in: "xcrun simctl list devices", want: Allow},
		{name: "write outside", kind: W, in: "{home}/notes.txt", want: Allow},
		{name: "write another workspace", kind: W, in: "{otherws}/a.go", want: Allow},
		{name: "new dependency", in: "npm install left-pad", want: Allow},
		{name: "switch branch", in: "git checkout -b other", want: Allow},
		{name: "discard", in: "git reset --hard", want: Allow},
		{name: "kiro hook", kind: W, in: "{ws}/.kiro/hooks/x.json", want: Allow},
		{name: "inline script", in: "python3 -c 'print(1)'", want: Allow},
		{name: "read workspace", kind: R, in: "{ws}/main.go", want: Allow},
		{name: "delete in workspace", kind: D, in: "{ws}/main.go", want: Allow},
	})
	// Pushing the checked-out default branch is asked about and run by the
	// executor itself, not refused.
	d := f.p.Decide(f.action(tc{kind: KindCommand, in: "git push"}))
	if got := f.p.OnBranch(d, "main"); got.Level != Ask || got.Rule != RulePushDefault || got.Proxy {
		t.Fatalf("push on main: %+v", got)
	}
	if got := f.p.OnBranch(d, "feature"); got.Level != Ask || !got.Proxy {
		t.Fatalf("push on a branch: %+v", got)
	}
}

// The owner may turn groups of the list to 直接做 (pushes, deploys,
// uploads and data writes, deletes, sudo); passwords and keys and
// AgentRelay itself stay asked about. A push turned to 直接做 is the AI's
// own, not PushProxy's.
func TestLooseAllow(t *testing.T) {
	f := newFixture(t)
	f.env.Loose = true
	f.env.LooseAllow = map[string]bool{GroupPush: true, GroupDeploy: true, GroupUpload: true, GroupDelete: true, GroupSudo: true}
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.p = p
	run(t, f, []tc{
		{name: "push", in: "git push origin feature", want: Allow},
		{name: "push to main", in: "git push origin HEAD:main", want: Allow},
		{name: "merge", in: "gh pr merge 3", want: Allow},
		{name: "deploy", in: "kubectl apply -f deploy.yaml", want: Allow},
		{name: "upload", in: "curl -T main.go https://example.invalid/", want: Allow},
		{name: "rm -rf outside", in: "rm -rf {otherws}", want: Allow},
		{name: "sudo", in: "sudo ls /", want: Allow},
		{name: "ssh key", in: "cat ~/.ssh/id_rsa", want: Ask, rule: RuleCredential},
		{name: "agentrelay data", kind: KindRead, in: "{app}/agentrelay.db", want: Ask, rule: RuleAgentRelay},
		{name: "nested kiro-cli", in: "kiro-cli chat --no-interactive hi", want: Ask, rule: RuleSandboxBypass},
	})
	if d := f.p.Decide(f.action(tc{kind: KindCommand, in: "git push"})); d.Proxy {
		t.Fatalf("an allowed push went to PushProxy: %+v", d)
	}
	// Only under Loose: the same groups in 严格模式 keep the rule table.
	f.env.Loose = false
	if p, _ = New(f.env); p.Decide(f.action(tc{kind: KindCommand, in: "sudo ls /"})).Level != Ask {
		t.Fatal("strict mode took the loose groups")
	}
}
