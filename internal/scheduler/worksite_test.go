package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/executortest"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// confirmed is one ConfirmWorkSite answer.
type confirmed struct {
	ok  bool
	why string
}

// confirmAll asks about each summary from inside the run, as
// `agentrelay wt` does from the task's process, waiting wait for each.
func (f *fixture) confirmAll(out chan<- confirmed, wait time.Duration, summaries ...string) play {
	return func(l *live) executor.Result {
		for _, s := range summaries {
			ok, why := f.s.ConfirmWorkSite(l.ctx, 4242, s, wait)
			out <- confirmed{ok, why}
		}
		return executor.Result{Outcome: executor.Succeeded, Reply: "做完了"}
	}
}

// A work site write from a phone task: the approval card is the request,
// the AI's command waits; approving lets this one through without a round
// grant, so the next write asks again; a decline and no answer in time
// are a no. A process of no running task is refused.
func TestConfirmWorkSite(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.s.rootOf = func(pid int) (int, bool, error) { return executortest.FakePID, pid == 4242, nil }
	if ok, why := f.s.ConfirmWorkSite(f.ctx, 4242, "x", time.Second); ok || why == "" {
		t.Fatalf("no run: %v %q", ok, why)
	}
	out := make(chan confirmed, 3)
	sum := "工作站点写操作：调度中心（jobs）· 生产\nPOST https://jobs.example/trigger?id=3\n请求体：（没有）"
	f.exec[task.Kiro].then(f.confirmAll(out, time.Minute, sum, sum))
	f.send(f.text(chatA, "触发一下任务 3"))
	f.started(task.Kiro)
	round := f.lastRound(chatA)
	tk := f.taskOf(round)

	a := f.pendingApproval(tk.ID)
	if c := f.approvalCardOf(a.ID); c.Summary != sum || c.RuleID != task.RuleWorkSiteWrite {
		t.Fatalf("card %+v", c)
	}
	f.waitRound(round, "waiting_approval")
	f.approve(chatA, a, true)
	if c := <-out; !c.ok {
		t.Fatalf("approved: %+v", c)
	}
	if n := f.count(`SELECT COUNT(*) FROM round WHERE id=? AND grant_approval_id IS NOT NULL`, round); n != 0 {
		t.Fatal("approving a work site write became the round grant")
	}

	b := f.pendingApproval(tk.ID)
	if b.ID == a.ID {
		t.Fatal("the second write was not asked about")
	}
	f.approve(chatA, b, false)
	if c := <-out; c.ok || c.why != "主人不同意" {
		t.Fatalf("declined: %+v", c)
	}
	f.waitRound(round, "done")
}

// No answer within the wait is a no: the approval is declined as timed
// out and its card says so.
func TestConfirmWorkSiteTimeout(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.s.rootOf = func(pid int) (int, bool, error) { return executortest.FakePID, true, nil }
	out := make(chan confirmed, 1)
	f.exec[task.Codex].then(f.confirmAll(out, 300*time.Millisecond, "工作站点写操作：a（a）· 非生产\nDELETE https://a.example/x\n请求体：（没有）"))
	f.send(f.text(chatA, "删一下"))
	f.started(task.Codex)
	c := <-out
	if c.ok || c.why != "主人在 0 秒内没有回复，按不同意处理" {
		t.Fatalf("timeout: %+v", c)
	}
	tk := f.taskOf(f.lastRound(chatA))
	f.eventually("the approval declined as timed out", func() bool {
		return f.count(`SELECT COUNT(*) FROM approval WHERE task_id=? AND state='declined' AND source='timeout' AND reply_pending=0`, tk.ID) == 1
	})
	f.eventually("the card updated", func() bool {
		for _, ac := range f.rec.approvalCards() {
			if ac.State == task.Declined && ac.Source == task.SourceTimeout {
				return true
			}
		}
		return false
	})
}

// Going around 工作站点 is refused under 完全权限 too: the run's policy
// has the sites (Config.WorkSites), and approving can never let it
// through.
func TestWorkSitesUnderFullAccess(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.s.cfg.Options = func() Options { return Options{FullAccess: true} }
	f.s.cfg.WorkSites = func() *policy.WorkSites { return &policy.WorkSites{Hosts: []string{"logs.corp.example"}} }
	f.exec[task.Kiro].then(ask(command("curl -s https://logs.corp.example/api/x"), command("curl -s https://example.org/")))
	f.send(f.text(chatA, "查日志"))
	l := f.started(task.Kiro)
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	js := l.judgements()
	if len(js) != 2 || js[0].Verdict != executor.Decline || js[1].Verdict != executor.Accept {
		t.Fatalf("judgements %+v", js)
	}
}

// The outbound limit: a run with it on gets its proxy (the upstream is
// what it would have had, the hosts its git remotes') and it stops with
// the run; one that cannot start keeps the run from starting.
func TestEgressRun(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.git(f.repo, "remote", "add", "up", "https://Git.Corp.example/team/repo.git")
	var mu sync.Mutex
	var got []EgressRun
	stopped := 0
	fail := false
	f.s.cfg.Proxy = func(context.Context) netproxy.Settings { return netproxy.Settings{HTTPS: "127.0.0.1:7890"} }
	f.s.cfg.Egress = func(_ context.Context, r EgressRun) (netproxy.Settings, func(), bool, error) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r)
		if fail {
			return netproxy.Settings{}, nil, true, errors.New("no port")
		}
		return netproxy.Settings{HTTP: "127.0.0.1:1", HTTPS: "127.0.0.1:1"}, func() { mu.Lock(); stopped++; mu.Unlock() }, true, nil
	}
	f.send(f.text(chatA, "查一下"))
	l := f.started(task.Kiro)
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	f.eventually("the proxy stopped", func() bool { mu.Lock(); defer mu.Unlock(); return stopped == 1 })
	mu.Lock()
	bad := l.req.Env.Proxy.HTTPS != "127.0.0.1:1" || len(got) != 1 || got[0].Upstream.HTTPS != "127.0.0.1:7890" ||
		strings.Join(got[0].Hosts, " ") != "git.corp.example" || stopped != 1
	msg := fmt.Sprintf("proxy %+v, egress %+v, stopped %d", l.req.Env.Proxy, got, stopped)
	fail = true
	mu.Unlock()
	if bad {
		t.Fatal(msg)
	}
	f.send(f.text(chatA, "再查一下"))
	f.eventually("the run refused to start", func() bool {
		return f.count(`SELECT COUNT(*) FROM run WHERE state='failed'`) == 1
	})
	if n := len(f.exec[task.Kiro].requests()); n != 1 {
		t.Fatalf("the executor ran %d times", n)
	}
}
