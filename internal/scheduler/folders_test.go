package scheduler

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// judgedWriteAt is judgedWrite for an absolute path, in any folder.
func judgedWriteAt(path, content string, next play) play {
	return func(l *live) executor.Result {
		j := l.cb.OnJudge(l.ctx, executor.ActionRequest{Action: policy.Action{Kind: policy.KindWrite, Paths: []string{path},
			Cwd: l.req.Workspace}, Changes: []executor.FileChange{{Path: path, Change: executor.ChangeAdded}}})
		l.mu.Lock()
		l.got = append(l.got, j)
		l.mu.Unlock()
		if j.Verdict == executor.Accept {
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				panic(err)
			}
		}
		return next(l)
	}
}

// Guard (design「工作区」多个文件夹): a Kiro workspace's second folder goes
// to the executor, writes there are allowed and on the round's file list
// after the folder's name; the card's branch is the primary folder's.
func TestKiroWorkspaceSecondFolder(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	web := filepath.Join(f.root, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	f.sql(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, added_at) VALUES (1, 1, ?, 'plain', 0)`, web)
	f.exec[task.Kiro].then(judgedWriteAt(filepath.Join(web, "index.html"), "<p>hi</p>\n",
		judgedWriteAt(filepath.Join(f.repo, "b.txt"), "B\n", done("改好了"))))
	f.send(f.text(chatA, "两个文件夹各改一个文件"))
	l := f.started(task.Kiro)
	if l.req.Workspace != f.repo || !reflect.DeepEqual(l.req.MoreFolders, []string{web}) {
		t.Fatalf("request %s %v", l.req.Workspace, l.req.MoreFolders)
	}
	r := f.lastRound(chatA)
	card := f.endCard(r)
	for _, j := range l.judgements() {
		if j.Verdict != executor.Accept {
			t.Fatalf("judgements %+v", l.judgements())
		}
	}
	want := []FileChange{{Path: "web/index.html", Change: "added"}, {Path: "repo/b.txt", Change: "added"}}
	if !reflect.DeepEqual(card.Files, want) || card.Git == nil || card.Git.Branch != "main" {
		t.Fatalf("card files %+v git %+v", card.Files, card.Git)
	}
	f.readIs(filepath.Join(web, "index.html"), "<p>hi</p>\n")
}

// Guard (R2.4): the Codex task's workspace (3, the same repo folder as
// Kiro's workspace 1) is its own; the Kiro workspace's second folder is
// outside it.
func TestOtherExecutorsSecondFolderOutside(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	web := filepath.Join(f.root, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	f.sql(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, added_at) VALUES (1, 1, ?, 'plain', 0)`, web)
	w, err := f.store.Workspace(f.ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.s.policyFor(f.ctx, task.RunInfo{Workspace: w}, prepared{workDir: w.RealPath, inbox: f.s.inboxDir(9)})
	if err != nil {
		t.Fatal(err)
	}
	if d := p.Decide(policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(f.repo, "x.go")}}); d.Level != policy.Allow {
		t.Fatalf("the shared folder: %+v", d)
	}
	if d := p.Decide(policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(web, "x.ts")}}); d.Level != policy.Ask ||
		d.Rule != policy.RuleOutsideWrite {
		t.Fatalf("Kiro's second folder from the Codex task: %+v", d)
	}
}

// Guard (R5.11): /ws lists only the workspaces of the chat's line's
// executor and does not switch to the other executor's.
func TestWorkspaceListOnlyLineExecutor(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.send(f.text(chatA, "/ws"))
	r := f.lastReply()
	if r.Kind != ReplyWorkspaces || len(r.Workspaces) != 2 || r.Workspaces[0].ID != 1 || r.Workspaces[1].ID != 2 || r.Current != 1 {
		t.Fatalf("/ws %+v", r)
	}
	for _, w := range r.Workspaces {
		if w.Executor != task.Codex {
			t.Fatalf("listed %+v", w)
		}
	}
	f.send(f.text(chatA, "/ws 3"))
	if r := f.lastReply(); r.Kind != ReplyWorkspaceUnknown || len(r.Workspaces) != 2 {
		t.Fatalf("/ws 3 %+v", r)
	}
	f.send(f.text(chatB, "/ws"))
	if r := f.lastReply(); len(r.Workspaces) != 2 || r.Workspaces[0].ID != 3 || r.Current != 3 {
		t.Fatalf("chat B /ws %+v", r)
	}
}

// Guard (design「工作区」: git 相关按命令所在的那个文件夹判定): in a Kiro
// workspace whose primary folder is plain and whose second folder is the
// git repository, a push run in the second folder is proxied there: the
// card shows that folder's branch and PushProxy pushes it.
func TestPushInSecondFolder(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	docs := filepath.Join(f.root, "docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	f.sql(`UPDATE workspace_root SET ordinal=1 WHERE workspace_id=1`)
	f.sql(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, login_path, added_at)
		VALUES (1, 0, ?, 'plain', ?, 0)`, docs, filepath.Join(f.root, "bin"))
	f.git(f.repo, "checkout", "-q", "-b", "feature")
	f.exec[task.Kiro].then(ask(policy.Action{Kind: policy.KindCommand, Command: "git push origin HEAD:other", Cwd: f.repo}))
	f.send(f.text(chatA, "push the repo"))
	run := f.started(task.Kiro)
	if run.req.Workspace != docs || run.req.Kind != executor.WorkspacePlain {
		t.Fatalf("request %s %s", run.req.Workspace, run.req.Kind)
	}
	round := f.lastRound(chatA)
	a := f.pendingApproval(f.taskOf(round).ID)
	if card := f.approvalCardOf(a.ID); card.Push == nil || card.Push.Branch != "feature" || card.Push.Base != "main" {
		t.Fatalf("approval card %+v", card)
	}
	f.approve(chatA, a, true)
	cont := f.started(task.Kiro)
	f.waitRound(round, task.RoundDone)
	if !strings.Contains(cont.req.Prompt, "已把 feature 推到 origin 的同名分支") {
		t.Fatalf("the AI was told %q", cont.req.Prompt)
	}
	if _, ok := remoteRefs(f)["refs/heads/feature"]; !ok {
		t.Fatalf("remote refs %v", remoteRefs(f))
	}
}
