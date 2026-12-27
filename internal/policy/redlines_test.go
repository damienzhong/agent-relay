package policy

import "testing"

func TestRedLines(t *testing.T) {
	ls := RedLines()
	seen := map[string]bool{}
	for _, l := range ls {
		seen[l] = true
	}
	if len(ls) < 5 || !seen[RuleTitle(RuleCredential)] || !seen[RuleTitle(RulePushDefault)] || seen[RuleTitle(RulePush)] {
		t.Fatalf("%v", ls)
	}
}
