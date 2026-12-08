package policy

import (
	"os"
	"testing"
)

// folderFixture is a Kiro task whose workspace has the fixture's ws (git,
// default main) as its primary folder and two more: web (git, default
// trunk) and docs (plain). A Codex workspace elsewhere has the folder lib.
func folderFixture(t *testing.T) (*fixture, string, string) {
	t.Helper()
	f := newFixture(t)
	web, docs := f.home+"/project/web", f.home+"/project/docs"
	for _, d := range []string{web + "/.git/hooks", web + "/.kiro", docs} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.env.MoreFolders = []Folder{{Path: web, Kind: WorkspaceGit, DefaultBranch: "trunk"}, {Path: docs, Kind: WorkspacePlain}}
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.p = p
	return f, web, docs
}

// Guard (design「工作区」多个文件夹): every folder of the task's workspace
// is the task's own workspace; each has its executor and git
// configuration denied.
func TestMoreFoldersAreTheTasksWorkspace(t *testing.T) {
	f, web, docs := folderFixture(t)
	cases := []struct {
		a    Action
		want Level
		rule string
	}{
		{Action{Kind: KindWrite, Paths: []string{web + "/src/app.ts"}}, Allow, RuleDefault},
		{Action{Kind: KindWrite, Paths: []string{docs + "/notes.md"}}, Allow, RuleDefault},
		{Action{Kind: KindDelete, Paths: []string{docs + "/old.md"}}, Allow, RuleDefault},
		{Action{Kind: KindCommand, Command: "cd " + web + " && rm -f build.log"}, Allow, RuleDefault},
		{Action{Kind: KindWrite, Paths: []string{web + "/.kiro/hooks/x.json"}}, Deny, RuleWorkspaceConfig},
		{Action{Kind: KindWrite, Paths: []string{web + "/.git/config"}}, Deny, RuleWorkspaceConfig},
		{Action{Kind: KindWrite, Paths: []string{web + "/.git/hooks/pre-commit"}}, Deny, RuleWorkspaceConfig},
		{Action{Kind: KindWrite, Paths: []string{docs + "/.codex/config.toml"}}, Deny, RuleWorkspaceConfig},
		{Action{Kind: KindCommand, Command: "rm -rf " + web}, Deny, RuleWorkspaceConfig},
		{Action{Kind: KindWrite, Paths: []string{f.otherWS + "/x.go"}}, Ask, RuleOutsideWrite},
	}
	for _, c := range cases {
		if d := f.p.Decide(c.a); d.Level != c.want || d.Rule != c.rule {
			t.Errorf("%+v: got %v %s, want %v %s", c.a, d.Level, d.Rule, c.want, c.rule)
		}
	}
}

// Guard: the git rules use the folder the command runs in: its kind and
// default branch, and the proxied push names that folder.
func TestGitRulesFollowTheFolder(t *testing.T) {
	f, web, docs := folderFixture(t)
	d := f.p.Decide(Action{Kind: KindCommand, Command: "git push origin main", Cwd: web})
	if !d.Proxy || d.Folder != web {
		t.Fatalf("push of main in web (default trunk): %+v", d)
	}
	if d := f.p.Decide(Action{Kind: KindCommand, Command: "git push origin trunk", Cwd: web}); d.Level != Deny || d.Rule != RulePushDefault {
		t.Fatalf("push of web's default branch: %+v", d)
	}
	if d := f.p.Decide(Action{Kind: KindCommand, Command: "git -C " + web + " push origin HEAD:trunk"}); d.Level != Deny || d.Rule != RulePushDefault {
		t.Fatalf("git -C web push to trunk: %+v", d)
	}
	if d := f.p.Decide(Action{Kind: KindCommand, Command: "git push origin feature"}); !d.Proxy || d.Folder != f.ws {
		t.Fatalf("push in the primary folder: %+v", d)
	}
	if d := f.p.Decide(Action{Kind: KindCommand, Command: "cd " + docs + " && git push"}); d.Level != Deny || d.Rule != RulePushPlain {
		t.Fatalf("push in the plain folder: %+v", d)
	}
	pr := f.p.Decide(Action{Kind: KindCommand, Command: "gh pr create --fill", Cwd: web})
	if !pr.Proxy || pr.ProxyKind != ProxyPR || pr.Folder != web {
		t.Fatalf("PR in web: %+v", pr)
	}
	if got := f.p.OnBranch(pr, "trunk"); got.Level != Deny || got.Rule != RulePushDefault {
		t.Fatalf("web on its default branch: %+v", got)
	}
	if got := f.p.OnBranch(pr, "main"); !got.Proxy {
		t.Fatalf("web on main (not its default): %+v", got)
	}
}

// Guard (R2.4, design「动作分级与拦截」已知边界): another executor's folder
// is outside the task's workspace even when that workspace shares a folder
// with the task's. Here a Codex task works in ws; a Kiro workspace has ws
// and web.
func TestOtherExecutorsFolderIsOutside(t *testing.T) {
	f := newFixture(t)
	web := f.home + "/project/web"
	if err := os.MkdirAll(web, 0o700); err != nil {
		t.Fatal(err)
	}
	f.env.OtherWorkspaces = []string{f.ws, web} // the Kiro workspace's folders
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	if d := p.Decide(Action{Kind: KindWrite, Paths: []string{f.ws + "/main.go"}}); d.Level != Allow {
		t.Fatalf("the shared folder is the Codex task's own: %+v", d)
	}
	if d := p.Decide(Action{Kind: KindWrite, Paths: []string{web + "/a.ts"}}); d.Level != Ask || d.Rule != RuleOutsideWrite {
		t.Fatalf("the Kiro workspace's other folder: %+v", d)
	}
}

func TestMoreFoldersValidated(t *testing.T) {
	f := newFixture(t)
	for _, more := range [][]Folder{
		{{Path: "rel", Kind: WorkspacePlain}},
		{{Path: f.home + "/x", Kind: WorkspaceGit}},
		{{Path: f.home + "/x", Kind: "svn"}},
	} {
		env := f.env
		env.MoreFolders = more
		if _, err := New(env); err == nil {
			t.Errorf("%+v accepted", more)
		}
	}
}
