package scheduler

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/task"
)

// aiCommit commits a file on the workspace's checked-out branch, as the AI
// does in the sandbox.
func aiCommit(name, content string, next play) play {
	return func(l *live) executor.Result {
		path := filepath.Join(l.req.Workspace, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			panic(err)
		}
		for _, args := range [][]string{{"add", name}, {"commit", "-q", "-m", "ai: " + name}} {
			cmd := exec.Command("git", append([]string{"-C", l.req.Workspace}, args...)...)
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

// TestProxyPushCurrentBranch: an approved "git push origin HEAD:other" is
// performed by PushProxy, outside the sandbox, as a push of the branch
// checked out in the workspace to the remote branch of the same name: the
// bare remote only gains feature, main and other are untouched. The AI's own push never runs
// (Kiro: the continuation is told the result; Codex: decline with it), and
// a push to the default branch is refused without an approval card.
func TestProxyPushCurrentBranch(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			f.git(f.repo, "checkout", "-q", "-b", "feature")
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
			if cards := f.rec.approvalCards(); len(cards) != 1 || card.Push == nil || card.Push.Branch != "feature" || card.Push.Remote != "origin" {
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
			if !strings.Contains(result, "已把 feature 推到 origin 的同名分支") || !strings.Contains(result, "不要自己再执行这一步") {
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
			if len(added) != 1 || added[0] != "refs/heads/feature" {
				t.Errorf("remote gained %v", added)
			}
			if got := f.str(`SELECT state || '/' || kind FROM proxy_action`); got != "succeeded/push" {
				t.Errorf("proxy_action %s", got)
			}
			if n := f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type='proxy_executed' AND decision='succeeded'`); n != 1 {
				t.Errorf("proxy_executed audits = %d", n)
			}
			last := f.endCard(round)
			if last.State != CardDone || len(last.Proxies) != 1 || last.Proxies[0].Branch != "feature" {
				t.Errorf("done card %+v\n%s", last, f.rec.dump())
			}
		})
	}
}

// TestNoPushFromTheDefaultBranch (design「数据模型」: 代推只推同意时检出的
// 分支, 默认分支和 detached HEAD 判为「不做」): with main checked out, a
// plain git push and git push origin HEAD:main are refused without an
// approval card; with a detached HEAD git push origin HEAD:other is too.
// The remote does not change and PushProxy never runs.
func TestNoPushFromTheDefaultBranch(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			before := remoteRefs(f)
			f.exec[ex].then(ask(command("git push"), command("git push origin HEAD:main")))
			f.send(f.text(chatA, "push from main"))
			run := f.started(ex)
			round := f.lastRound(chatA)
			f.waitRound(round, task.RoundDone)
			js := run.judgements()
			if len(js) != 2 || js[0].Verdict != executor.Decline || js[1].Verdict != executor.Decline || js[0].Paused || js[1].Paused {
				t.Fatalf("judgements on main %+v", js)
			}
			if !strings.Contains(js[0].Message, "推送或改写默认分支") {
				t.Errorf("the AI was told %q", js[0].Message)
			}
			f.git(f.repo, "checkout", "-q", "--detach")
			f.exec[ex].then(ask(command("git push origin HEAD:other")))
			f.send(f.text(chatA, "/new push detached"))
			run = f.started(ex)
			f.waitRound(f.lastRound(chatA), task.RoundDone)
			if js := run.judgements(); len(js) != 1 || js[0].Verdict != executor.Decline || js[0].Paused {
				t.Fatalf("judgements detached %+v", js)
			}
			if cards := f.rec.approvalCards(); len(cards) != 0 {
				t.Errorf("approval cards %+v", cards)
			}
			if n := f.count(`SELECT COUNT(*) FROM proxy_action`); n != 0 {
				t.Errorf("%d proxy actions", n)
			}
			if after := remoteRefs(f); fmt.Sprint(after) != fmt.Sprint(before) {
				t.Errorf("remote refs %v, want %v", after, before)
			}
		})
	}
}
