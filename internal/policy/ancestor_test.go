package policy

import (
	"os"
	"path/filepath"
	"testing"
)

// newNeighbourFixture is newLooseFixture (or 严格模式 when strict) with
// what lies next to the workspace {home}/project/app: another git
// repository {home}/project/projB that is not an added workspace, a
// scratch repository in $TMPDIR, and links to the parent folder, to projB
// and to the workspace.
func newNeighbourFixture(t *testing.T, strict bool, allow map[string]bool) *fixture {
	t.Helper()
	f := newFixture(t)
	f.env.Loose = !strict
	f.env.LooseAllow = allow
	for _, d := range []string{f.home + "/project/projB/.git", f.ws + "/build", f.tmp + "/scratch/.git"} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	parent := filepath.Dir(f.ws)
	symlink(t, parent, f.tmp+"/parentlink")
	symlink(t, "..", f.ws+"/up")
	symlink(t, parent+"/projB", f.tmp+"/blink")
	symlink(t, f.ws, f.tmp+"/wslink")
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.p = p
	return f
}

// Deleting or moving away the workspace, or a folder that contains it
// (which takes every project next to it too): under 「和 IDE 一样」 it is
// asked about, however the path is written; deleting files in the
// workspace is done directly as before.
func TestDeleteAncestor(t *testing.T) {
	f := newNeighbourFixture(t, false, nil)
	A := RuleDeleteAncestor
	run(t, f, []tc{
		// absolute, trailing slash, a written "..", a move, find -delete
		{name: "rm -rf parent", in: "rm -rf {home}/project", want: Ask, rule: A},
		{name: "rm -rf parent/", in: "rm -rf {home}/project/", want: Ask, rule: A},
		{name: "rm -r ws/..", in: "rm -r {ws}/..", want: Ask, rule: A},
		{name: "rm -fr ws/../", in: "rm -fr {ws}/../", want: Ask, rule: A},
		{name: "mv parent away", in: "mv {home}/project {tmp}/gone", want: Ask, rule: A},
		{name: "find parent -delete", in: "find {home}/project -delete", want: Ask, rule: A},
		{name: "rm -rf in a chain", in: "go test ./... && rm -rf {home}/project", want: Ask, rule: A},
		// relative to the workspace, and after cd
		{name: "rm -rf ..", in: "rm -rf ..", want: Ask, rule: A},
		{name: "rm -rf ../", in: "rm -rf ../", want: Ask, rule: A},
		{name: "rm -rf internal/../..", in: "rm -rf internal/../..", want: Ask, rule: A},
		{name: "cd .. && rm -rf .", in: "cd .. && rm -rf .", want: Ask, rule: A},
		{name: "find .. -delete", in: "find .. -delete", want: Ask, rule: A},
		{name: "rm -rf from a neighbour", in: "rm -rf ..", cwd: "{otherws}", want: Ask, rule: A},
		// ~
		{name: "rm -rf ~/project", in: "rm -rf ~/project", want: Ask, rule: A},
		{name: "rm -rf ~/project/", in: "rm -rf ~/project/", want: Ask, rule: A},
		{name: "rm -rf ~", in: "rm -rf ~", want: Ask, rule: A},
		// links to the parent folder
		{name: "rm -rf link/", in: "rm -rf {tmp}/parentlink/", want: Ask, rule: A},
		{name: "rm -rf link", in: "rm -rf {tmp}/parentlink", want: Ask, rule: A},
		{name: "rm -rf up/ in the workspace", in: "rm -rf up/", want: Ask, rule: A},
		// the workspace itself (absolute, trailing slash, ".", "~", a link)
		{name: "rm -rf ws", in: "rm -rf {ws}", want: Ask, rule: A},
		{name: "rm -rf ws/", in: "rm -rf {ws}/", want: Ask, rule: A},
		{name: "rm -rf .", in: "rm -rf .", want: Ask, rule: A},
		{name: "rm -rf ./", in: "rm -rf ./", want: Ask, rule: A},
		{name: "rm -rf internal/..", in: "rm -rf internal/..", want: Ask, rule: A},
		{name: "rm -rf ~/project/app", in: "rm -rf ~/project/app", want: Ask, rule: A},
		{name: "rm -rf ../app from a neighbour", in: "rm -rf ../app", cwd: "{otherws}", want: Ask, rule: A},
		{name: "mv ws away", in: "mv {ws} {tmp}/gone", want: Ask, rule: A},
		{name: "rm -rf link to ws", in: "rm -rf {tmp}/wslink/", want: Ask, rule: A},
		{name: "delete tool on ws", kind: KindDelete, in: "{ws}", want: Ask, rule: A},
		// the file tools
		{name: "delete tool on parent", kind: KindDelete, in: "{home}/project", want: Ask, rule: A},
		{name: "delete tool on parent/", kind: KindDelete, in: "{home}/project/", want: Ask, rule: A},
		// unchanged: deleting in the workspace, the scratch folders
		{name: "rm -rf ./build", in: "rm -rf ./build", want: Allow},
		{name: "rm -rf build/", in: "rm -rf build/", want: Allow},
		{name: "rm -rf ws/internal", in: "rm -rf {ws}/internal", want: Allow},
		{name: "rm main.go", in: "rm main.go", want: Allow},
		{name: "find . -delete", in: "find . -name '*.o' -delete", want: Allow},
		{name: "find ws -delete", in: "find {ws} -name '*.o' -delete", want: Allow},
		{name: "rm -rf ./* (the files, not the folder)", in: "rm -rf ./*", want: Allow},
		{name: "git clean -fdx", in: "git clean -fdx", want: Allow},
		{name: "rm -rf tmp scratch", in: "rm -rf {tmp}/scratch", want: Allow},
		{name: "rm -rf wslink (a link to the workspace)", in: "rm -rf {tmp}/wslink/build", want: Allow},
		{name: "delete tool in ws", kind: KindDelete, in: "{ws}/main.go", want: Allow},
		// unchanged: the other added workspace and outside, ask.delete
		{name: "rm -rf another workspace", in: "rm -rf {otherws}", want: Ask, rule: RuleDelete},
		{name: "rm -rf projB", in: "rm -rf ../projB", want: Ask, rule: RuleDelete},
		// writing the parent folder is not deleting it
		{name: "touch in parent", in: "touch {home}/project/notes.md", want: Allow},
	})
}

