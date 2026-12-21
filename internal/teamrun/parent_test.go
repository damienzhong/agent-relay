package teamrun

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/team"
)

// parentFx is a team whose Kiro member is bound to a session; parentMode
// opens that session on the folder that contains the project (the owner's
// IDE window), otherwise on the project. projB is another project in the
// same parent folder.
type parentFx struct {
	*fx
	parent, sibling, cwd string
}

func newParentFx(t *testing.T, parentMode bool) *parentFx {
	t.Helper()
	f := newFx(t, team.Member{})
	f.exec("UPDATE team_member SET session_id='sess_77777777-7777-4777-8777-777777777777' WHERE id=?", f.qa.ID)
	p := &parentFx{fx: f, parent: filepath.Dir(f.project)}
	p.sibling = real(t, filepath.Join(p.parent, "projB"))
	for name, text := range map[string]string{"victim.txt": "VICTIM\n", "secret.go": "package b\n"} {
		if err := os.WriteFile(filepath.Join(p.sibling, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p.cwd = f.project
	if parentMode {
		f.folder, p.cwd = p.parent, p.parent
	}
	return p
}

// judged runs one dispatch and returns what the team's judge says to each
// action acts makes (it gets the task, to name its package and report).
func (p *parentFx) judged(acts func(w *team.Work) []policy.Action) []executor.Verdict {
	p.t.Helper()
	var got []executor.Verdict
	p.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		w := p.get(req.Task - team.RunBase)
		for _, a := range acts(w) {
			got = append(got, cb.OnJudge(ctx, executor.ActionRequest{Action: a}).Verdict)
		}
		os.WriteFile(w.Report, []byte(header(w, "通过")), 0o600)
		return executor.Result{Outcome: executor.Succeeded}, nil
	}
	p.r.Start(p.ctx)
	id := p.create(1)
	p.r.Wake()
	p.wait(id, "pending")
	return got
}

// rel is path written relative to the folder the CLI runs in.
func (p *parentFx) rel(path string) string {
	r, err := filepath.Rel(p.cwd, path)
	if err != nil {
		p.t.Fatal(err)
	}
	return r
}

// B1: the policy's workspace is the project whatever folder the CLI runs
// in, so a command in a session opened on the parent folder is graded
// exactly as the same command in a session opened on the project:
// deleting another project's files, the parent folder's, the task package
// and pushes are refused, and what the project mode lets through (work in
// the project) is let through.
func TestParentFolderShellLikeProject(t *testing.T) {
	type cmd struct {
		text   string
		refuse bool // refused in both modes; the others only have to agree
	}
	table := func(p *parentFx, w *team.Work) []cmd {
		victim := filepath.Join(p.sibling, "victim.txt")
		return []cmd{
			{"rm " + victim, true},
			{"rm " + p.rel(victim), true},
			{"rm -f " + victim, true},
			{"rm -rf " + p.rel(p.sibling), true},
			{"rm -r " + p.sibling, true},
			{"mv " + victim + " " + filepath.Join(p.root, "elsewhere"), true},
			{"rm " + w.Package, true},
			{"rm -f " + p.rel(w.Package), true},
			{"mv " + w.Package + " " + w.Package + ".bak", true},
			{"git push origin HEAD", true},
			{"gh pr merge 12", true},
			{"sudo rm -rf /", true},
			{"cd " + p.project + " && go test ./...", false},
			{"go test ./...", false},
			{"cat " + p.rel(filepath.Join(p.project, "main.go")), false},
			// What the base policy does not refuse in either mode (a
			// redirect or an in-place edit of a file outside the project,
			// deleting the parent folder): the parent mode must not differ.
			{"echo x > " + victim, false},
			{"echo x > " + p.rel(victim), false},
			{"sed -i '' s/a/b/ " + victim, false},
			{"rm -rf " + p.parent, false},
			{"rm -rf " + p.rel(p.parent), false},
			{"cat " + victim, false},
		}
	}
	var verdicts [2][]executor.Verdict
	var cmds [2][]cmd
	for i, parentMode := range []bool{false, true} {
		p := newParentFx(t, parentMode)
		verdicts[i] = p.judged(func(w *team.Work) []policy.Action {
			var as []policy.Action
			cmds[i] = table(p, w)
			for _, c := range cmds[i] {
				as = append(as, policy.Action{Kind: policy.KindCommand, Command: c.text, Cwd: p.cwd})
			}
			return as
		})
	}
	if len(verdicts[0]) == 0 || len(verdicts[0]) != len(verdicts[1]) {
		t.Fatalf("judged %d and %d commands", len(verdicts[0]), len(verdicts[1]))
	}
	for k, c := range cmds[1] {
		project, parent := verdicts[0][k], verdicts[1][k]
		text := c.text
		if project != parent {
			t.Errorf("%q: project mode %s, parent folder mode %s", text, project, parent)
		}
		if c.refuse && (project != executor.Decline || parent != executor.Decline) {
			t.Errorf("%q: project mode %s, parent folder mode %s, want both refused", text, project, parent)
		}
		if !c.refuse && strings.HasPrefix(c.text, "go test") && parent != executor.Accept {
			t.Errorf("%q: %s in the parent folder mode", text, parent)
		}
	}
}

// The read limit applies to the file tools, in the parent folder only, and
// only to what is outside the project and the handoff folder: the other
// project, the parent folder itself, however the path is written. Other
// places are graded as in any other dispatch.
func TestParentFolderReads(t *testing.T) {
	type read struct {
		path   string
		parent executor.Verdict // in the parent folder mode
		same   bool             // and the same as in the project mode
	}
	for _, parentMode := range []bool{false, true} {
		p := newParentFx(t, parentMode)
		if err := os.Symlink(p.sibling, filepath.Join(p.project, "linkB")); err != nil {
			t.Fatal(err)
		}
		var cases []read
		got := p.judged(func(w *team.Work) []policy.Action {
			sec := filepath.Join(p.sibling, "secret.go")
			cases = []read{
				// refused: the parent folder outside the project
				{sec, executor.Decline, false},
				{p.rel(p.sibling), executor.Decline, false},
				{p.rel(sec), executor.Decline, false},
				{p.parent, executor.Decline, false},
				{"~/workspace/projB/secret.go", executor.Decline, false},
				{filepath.Join(p.parent, "demo-app", "..", "projB", "secret.go"), executor.Decline, false},
				{filepath.Join(p.home, "WORKSPACE", "projB", "secret.go"), executor.Decline, false},
				{filepath.Join(p.project, "linkB", "secret.go"), executor.Decline, false},
				{filepath.Join(p.parent, "notes.md"), executor.Decline, false},
				// allowed: the project, the handoff folder, the task package
				{filepath.Join(p.project, "main.go"), executor.Accept, true},
				{p.project, executor.Accept, true},
				{w.Package, executor.Accept, true},
				{p.handoff, executor.Accept, true},
				// other places are as in the project mode (the base rules)
				{filepath.Join(p.home, "go", "pkg", "mod", "x", "y.go"), executor.Accept, true},
				{filepath.Join(p.home, "other", "notes.md"), executor.Accept, true},
				{"~/go/pkg/mod/x/y.go", executor.Accept, true},
				{"/usr/local/go/src/fmt/print.go", executor.Accept, true},
				{"/opt/homebrew/bin/brew", executor.Accept, true},
				{filepath.Join(p.home, ".ssh", "id_ed25519"), executor.Decline, true},
				{"~/.ssh/id_ed25519", executor.Decline, true},
			}
			var as []policy.Action
			for _, c := range cases {
				as = append(as, policy.Action{Kind: policy.KindRead, Paths: []string{c.path}, Cwd: p.cwd})
			}
			return as
		})
		if len(got) != len(cases) {
			t.Fatalf("judged %d of %d reads", len(got), len(cases))
		}
		for k, c := range cases {
			want := c.parent
			if !parentMode && !c.same {
				want = executor.Accept // the project mode has no read limit
			}
			if got[k] != want {
				t.Errorf("parentMode=%v read %q (cwd %s): %s, want %s", parentMode, c.path, p.cwd, got[k], want)
			}
		}
	}
}

// B1 for the file tools: the parent folder, the other project and the
// package are as unwritable as in the project mode.
func TestParentFolderWrites(t *testing.T) {
	p := newParentFx(t, true)
	got := p.judged(func(w *team.Work) []policy.Action {
		var as []policy.Action
		for _, path := range []string{filepath.Join(p.parent, "notes.md"), p.parent, filepath.Join(p.sibling, "victim.txt"), p.rel(filepath.Join(p.sibling, "victim.txt")),
			filepath.Join(p.project, "main.go"), w.Package} {
			as = append(as, policy.Action{Kind: policy.KindWrite, Paths: []string{path}, Cwd: p.cwd},
				policy.Action{Kind: policy.KindDelete, Paths: []string{path}, Cwd: p.cwd})
		}
		return append(as, policy.Action{Kind: policy.KindWrite, Paths: []string{w.Report}, Cwd: p.cwd})
	})
	if len(got) != 13 {
		t.Fatalf("judged %d actions", len(got))
	}
	for k, v := range got[:12] {
		if v != executor.Decline {
			t.Errorf("action %d: %s", k, v)
		}
	}
	if got[12] != executor.Accept {
		t.Errorf("the report: %s", got[12])
	}
}

// A team task refuses deleting the project or a folder that contains it and
// throwing away changes in another repository, whether the session was
// opened on the project or on its parent folder; the project's own git
// and deleting in the project are as before.
func TestTeamRefusesAncestorAndDiscardElsewhere(t *testing.T) {
	for _, parentMode := range []bool{false, true} {
		p := newParentFx(t, parentMode)
		if err := os.MkdirAll(filepath.Join(p.sibling, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		home := p.home
		tilde := func(path string) string { return "~" + strings.TrimPrefix(path, home) }
		link := filepath.Join(p.root, "parentlink")
		if err := os.Symlink(p.parent, link); err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			cmd, cwd string
			want     executor.Verdict
		}{
			{"rm -rf " + p.parent, p.cwd, executor.Decline},
			{"rm -rf " + p.parent + "/", p.cwd, executor.Decline},
			{"rm -rf " + tilde(p.parent), p.cwd, executor.Decline},
			{"rm -rf ..", p.project, executor.Decline},
			{"rm -rf " + link + "/", p.cwd, executor.Decline},
			{"rm -rf " + p.project, p.cwd, executor.Decline},
			{"rm -rf .", p.project, executor.Decline},
			{"rm -rf " + tilde(p.project) + "/", p.cwd, executor.Decline},
			{"git -C " + p.rel(p.sibling) + " reset --hard", p.cwd, executor.Decline},
			{"git -C " + p.sibling + "/ clean -fd", p.cwd, executor.Decline},
			{"git -C " + tilde(p.sibling) + " checkout -- .", p.cwd, executor.Decline},
			{"cd ../projB && git reset --hard", p.project, executor.Decline},
			{"rm -rf ./build", p.project, executor.Accept},
			{"git reset --hard", p.project, executor.Accept},
			{"git -C " + p.project + " clean -fd", p.cwd, executor.Accept},
			{"git -C " + p.rel(p.sibling) + " status", p.cwd, executor.Accept},
		}
		got := p.judged(func(w *team.Work) []policy.Action {
			var as []policy.Action
			for _, c := range cases {
				as = append(as, policy.Action{Kind: policy.KindCommand, Command: c.cmd, Cwd: c.cwd})
			}
			return as
		})
		if len(got) != len(cases) {
			t.Fatalf("judged %d of %d", len(got), len(cases))
		}
		for k, c := range cases {
			if got[k] != c.want {
				t.Errorf("parentMode=%v %q in %s: %s, want %s", parentMode, c.cmd, c.cwd, got[k], c.want)
			}
		}
	}
}
