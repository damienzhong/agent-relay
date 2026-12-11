package policy

import (
	"reflect"
	"testing"
)

// Ask decisions carry every 先问你 finding with the folder its command ran
// in, so the owner's per-folder permissions can be checked against all of
// them, not just the first.
func TestAsksRecordEveryFindingAndFolder(t *testing.T) {
	f, web, _ := folderFixture(t)
	cases := []struct {
		cmd, cwd string
		want     []AskHit
	}{
		{"npm install left-pad", f.ws, []AskHit{{RuleDependency, f.ws}}},
		{"npm install left-pad && git stash", f.ws, []AskHit{{RuleDependency, f.ws}, {RuleDiscard, f.ws}}},
		{"cd " + web + " && npm install left-pad", f.ws, []AskHit{{RuleDependency, web}}},
		{"git -C " + web + " switch other", f.ws, []AskHit{{RuleDiscard, web}}},
		{"npm install left-pad", f.tmp, []AskHit{{RuleDependency, ""}}},
		{"git --git-dir=" + web + "/.git stash", f.ws, []AskHit{{RuleDiscard, ""}}},
	}
	for _, c := range cases {
		d := f.p.Decide(Action{Kind: KindCommand, Command: c.cmd, Cwd: c.cwd})
		if d.Level != Ask {
			t.Errorf("%q: level %v rule %s", c.cmd, d.Level, d.Rule)
			continue
		}
		var got []AskHit
		for _, a := range d.Asks {
			if a.Rule == RuleDependency || a.Rule == RuleDiscard {
				got = append(got, a)
			}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: asks %+v want %+v (all %+v)", c.cmd, got, c.want, d.Asks)
		}
	}
	if d := f.p.Decide(Action{Kind: KindCommand, Command: "go test ./...", Cwd: f.ws}); len(d.Asks) != 0 {
		t.Errorf("allowed command has asks %+v", d.Asks)
	}
	// A denied part wins and carries no asks to allow.
	if d := f.p.Decide(Action{Kind: KindCommand, Command: "npm install x && cat ~/.ssh/id_rsa", Cwd: f.ws}); d.Level != Deny || len(d.Asks) != 0 {
		t.Errorf("deny with asks: %v %+v", d.Level, d.Asks)
	}
}

func TestDeletions(t *testing.T) {
	f, web, _ := folderFixture(t)
	cases := []struct {
		cmd  string
		want []Deletion
	}{
		{"git branch -d feat/a", []Deletion{{Kind: "branch", Name: "feat/a", Folder: f.ws}}},
		{"git branch -D feat/a feat/b", []Deletion{{Kind: "branch", Name: "feat/a", Folder: f.ws}, {Kind: "branch", Name: "feat/b", Folder: f.ws}}},
		{"git -C " + web + " branch --delete old", []Deletion{{Kind: "branch", Name: "old", Folder: web}}},
		{"git worktree remove .worktrees/x", []Deletion{{Kind: "worktree", Name: ".worktrees/x", Dir: f.ws, Folder: f.ws}}},
		// Not eligible: remote-tracking, patterns, variables, --force, other deletions.
		{"git branch -dr origin/x", nil},
		{"git branch -d 'feat/*'", nil},
		{"git branch -d $B", nil},
		{"git worktree remove --force .worktrees/x", nil},
		{"git worktree prune", nil},
		{"git branch -d a && git tag -d v1", nil},
		{"git branch -d a && rm -rf ../lib", nil},
	}
	for _, c := range cases {
		d := f.p.Decide(Action{Kind: KindCommand, Command: c.cmd, Cwd: f.ws})
		if d.Level != Ask {
			t.Errorf("%q: level %v rule %s", c.cmd, d.Level, d.Rule)
			continue
		}
		if !reflect.DeepEqual(d.Deletions, c.want) {
			t.Errorf("%q: deletions %+v want %+v", c.cmd, d.Deletions, c.want)
		}
	}
}

// A proxied push keeps the push's folder and still lists its findings.
func TestProxyDecisionHasAsks(t *testing.T) {
	f := newFixture(t)
	d := f.p.Decide(Action{Kind: KindCommand, Command: "git push origin feature", Cwd: f.ws})
	if !d.Proxy || d.Folder != f.ws || len(d.Asks) == 0 {
		t.Fatalf("proxy decision %+v", d)
	}
}