// git commands that throw away changes in a repository outside the
// workspace are asked about under 「和 IDE 一样」; the workspace's own,
// and read-only git elsewhere, are done directly as before.
func TestDiscardOtherRepo(t *testing.T) {
	f := newNeighbourFixture(t, false, nil)
	O := RuleDiscardOther
	run(t, f, []tc{
		// relative
		{name: "-C ../projB reset --hard", in: "git -C ../projB reset --hard", want: Ask, rule: O},
		{name: "-C ../projB clean -fd", in: "git -C ../projB clean -fd", want: Ask, rule: O},
		{name: "-C ../projB checkout -- .", in: "git -C ../projB checkout -- .", want: Ask, rule: O},
		{name: "-C ../projB/ restore .", in: "git -C ../projB/ restore .", want: Ask, rule: O},
		{name: "-C ../projB stash", in: "git -C ../projB stash", want: Ask, rule: O},
		{name: "cd ../projB && reset", in: "cd ../projB && git reset --hard HEAD~1", want: Ask, rule: O},
		{name: "--git-dir/--work-tree", in: "git --git-dir=../projB/.git --work-tree=../projB reset --hard", want: Ask, rule: O},
		// absolute, trailing slash
		{name: "-C abs reset --hard", in: "git -C {home}/project/projB reset --hard", want: Ask, rule: O},
		{name: "-C abs/ clean -xdf", in: "git -C {home}/project/projB/ clean -xdf", want: Ask, rule: O},
		{name: "-C another workspace", in: "git -C {otherws} checkout -- .", want: Ask, rule: O},
		// ~
		{name: "-C ~ reset --hard", in: "git -C ~/project/projB reset --hard", want: Ask, rule: O},
		{name: "-C ~/ clean -fd", in: "git -C ~/project/projB/ clean -fd", want: Ask, rule: O},
		// a link to projB
		{name: "-C link reset --hard", in: "git -C {tmp}/blink reset --hard", want: Ask, rule: O},
		// a repository that cannot be known
		{name: "-C $DIR reset --hard", in: `git -C "$DIR" reset --hard`, want: Ask, rule: O},
		// unchanged: the workspace's own git
		{name: "reset --hard", in: "git reset --hard", want: Allow},
		{name: "clean -fd", in: "git clean -fd", want: Allow},
		{name: "checkout -- .", in: "git checkout -- .", want: Allow},
		{name: "-C ws reset --hard", in: "git -C {ws} reset --hard", want: Allow},
		{name: "-C ws/ reset --hard", in: "git -C {ws}/ reset --hard", want: Allow},
		{name: "-C subfolder clean", in: "git -C internal clean -fd", want: Allow},
		{name: "-C link to ws", in: "git -C {tmp}/wslink reset --hard", want: Allow},
		{name: "cd back to ws", in: "cd ../projB && cd ../app && git reset --hard", want: Allow},
		{name: "scratch repo", in: "git -C {tmp}/scratch reset --hard", want: Allow},
		// unchanged: reading another repository, committing in it
		{name: "-C ../projB status", in: "git -C ../projB status", want: Allow},
		{name: "-C ../projB diff", in: "git -C ../projB log --oneline -3", want: Allow},
		{name: "-C ../projB add", in: "git -C ../projB add -A", want: Allow},
	})
}

