package scheduler

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// judgedWrite writes a file the way both executors do: the write is judged
// first with the file change reported (Kiro fs_write, Codex fileChange),
// and only an accepted write happens.
func judgedWrite(name, content string, next play) play {
	return func(l *live) executor.Result {
		path := filepath.Join(l.req.Workspace, name)
		change := executor.ChangeModified
		if _, err := os.Stat(path); os.IsNotExist(err) {
			change = executor.ChangeAdded
		}
		j := l.cb.OnJudge(l.ctx, executor.ActionRequest{Action: policy.Action{Kind: policy.KindWrite, Paths: []string{path},
			Cwd: l.req.Workspace}, Changes: []executor.FileChange{{Path: path, Change: change}}})
		l.mu.Lock()
		l.got = append(l.got, j)
		l.mu.Unlock()
		if j.Verdict == executor.Accept {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				panic(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				panic(err)
			}
		}
		return next(l)
	}
}

// TestSameWorkspaceRunsAtOnce (design「数据模型」: 同一工作区的任务不互相排队，
// 执行器的工作目录是工作区本身): three tasks on the same workspace run at
// the same time, each in the workspace's real path; what they write is in
// the workspace; the data directory has no worktrees/ or copies/.
func TestSameWorkspaceRunsAtOnce(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			release := make(chan struct{})
			var lives []*live
			for i, name := range []string{"one.txt", "two.txt", "three.txt"} {
				f.exec[ex].then(writeFile(name, name+"\n", hold(release)))
				f.send(f.text(chatA, "/new task "+name))
				lives = append(lives, f.started(ex))
				if got := f.tasks(); got != i+1 {
					t.Fatalf("tasks = %d", got)
				}
			}
			f.eventually("three runs running at once", func() bool {
				return f.count(`SELECT COUNT(*) FROM run WHERE state='running'`) == 3
			})
			for _, l := range lives {
				if l.req.Workspace != f.repo {
					t.Errorf("#%d works in %s, want %s", l.req.Task, l.req.Workspace, f.repo)
				}
			}
			// A run is running before its fake executor has written the file.
			for _, name := range []string{"one.txt", "two.txt", "three.txt"} {
				f.eventually(name+" written", func() bool {
					b, err := os.ReadFile(filepath.Join(f.repo, name))
					return err == nil && string(b) == name+"\n"
				})
			}
			close(release)
			for _, l := range lives {
				id, _ := f.store.TaskIDByNumber(f.ctx, l.req.Task)
				f.waitRound(f.lastRoundOf(id), task.RoundDone)
			}
			for _, d := range []string{"worktrees", "copies", "objects"} {
				if _, err := os.Stat(filepath.Join(f.app, d)); !os.IsNotExist(err) {
					t.Errorf("%s/ in the data directory: %v", d, err)
				}
			}
		})
	}
}

// TestFileListPerTask (design「数据模型」: 文件清单只取本任务执行器报告并放行的
// 文件改动): two tasks on the same workspace write x.txt and y.txt and end
// together; each card lists only its own file. A write Policy refuses and
// a file a command changed are not on the list; the git card names the
// branch checked out.
func TestFileListPerTask(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			release := make(chan struct{})
			f.exec[ex].then(judgedWrite("x.txt", "X\n", judgedWrite(".git/hooks/pre-commit", "#!/bin/sh\n",
				writeFile("by-command.txt", "go fmt wrote me\n", hold(release)))))
			f.send(f.text(chatA, "/new write x"))
			f.started(ex)
			ra := f.lastRound(chatA)
			f.eventually("x.txt written", func() bool { _, err := os.Stat(filepath.Join(f.repo, "by-command.txt")); return err == nil })
			f.exec[ex].then(judgedWrite("y.txt", "Y\n", judgedWrite("x.txt", "X from the other task\n", hold(release))))
			f.send(f.text(chatA, "/new write y"))
			f.started(ex)
			rb := f.lastRound(chatA)
			close(release)
			f.waitRound(ra, task.RoundDone)
			f.waitRound(rb, task.RoundDone)
			if _, err := os.Stat(filepath.Join(f.repo, ".git", "hooks", "pre-commit")); !os.IsNotExist(err) {
				t.Errorf("the refused write happened: %v", err)
			}
			ca, cb := f.endCard(ra), f.endCard(rb)
			if want := []FileChange{{Path: "x.txt", Change: "added"}}; !reflect.DeepEqual(ca.Files, want) {
				t.Errorf("first card files %+v, want %+v", ca.Files, want)
			}
			if want := []FileChange{{Path: "y.txt", Change: "added"}, {Path: "x.txt", Change: "modified"}}; !reflect.DeepEqual(cb.Files, want) {
				t.Errorf("second card files %+v, want %+v", cb.Files, want)
			}
			if ca.Git == nil || ca.Git.Branch != "main" {
				t.Errorf("git part of the card %+v", ca.Git)
			}
			f.readIs(filepath.Join(f.repo, "by-command.txt"), "go fmt wrote me\n")
		})
	}
}
