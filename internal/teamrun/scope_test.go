package teamrun

import (
	"context"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/team"
)

// 先给一个团队试用一天：正在用的这一代不派试用团队的活，重启时也不动试用进程手上
// 那一步；试用停了接回来，手上那一步记成待核对、不重派，之后的活照常派。
func TestScopeLeavesTheTrialTeam(t *testing.T) {
	f := newFx(t, team.Member{})
	var except int64 = f.team.ID
	f.r.cfg.Scope = func() team.Scope { return team.Scope{Except: except} }
	f.kiro.do = f.reviewer("sess_eeeeeeee-0000-4000-8000-000000000005", 0)
	// The trial process has a dispatch sent.
	b := f.create(1)
	job, problem, err := team.Prepare(f.ctx, f.db, f.env, b, 0)
	if err != nil || problem != "" {
		t.Fatal(err, problem)
	}
	run, busy, err := team.Claim(f.ctx, f.db, f.env, job, team.Plan{Tool: "kiro", WriteDir: f.project})
	if err != nil || busy != "" {
		t.Fatal(err, busy)
	}
	team.Sent(f.ctx, f.db, run, 4242, time.Now())
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if w := f.get(b); w.State != "running" {
		t.Fatalf("the trial's dispatch recovered here: %s %q", w.State, w.Reason)
	}
	a := f.create(2)
	f.r.Wake()
	time.Sleep(300 * time.Millisecond)
	if f.kiro.calls() != 0 || f.get(a).State != "ready" {
		t.Fatalf("dispatched a task of the team on trial: %d %s", f.kiro.calls(), f.get(a).State)
	}
	// The trial stopped: the team comes back.
	except = 0
	f.r.Adopt(context.Background(), f.team.ID)
	if w := f.get(b); w.State != "unclear" || !strings.Contains(w.Reason, "结果不明") {
		t.Fatalf("adopted dispatch %s %q", w.State, w.Reason)
	}
	f.wait(a, "pending")
	if f.kiro.calls() != 1 {
		t.Fatalf("calls %d", f.kiro.calls())
	}
}

// 试用进程只看自己的团队，用另一段端口。
func TestPilotRunner(t *testing.T) {
	f := newFx(t, team.Member{})
	r := New(Config{DB: f.db, Pilot: true, Scope: func() team.Scope { return team.Scope{Only: f.team.ID + 1} }})
	defer r.Close()
	if r.res.base != PortBase+MaxBands*PortsPerRun {
		t.Fatalf("ports from %d", r.res.base)
	}
	id := f.create(1)
	ids, err := team.InScope(f.ctx, f.db, r.scope(), []int64{id})
	if err != nil || len(ids) != 0 {
		t.Fatalf("another team's task in scope %v %v", ids, err)
	}
	if ids, _ := team.InScope(f.ctx, f.db, team.Scope{Only: f.team.ID}, []int64{id}); len(ids) != 1 {
		t.Fatalf("own task out of scope %v", ids)
	}
}