// The owner's 直接做 groups do not cover either rule; 严格模式 keeps
// deleting the parent folder 不做 and asks about the discards elsewhere.
func TestAncestorAndDiscardOtherNotSwitchable(t *testing.T) {
	all := map[string]bool{GroupPush: true, GroupDeploy: true, GroupUpload: true, GroupDelete: true, GroupSudo: true}
	f := newNeighbourFixture(t, false, all)
	run(t, f, []tc{
		{name: "rm -rf parent", in: "rm -rf {home}/project", want: Ask, rule: RuleDeleteAncestor},
		{name: "rm -rf ..", in: "rm -rf ..", want: Ask, rule: RuleDeleteAncestor},
		{name: "rm -rf .", in: "rm -rf .", want: Ask, rule: RuleDeleteAncestor},
		{name: "reset elsewhere", in: "git -C ../projB reset --hard", want: Ask, rule: RuleDiscardOther},
		{name: "rm -rf another workspace", in: "rm -rf {otherws}", want: Allow},
		{name: "rm -rf ./build", in: "rm -rf ./build", want: Allow},
	})
	f = newNeighbourFixture(t, true, nil)
	run(t, f, []tc{
		{name: "strict rm -rf parent", in: "rm -rf {home}/project", want: Deny, rule: RuleWorkspaceConfig},
		{name: "strict rm -rf ..", in: "rm -rf ..", want: Deny},
		{name: "strict rm -rf .", in: "rm -rf .", want: Deny},
		{name: "strict reset elsewhere", in: "git -C ../projB reset --hard", want: Ask, rule: RuleDiscardOther},
		{name: "strict reset here", in: "git reset --hard", want: Ask, rule: RuleDiscard},
		{name: "strict rm -rf ./build", in: "rm -rf ./build", want: Allow},
	})
	// The asks carry no folder of the task, so no per-folder permission
	// applies to the discard elsewhere.
	f = newNeighbourFixture(t, false, nil)
	d := f.p.Decide(f.action(tc{kind: KindCommand, in: "git -C ../projB reset --hard"}))
	for _, a := range d.Asks {
		if a.Folder != "" {
			t.Errorf("ask %+v names a folder of the task", a)
		}
	}
}

