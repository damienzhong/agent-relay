package policy

import (
	"errors"
	"strings"
	"testing"
)

func TestLocalRuleLoweringRejectsWholeFile(t *testing.T) {
	f := newFixture(t)
	_, err := f.p.WithLocalRules([]byte(`
[[rule]]
id = "local.deny-secrets"
level = "deny"
path = "~/secrets/**"

[[rule]]
id = "local.allow-push"
level = "allow"
program = "git"
args = ["push"]
`))
	var le *LoosenError
	if !errors.As(err, &le) {
		t.Fatalf("err = %v, want LoosenError", err)
	}
	if le.Rule != "local.allow-push" || le.Default != Ask || le.Local != Allow || !strings.Contains(le.Sample, "git push") {
		t.Errorf("LoosenError = %+v", le)
	}
}

func TestLocalRuleLoweringDenyRejected(t *testing.T) {
	f := newFixture(t)
	for _, rules := range []string{
		// Ask is below the default Deny for merging in the workspace.
		`[[rule]]
id = "local.ask-merge"
level = "ask"
program = "git"
args = ["merge"]`,
		// Ask is below the default Deny for credentials.
		`[[rule]]
id = "local.ask-ssh"
level = "ask"
path = "~/.ssh/**"`,
		`[[rule]]
id = "local.allow-codex"
level = "allow"
program = "codex"`,
	} {
		if _, err := f.p.WithLocalRules([]byte(rules)); !errors.As(err, new(*LoosenError)) {
			t.Errorf("rules accepted or wrong error (%v):\n%s", err, rules)
		}
	}
}

func TestLocalRuleTighteningApplies(t *testing.T) {
	f := newFixture(t)
	q, err := f.p.WithLocalRules([]byte(`
[[rule]]
id = "local.ask-go-test"
level = "ask"
program = "go"
args = ["test"]

[[rule]]
id = "local.deny-secrets"
level = "deny"
path = "~/secrets/**"
access = ["read", "write"]

[[rule]]
id = "local.deny-git-push"
level = "deny"
program = "git"
args = ["push"]

[[rule]]
id = "local.deny-sudo"
level = "deny"
program = "sudo"
`))
	if err != nil {
		t.Fatal(err)
	}
	g := &fixture{env: f.env, p: q, home: f.home, wt: f.wt, ws: f.ws, root: f.root}
	run(t, g, []tc{
		{name: "go test asks", in: "go test ./...", want: Ask, rule: "local.ask-go-test"},
		{name: "go test in chain", in: "cd internal && go test -run X ./...", want: Ask, rule: "local.ask-go-test"},
		{name: "go test nested", in: `bash -c "go test ./..."`, want: Ask, rule: "local.ask-go-test"},
		{name: "go build unchanged", in: "go build ./...", want: Allow, rule: RuleDefault},
		{name: "secret read", kind: KindRead, in: "~/secrets/token", want: Deny, rule: "local.deny-secrets"},
		{name: "secret arg", in: "cat ~/secrets/token", want: Deny, rule: "local.deny-secrets"},
		{name: "secret redirect", in: "echo x > ~/secrets/token", want: Deny, rule: "local.deny-secrets"},
		{name: "secret delete not listed", kind: KindDelete, in: "~/secrets/token", want: Ask, rule: RuleOutsideWrite},
		{name: "push after global opts", in: "git -C . push origin x", want: Deny, rule: "local.deny-git-push"},
		{name: "wrapper rule", in: "sudo ls", want: Deny, rule: "local.deny-sudo"},
		{name: "default deny kept", in: "cat ~/.ssh/id_rsa", want: Deny, rule: RuleCredential},
	})
	// The original policy is unchanged.
	if d := f.p.Decide(Action{Kind: KindCommand, Command: "go test ./...", Cwd: f.wt}); d.Level != Allow {
		t.Errorf("original policy changed: %+v", d)
	}
}

func TestLocalRulesParseErrors(t *testing.T) {
	f := newFixture(t)
	for name, rules := range map[string]string{
		"syntax":         `[[rule]`,
		"unknown key":    "[[rule]]\nid = \"local.x\"\nlevel = \"ask\"\nprogram = \"go\"\nmatch = \"x\"",
		"missing id":     "[[rule]]\nlevel = \"ask\"\nprogram = \"go\"",
		"bad id":         "[[rule]]\nid = \"deny.credential\"\nlevel = \"ask\"\nprogram = \"go\"",
		"duplicate id":   "[[rule]]\nid = \"local.x\"\nlevel = \"ask\"\nprogram = \"go\"\n[[rule]]\nid = \"local.x\"\nlevel = \"ask\"\nprogram = \"npm\"",
		"bad level":      "[[rule]]\nid = \"local.x\"\nlevel = \"maybe\"\nprogram = \"go\"",
		"both":           "[[rule]]\nid = \"local.x\"\nlevel = \"ask\"\nprogram = \"go\"\npath = \"/x\"",
		"neither":        "[[rule]]\nid = \"local.x\"\nlevel = \"ask\"",
		"relative path":  "[[rule]]\nid = \"local.x\"\nlevel = \"ask\"\npath = \"secrets\"",
		"access program": "[[rule]]\nid = \"local.x\"\nlevel = \"ask\"\nprogram = \"go\"\naccess = [\"read\"]",
		"bad access":     "[[rule]]\nid = \"local.x\"\nlevel = \"ask\"\npath = \"/x\"\naccess = [\"exec\"]",
		"program path":   "[[rule]]\nid = \"local.x\"\nlevel = \"ask\"\nprogram = \"/usr/bin/go\"",
	} {
		if _, err := f.p.WithLocalRules([]byte(rules)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if q, err := f.p.WithLocalRules(nil); err != nil || q == nil {
		t.Errorf("empty file: %v", err)
	}
}

// TestCorpusCoversRuleTable keeps the built-in sample set honest: with no
// local rules it loosens nothing, and every default rule decides at least
// one sample.
func TestCorpusCoversRuleTable(t *testing.T) {
	f := newFixture(t)
	seen := map[string]bool{}
	for _, s := range corpus(f.env) {
		e := f.p.newEval(s.action.Cwd)
		e.decide(s.action)
		if len(e.loosened) > 0 {
			t.Errorf("%s: loosened without local rules", s.name)
		}
		seen[e.result().Rule] = true
	}
	for _, id := range []string{RuleCredential, RuleAgentRelay, RuleSandboxBypass, RuleDefaultBranch, RuleWorkspace,
		RulePush, RuleDeploy, RuleDataWrite, RuleDelete, RuleDependency, RuleOutsideWrite, RuleUndecidable, RulePrivilege, RuleDefault} {
		if !seen[id] {
			t.Errorf("no corpus sample decided by %s", id)
		}
	}
}
