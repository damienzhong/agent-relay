package scheduler

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/task"
)

// aiCommit commits a file on the task branch the way the AI does in the
// sandbox: git found through the worktree, objects in the task's object
// directory.
func aiCommit(name, content string, next play) play {
	return func(l *live) executor.Result {
		path := filepath.Join(l.req.CopyPath, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			panic(err)
		}
		for _, args := range [][]string{{"add", name}, {"commit", "-q", "-m", "ai: " + name}} {
			cmd := exec.Command("git", append([]string{"-C", l.req.CopyPath}, args...)...)
			cmd.Env = append(os.Environ(), "GIT_OBJECT_DIRECTORY="+l.req.Env.ObjectDir)
			if out, err := cmd.CombinedOutput(); err != nil {
				panic(string(out))
			}
		}
		return next(l)
	}
}

func remoteRefs(f *fixture) map[string]string {
	refs := map[string]string{}
	for _, line := range strings.Split(f.git(f.bare, "for-each-ref", "--format=%(refname) %(objectname)"), "\n") {
		if name, sha, ok := strings.Cut(line, " "); ok {
			refs[name] = sha
		}
	}
	return refs
}

// TestProxyPushOnlyTaskBranch: an approved "git push origin HEAD:other" is
// performed by PushProxy, outside the sandbox, as a push of the task branch
// to the remote branch of the same name: the bare remote only gains
// ar/<n>/*, main and other are untouched. The AI's own push never runs
// (Kiro: the continuation is told the result; Codex: decline with it), and
// a push to the default branch is refused without an approval card.
func TestProxyPushOnlyTaskBranch(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			before := remoteRefs(f)
			f.exec[ex].then(aiCommit("login.txt", "fixed\n", ask(command("git push origin HEAD:main"), command("git push origin HEAD:other"))))
			f.send(f.text(chatA, "fix login then push"))
			run := f.started(ex)
			round := f.lastRound(chatA)
			tk := f.taskOf(round)
			a := f.pendingApproval(tk.ID)
			if js := run.judgements(); len(js) == 0 || js[0].Verdict != executor.Decline || js[0].Paused {
				t.Fatalf("push to main: %+v", js)
			}
			card := f.approvalCardOf(a.ID)
			if cards := f.rec.approvalCards(); len(cards) != 1 || card.Push == nil || card.Push.Branch != tk.Branch || card.Push.Remote != "origin" {
				t.Fatalf("approval cards %+v", cards)
			}
			f.approve(chatA, a, true)
			var result string
			if ex == task.Kiro {
				cont := f.started(task.Kiro)
				result = cont.req.Prompt
			}
			f.waitRound(round, task.RoundDone)
			if ex == task.Codex {
				js := run.judgements()
				result = js[len(js)-1].Message
				if js[len(js)-1].Verdict != executor.Decline {
					t.Errorf("Codex push verdict %+v", js[len(js)-1])
				}
			}
			if !strings.Contains(result, "已把 "+tk.Branch+" 推到 origin 的同名分支") || !strings.Contains(result, "不要自己再执行这一步") {
				t.Errorf("the AI was told %q", result)
			}
			after := remoteRefs(f)
			for ref, sha := range before {
				if after[ref] != sha {
					t.Errorf("remote %s changed: %s -> %s", ref, sha, after[ref])
				}
			}
			var added []string
			for ref := range after {
				if _, ok := before[ref]; !ok {
					added = append(added, ref)
				}
			}
			if len(added) != 1 || added[0] != "refs/heads/"+tk.Branch || !strings.HasPrefix(tk.Branch, "ar/1/") {
				t.Errorf("remote gained %v (task branch %s)", added, tk.Branch)
			}
			if got := f.str(`SELECT state || '/' || kind FROM proxy_action`); got != "succeeded/push" {
				t.Errorf("proxy_action %s", got)
			}
			if n := f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type='proxy_executed' AND decision='succeeded'`); n != 1 {
				t.Errorf("proxy_executed audits = %d", n)
			}
			last := f.endCard(round)
			if last.State != CardDone || len(last.Proxies) != 1 || last.Git == nil || last.Git.Branch != tk.Branch {
				t.Errorf("done card %+v\n%s", last, f.rec.dump())
			}
			for _, n := range last.Notes {
				if n == NotePushBehind {
					t.Errorf("the push carried the commit, the card says it did not: %v", last.Notes)
				}
			}
		})
	}
}

// A push AgentRelay made before the AI committed leaves the commit only on
// the local branch; the done card says so instead of only 已代为推送 (the
// walkthrough: the AI's "git commit && git push" was held for the push,
// the push went out without the commit, the AI committed afterwards).
func TestDoneCardSaysCommitsAfterThePush(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			late := aiCommit("late.txt", "late\n", done("做完了"))
			if ex == task.Kiro {
				f.exec[ex].then(ask(command("git push origin HEAD")), late)
			} else {
				f.exec[ex].then(func(l *live) executor.Result {
					if r := ask(command("git push origin HEAD"))(l); r.Outcome != executor.Succeeded {
						return r
					}
					return late(l)
				})
			}
			f.send(f.text(chatA, "push then commit"))
			f.started(ex)
			round := f.lastRound(chatA)
			tk := f.taskOf(round)
			f.approve(chatA, f.pendingApproval(tk.ID), true)
			f.waitRound(round, task.RoundDone)
			last := f.endCard(round)
			behind := false
			for _, n := range last.Notes {
				behind = behind || n == NotePushBehind
			}
			if len(last.Proxies) != 1 || last.Git == nil || last.Git.Commits != 1 || !behind {
				t.Fatalf("done card %+v", last)
			}
		})
	}
}