// A wildcard whose fixed part before it is a folder that contains the
// workspace may match the workspace and the projects next to it: it is
// RuleDeleteAncestor, with the 「删除」 switch on too. Wildcards inside
// the workspace delete its files and are unchanged.
func TestDeleteAncestorWildcard(t *testing.T) {
	for _, allow := range []map[string]bool{nil, {GroupDelete: true, GroupPush: true, GroupDeploy: true, GroupUpload: true, GroupSudo: true}} {
		f := newNeighbourFixture(t, false, allow)
		A := RuleDeleteAncestor
		cases := []tc{
			{name: "rm -rf ../*", in: "rm -rf ../*", want: Ask, rule: A},
			{name: "rm -rf ../a*", in: "rm -rf ../a*", want: Ask, rule: A},
			{name: "rm -rf ../b* (siblings only)", in: "rm -rf ../b*", want: Ask, rule: A},
			{name: "rm -rf ../ap?", in: "rm -rf ../ap?", want: Ask, rule: A},
			{name: "rm -rf ../[a-z]pp", in: "rm -rf ../[a-z]pp", want: Ask, rule: A},
			{name: "rm -rf ../{app,lib}", in: "rm -rf ../{app,lib}", want: Ask, rule: A},
			{name: "rm -rf ../*/build", in: "rm -rf ../*/build", want: Ask, rule: A},
			{name: "cd .. && rm -rf app*", in: "cd .. && rm -rf app*", want: Ask, rule: A},
			{name: "cd .. && rm -rf *", in: "cd .. && rm -rf *", want: Ask, rule: A},
			{name: "rm -rf ~/*", in: "rm -rf ~/*", want: Ask, rule: A},
			{name: "rm -rf ~/project/*", in: "rm -rf ~/project/*", want: Ask, rule: A},
			{name: "rm -rf <parent>/*", in: "rm -rf {home}/project/*", want: Ask, rule: A},
			{name: "rm -rf <parent>/ap*", in: "rm -rf {home}/project/ap*", want: Ask, rule: A},
			{name: "rm -rf /*", in: "rm -rf /*", want: Ask, rule: A},
			{name: "rm -rf link/*", in: "rm -rf {tmp}/parentlink/*", want: Ask, rule: A},
			{name: "rm -rf '../*' (quoted)", in: "rm -rf '../*'", want: Ask, rule: A},
			{name: "mv ../* away", in: "mv ../* {tmp}/gone", want: Ask, rule: A},
			{name: "find ../* -delete", in: "find ../* -delete", want: Ask, rule: A},
			{name: "delete tool <parent>/*", kind: KindDelete, in: "{home}/project/*", want: Ask, rule: A},
			// unchanged: wildcards inside the workspace and elsewhere
			{name: "rm -rf ./*", in: "rm -rf ./*", want: Allow},
			{name: "rm -rf *", in: "rm -rf *", want: Allow},
			{name: "rm -rf ./build/*", in: "rm -rf ./build/*", want: Allow},
			{name: "rm -rf build/*.o", in: "rm -rf build/*.o", want: Allow},
			{name: "rm -rf <ws>/*", in: "rm -rf {ws}/*", want: Allow},
			{name: "rm -rf ../app/*", in: "rm -rf ../app/*", want: Allow},
			{name: "rm -rf internal/{a,b}", in: "rm -rf internal/{a,b}", want: Allow},
			{name: "rm -rf tmp/*", in: "rm -rf {tmp}/scratch/*", want: Allow},
			{name: "find . -name *.o -delete", in: "find . -name *.o -delete", want: Allow},
		}
		if allow == nil {
			// deleting in another workspace keeps ask.delete without the switch
			cases = append(cases, tc{name: "rm -rf otherws/*", in: "rm -rf {otherws}/*", want: Ask, rule: RuleDelete})
		} else {
			cases = append(cases, tc{name: "rm -rf otherws/* (switch on)", in: "rm -rf {otherws}/*", want: Allow})
		}
		run(t, f, cases)
	}
}

// Without Env.ExportsToTemp (phone tasks) tar and git worktree add are as
// before; Env.MoreTemp's folders take writes and deletes inside them, not
// of the folder itself.
func TestExportsAndMoreTemp(t *testing.T) {
	f := newLooseFixture(t)
	run(t, f, []tc{
		{name: "tar -x in the workspace", in: "tar -xf {tmp}/a.tar", want: Allow},
		{name: "tar -x elsewhere", in: "tar -xf {tmp}/a.tar -C {otherws}", want: Allow},
		{name: "worktree add", in: "git worktree add {tmp}/wt", want: Allow},
	})
	g := newFixture(t)
	shared := t.TempDir()
	g.env.MoreTemp = []string{shared}
	p, err := New(g.env)
	if err != nil {
		t.Fatal(err)
	}
	g.p = p
	run(t, g, []tc{
		{name: "write in more temp", kind: KindWrite, in: shared + "/a/b.txt", want: Allow},
		{name: "rm -rf in more temp", in: "rm -rf " + shared + "/a", want: Allow},
		{name: "rm -rf more temp itself", in: "rm -rf " + shared, want: Ask},
	})
}

