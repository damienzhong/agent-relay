package confchange

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/store"
)

type fx struct {
	t       *testing.T
	db      *sql.DB
	project string
	bare    string
	ghLog   string
	svc     *Service
	told    []Change
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@x")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newFx: a project with a commit on main, origin a GitHub URL whose pushes
// go to a local bare repository, a fake gh and a team with gate on/off.
func newFx(t *testing.T, gate bool) *fx {
	root := t.TempDir()
	f := &fx{t: t, project: filepath.Join(root, "huiying"), bare: filepath.Join(root, "origin.git"), ghLog: filepath.Join(root, "gh.log")}
	os.MkdirAll(filepath.Join(f.project, ".kiro/steering"), 0o755)
	run(t, root, "init", "-q", "--bare", f.bare)
	run(t, root, "init", "-q", "-b", "main", f.project)
	os.WriteFile(filepath.Join(f.project, ".kiro/steering/ohos.md"), []byte("# 打鸿蒙包\n\n- 先拷签名\n"), 0o644)
	os.WriteFile(filepath.Join(f.project, "README.md"), []byte("x\n"), 0o644)
	run(t, f.project, "add", ".")
	run(t, f.project, "commit", "-qm", "init")
	run(t, f.project, "config", "remote.origin.url", "git@github.com:me/huiying.git")
	run(t, f.project, "config", "remote.origin.pushurl", f.bare)
	run(t, f.project, "config", "user.name", "T")
	run(t, f.project, "config", "user.email", "t@x")
	run(t, f.project, "push", "-q", f.bare, "main:main")
	run(t, f.project, "update-ref", "refs/remotes/origin/main", "main")
	// The owner has an edit not committed: it must stay.
	os.WriteFile(filepath.Join(f.project, "README.md"), []byte("我没提交的改动\n"), 0o644)
	gh := filepath.Join(root, "gh")
	os.WriteFile(gh, []byte("#!/bin/sh\necho \"$@\" >> "+f.ghLog+"\ncase \"$2\" in create) echo https://github.com/me/huiying/pull/31;; view) echo abc123;; esac\n"), 0o755)
	db, err := store.Open(filepath.Join(root, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f.db = db
	if _, err := db.Exec("INSERT INTO ai_team(id,name,project,gate_release) VALUES(1,'骑牛记账本',?,?)", f.project, gate); err != nil {
		t.Fatal(err)
	}
	f.svc = &Service{DB: db, Git: "git", GH: gh, NoFetch: true, Notify: func(_ context.Context, c Change) { f.told = append(f.told, c) }}
	return f
}

func (f *fx) status() string { return run(f.t, f.project, "status", "--porcelain") }

// 开关开着：本机提交到新分支，只动这一个文件，工作区和当前分支不动；等主人批，批了推分支、开 PR、合并，删掉本地分支。
func TestProposeWaitApprove(t *testing.T) {
	f := newFx(t, true)
	ctx := context.Background()
	before := f.status()
	text, ok, err := f.svc.MainText(ctx, f.project, ".kiro/steering/ohos.md")
	if err != nil || !ok {
		t.Fatal(err)
	}
	c, err := f.svc.Propose(ctx, Input{TeamID: 1, Project: f.project, Path: ".kiro/steering/ohos.md", Text: text + "- 再查有效期\n", Hash: Hash(text, true), Request: "req-0001", Channel: "console"})
	if err != nil || c.State != Waiting || c.Branch != "agentrelay/config-1" || c.Added != 1 || c.Removed != 0 {
		t.Fatalf("%+v %v", c, err)
	}
	if got := f.status(); got != before || run(t, f.project, "branch", "--show-current") != "main" {
		t.Fatalf("working tree touched: %q", got)
	}
	if got := run(t, f.project, "diff-tree", "--no-commit-id", "--name-only", "-r", "main", c.Branch); got != ".kiro/steering/ohos.md" {
		t.Fatalf("commit changed %q", got)
	}
	if len(f.told) != 1 || f.told[0].State != Waiting {
		t.Fatalf("told %+v", f.told)
	}
	// The same request again is the same change; another for the same file is refused.
	if again, _ := f.svc.Propose(ctx, Input{TeamID: 1, Project: f.project, Path: ".kiro/steering/ohos.md", Text: "x", Request: "req-0001"}); again.ID != c.ID {
		t.Fatalf("again %+v", again)
	}
	if _, err := f.svc.Propose(ctx, Input{TeamID: 1, Project: f.project, Path: ".kiro/steering/ohos.md", Text: "y\n", Request: "req-0002"}); err == nil || !strings.Contains(err.Error(), "在路上") {
		t.Fatalf("second open change: %v", err)
	}
	c, words, err := f.svc.Decide(ctx, c.ID, true, "phone")
	if err != nil || !strings.Contains(words, "批准了") {
		t.Fatalf("%s %v", words, err)
	}
	f.svc.Wait()
	c, _ = f.svc.Get(ctx, c.ID)
	if c.State != Merged || c.PRNumber != 31 || c.MergedAt != "abc123" || c.Channel != "phone" {
		t.Fatalf("merged %+v", c)
	}
	if got := run(t, f.bare, "log", "-1", "--format=%s", c.Commit); !strings.HasPrefix(got, "配置：改 .kiro/steering/ohos.md") {
		t.Fatalf("pushed %q", got)
	}
	log, _ := os.ReadFile(f.ghLog)
	if !strings.Contains(string(log), "pr create --repo me/huiying --base main --head agentrelay/config-1") || !strings.Contains(string(log), "pr merge https://github.com/me/huiying/pull/31 --repo me/huiying --merge") {
		t.Fatalf("gh %s", log)
	}
	if out, _ := exec.Command("git", "-C", f.project, "rev-parse", "--verify", "--quiet", "refs/heads/agentrelay/config-1").Output(); len(out) > 0 {
		t.Fatal("local branch left")
	}
	if out, _ := exec.Command("git", "-C", f.bare, "rev-parse", "--verify", "--quiet", "refs/heads/agentrelay/config-1").Output(); len(out) > 0 {
		t.Fatal("branch left on origin")
	}
	if len(f.told) != 2 || f.told[1].State != Merged {
		t.Fatalf("told %+v", f.told)
	}
	// 撤回: the old content again, as a change of its own (GitHub merged it).
	run(t, f.project, "update-ref", "refs/remotes/origin/main", c.Commit)
	u, words, err := f.svc.Undo(ctx, c.ID, "phone")
	if err != nil || u.State != Waiting || u.Text() != text {
		t.Fatalf("undo %+v %s %v", u, words, err)
	}
}

// 开关关着：自动合并；不要：删掉本地分支；main 在打开后变了、和 main 一样、不许写的路径、JSON 坏了都拦下。
func TestAutoRejectAndRefusals(t *testing.T) {
	f := newFx(t, false)
	ctx := context.Background()
	c, err := f.svc.Propose(ctx, Input{TeamID: 1, Project: f.project, Path: RulesPath, Kind: "rules", Text: "# 规矩\n- 金额保留两位\n", Request: "req-rules"})
	if err != nil || c.State != Merging || !c.Auto || c.Existed {
		t.Fatalf("%+v %v", c, err)
	}
	f.svc.Wait()
	if c, _ = f.svc.Get(ctx, c.ID); c.State != Merged {
		t.Fatalf("auto %+v", c)
	}
	if !strings.Contains(string(must(os.ReadFile(f.ghLog))), "团队规矩写进 .kiro/steering/agentrelay-rules.md") {
		t.Fatal("rules title")
	}

	f2 := newFx(t, true)
	c2, _ := f2.svc.Propose(ctx, Input{TeamID: 1, Project: f2.project, Path: "AGENTS.md", Text: "# 约定\n", Request: "req-agents"})
	if _, words, _ := f2.svc.Decide(ctx, c2.ID, false, "console"); !strings.Contains(words, "不要了") {
		t.Fatal(words)
	}
	if c2, _ = f2.svc.Get(ctx, c2.ID); c2.State != Rejected {
		t.Fatalf("rejected %+v", c2)
	}
	if _, words, _ := f2.svc.Decide(ctx, c2.ID, true, "console"); !strings.Contains(words, "不要") {
		t.Fatalf("approve after reject: %s", words)
	}
	for _, in := range []Input{
		{Path: ".kiro/steering/ohos.md", Text: "z\n", Hash: "stale"},
		{Path: ".kiro/steering/ohos.md", Text: "# 打鸿蒙包\n\n- 先拷签名\n"},
		{Path: "../x.md", Text: "x"},
		{Path: ".git/config", Text: "x"},
		{Path: "app/main.dart", Text: "x"},
		{Path: ".kiro/settings/mcp.json", Text: "{bad"},
	} {
		in.TeamID, in.Project, in.Request = 1, f2.project, "req-bad-"+strings.NewReplacer("/", "_", ".", "_").Replace(in.Path)+in.Hash
		if c, err := f2.svc.Propose(ctx, in); err == nil {
			t.Fatalf("%+v went through: %+v", in, c)
		}
	}
}

// origin 不是 GitHub：停下说原因，分支留在本机；重做按最新 main 再提交。
func TestNotGitHubAndRedo(t *testing.T) {
	f := newFx(t, false)
	ctx := context.Background()
	run(t, f.project, "config", "remote.origin.url", "https://gitlab.com/me/x.git")
	c, _ := f.svc.Propose(ctx, Input{TeamID: 1, Project: f.project, Path: "AGENTS.md", Text: "# a\n", Request: "req-gl"})
	f.svc.Wait()
	if c, _ = f.svc.Get(ctx, c.ID); c.State != Failed || !strings.Contains(c.Problem, "不是 GitHub") {
		t.Fatalf("%+v", c)
	}
	run(t, f.project, "config", "remote.origin.url", "git@github.com:me/huiying.git")
	n, words, err := f.svc.Redo(ctx, c.ID, "phone")
	f.svc.Wait()
	if err != nil || n.ID == c.ID {
		t.Fatalf("redo %+v %s %v", n, words, err)
	}
	if n, _ = f.svc.Get(ctx, n.ID); n.State != Merged {
		t.Fatalf("redone %+v", n)
	}
}

func TestDiff(t *testing.T) {
	d := Diff("a\nb\nc\nd\ne\nf\ng\nh\n", "a\nb\nc\nd\nE\nf\ng\nh\n")
	var ops string
	for _, l := range d {
		ops += l.Op
	}
	if ops != "…   -+   " {
		t.Fatalf("%q", ops)
	}
}

func must[T any](v T, _ error) T { return v }