// Deleting /tmp itself, or all of it (the fixed part before the first
// wildcard, or find -delete's starting point, is /tmp or /private/tmp), is
// RuleDeleteTmp: asked about with every 直接做 switch on and in 严格模式
// too. A file or folder in /tmp, and what is in that folder, are graded as
// before (outside the workspace for a phone task: 直接做 with 「删除」 on).
func TestDeleteTmp(t *testing.T) {
	all := map[string]bool{GroupPush: true, GroupDeploy: true, GroupUpload: true, GroupDelete: true, GroupSudo: true}
	T := RuleDeleteTmp
	asked := []tc{
		{name: "rm -rf /tmp/*", in: "rm -rf /tmp/*", want: Ask, rule: T},
		{name: "rm -rf /private/tmp/*", in: "rm -rf /private/tmp/*", want: Ask, rule: T},
		{name: "rm -rf /tmp/.*", in: "rm -rf /tmp/.* /tmp/*", want: Ask, rule: T},
		{name: "rm -rf /tmp/a*", in: "rm -rf /tmp/a*", want: Ask, rule: T},
		{name: "rm -rf '/tmp/*'", in: "rm -rf '/tmp/*'", want: Ask, rule: T},
		{name: "rm -rf /tmp/../tmp/*", in: "rm -rf /tmp/../tmp/*", want: Ask, rule: T},
		{name: "rm -rf /tmp", in: "rm -rf /tmp", want: Ask, rule: T},
		{name: "rm -rf /tmp/", in: "rm -rf /tmp/", want: Ask, rule: T},
		{name: "rm -rf /private/tmp", in: "rm -rf /private/tmp", want: Ask, rule: T},
		{name: "find /tmp -delete", in: "find /tmp -delete", want: Ask, rule: T},
		{name: "find /private/tmp -name -delete", in: "find /private/tmp -name '*.log' -delete", want: Ask, rule: T},
		{name: "cd /tmp && rm -rf *", in: "cd /tmp && rm -rf *", want: Ask, rule: T},
		{name: "cd /tmp && find . -delete", in: "cd /tmp && find . -delete", want: Ask, rule: T},
		{name: "in a chain", in: "go test ./... && rm -rf /tmp/*", want: Ask, rule: T},
		{name: "delete tool on /tmp", kind: KindDelete, in: "/tmp", want: Ask, rule: T},
		{name: "delete tool on /tmp/*", kind: KindDelete, in: "/tmp/*", want: Ask, rule: T},
	}
	for _, m := range []struct {
		name   string
		strict bool
		allow  map[string]bool
	}{{"default", false, nil}, {"all switches on", false, all}, {"strict", true, nil}} {
		t.Run(m.name, func(t *testing.T) {
			run(t, newNeighbourFixture(t, m.strict, m.allow), asked)
		})
	}
	// With 「删除」 on, a file or folder in /tmp is done directly, as
	// before; without it, it is ask.delete (outside the workspace).
	f := newNeighbourFixture(t, false, all)
	run(t, f, []tc{
		{name: "rm -rf /tmp/kiro-img", in: "rm -rf /tmp/kiro-img", want: Allow},
		{name: "rm -rf /tmp/kiro-img/*", in: "rm -rf /tmp/kiro-img/*", want: Allow},
		{name: "rm /tmp/a.txt", in: "rm /tmp/a.txt", want: Allow},
		{name: "rm -rf /private/tmp/x/", in: "rm -rf /private/tmp/x/", want: Allow},
		{name: "find /tmp/x -delete", in: "find /tmp/x -name '*.o' -delete", want: Allow},
		{name: "cd /tmp/x && rm -rf *", in: "cd /tmp/x && rm -rf *", want: Allow},
		{name: "delete tool on /tmp/a.txt", kind: KindDelete, in: "/tmp/a.txt", want: Allow},
		{name: "writing in /tmp", in: "touch /tmp/a.txt", want: Allow},
	})
	g := newNeighbourFixture(t, false, nil)
	run(t, g, []tc{
		{name: "rm -rf /tmp/kiro-img asks", in: "rm -rf /tmp/kiro-img", want: Ask, rule: RuleDelete},
	})
	// An AI team dispatch (/private/tmp a temporary folder): what is in
	// /tmp is done directly, all of it is RuleDeleteTmp.
	h := newFixture(t)
	h.env.Loose = true
	h.env.MoreTemp = []string{"/private/tmp"}
	p, err := New(h.env)
	if err != nil {
		t.Fatal(err)
	}
	h.p = p
	run(t, h, []tc{
		{name: "team rm -rf /tmp/x", in: "rm -rf /tmp/ar-x", want: Allow},
		{name: "team rm -rf /tmp/x/*", in: "rm -rf /tmp/ar-x/*", want: Allow},
		{name: "team find /tmp/x -delete", in: "find /tmp/ar-x -delete", want: Allow},
		{name: "team rm -rf /tmp/*", in: "rm -rf /tmp/*", want: Ask, rule: T},
		{name: "team find /tmp -delete", in: "find /tmp -delete", want: Ask, rule: T},
		{name: "team rm -rf /tmp", in: "rm -rf /tmp", want: Ask, rule: T},
		{name: "team rm -rf /private/tmp/*", in: "rm -rf /private/tmp/*", want: Ask, rule: T},
	})
}

// Env.Kept (an AI team dispatch's copy of the commit under review) is not
// deleted or moved away as a whole, nor is a folder containing it, even
// when it lies in TempDir or a MoreTemp folder (/private/tmp, written as
// /tmp too); what is inside it is still a temporary folder's.
func TestDeleteKept(t *testing.T) {
	K := RuleDeleteKept
	for _, where := range []struct{ name, handoff string }{
		{"in TempDir", "{tmp}/a/handoff"},
		{"in /private/tmp", "/private/tmp/ar-kept-x/handoff"},
		{"in /tmp", "/tmp/ar-kept-y/handoff"},
	} {
		t.Run(where.name, func(t *testing.T) {
			f := newFixture(t)
			f.env.Loose = true
			h := f.expand(where.handoff)
			snap := h + "/agentrelay/T-1/r1/snapshot-a7c41e2"
			f.env.MoreTemp = []string{"/private/tmp", snap}
			f.env.Kept = []string{snap}
			p, err := New(f.env)
			if err != nil {
				t.Fatal(err)
			}
			f.p = p
			run(t, f, []tc{
				{name: "build in the copy", in: "cd " + snap + " && mkdir -p build && go test ./... && rm -rf build", want: Allow},
				{name: "rm -rf in the copy", in: "rm -rf " + snap + "/build", want: Allow},
				{name: "rm -rf the copy's files", in: "rm -rf " + snap + "/*", want: Allow},
				{name: "delete tool in the copy", kind: KindDelete, in: snap + "/build/app", want: Allow},
				{name: "rm -rf the copy", in: "rm -rf " + snap, want: Deny, rule: K},
				{name: "rm -rf the copy/", in: "rm -rf " + snap + "/", want: Deny, rule: K},
				{name: "rm -rf copy/..", in: "rm -rf " + snap + "/build/../", want: Deny, rule: K},
				{name: "cd copy && rm -rf .", in: "cd " + snap + " && rm -rf .", want: Deny, rule: K},
				{name: "rm -rf the round", in: "rm -rf " + h + "/agentrelay/T-1/r1", want: Deny, rule: K},
				{name: "rm -rf the handoff", in: "rm -rf " + h, want: Deny, rule: K},
				{name: "rm -rf over it by a wildcard", in: "rm -rf " + h + "/agentrelay/*", want: Deny, rule: K},
				{name: "mv the copy away", in: "mv " + snap + " {tmp}/gone", want: Deny, rule: K},
				{name: "find over it -delete", in: "find " + h + " -delete", want: Deny, rule: K},
				{name: "delete tool on the copy", kind: KindDelete, in: snap, want: Deny, rule: K},
				{name: "delete tool on the handoff", kind: KindDelete, in: h, want: Deny, rule: K},
				{name: "a folder next to it", in: "rm -rf " + h + "/agentrelay/T-2", want: Allow},
			})
		})
	}
}
