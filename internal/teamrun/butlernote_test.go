package teamrun

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/team"
)

// clock is the fixture's clock (newFxAt).
var clock = time.Date(2026, 12, 21, 9, 0, 0, 0, time.Local)

func (f *fx) coordinate(after time.Duration, quiet bool) []team.BNote {
	f.t.Helper()
	ns, err := team.Coordinate(f.ctx, f.db, func(context.Context, int64) (team.Env, error) { return f.env, nil }, clock.Add(after), team.Scope{}, quiet)
	if err != nil {
		f.t.Fatal(err)
	}
	return ns
}

func noteKinds(ns []team.BNote) string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Kind+":"+strings.SplitN(n.Key, "-", 2)[0])
	}
	return strings.Join(out, ",")
}

// 会话被占着：过 3 分钟管家重派，最多两次；第三次问你，「再试一次」照办。
func TestButlerRedispatchesBusySession(t *testing.T) {
	f := newFx(t, team.Member{})
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		return executor.Result{Outcome: executor.Failed, ErrorCode: kiro.ErrSessionInIDE}, nil
	}
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	// It is 自动开始 before the runner takes it too: wait for the dispatch.
	deadline := time.Now().Add(5 * time.Second)
	for f.kiro.calls() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	w := f.wait(id, "ready")
	for !w.Hold && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		w = f.wait(id, "ready")
	}
	if !w.Hold {
		t.Fatalf("not held: %q", w.Reason)
	}
	if ns := f.coordinate(time.Minute, false); len(ns) != 0 {
		t.Fatalf("too early: %s", noteKinds(ns))
	}
	for i := 1; i <= team.BusyRetries; i++ {
		ns := f.coordinate(4*time.Minute, true)
		if noteKinds(ns) != "done:busy" || !strings.Contains(ns[0].Text, "重派了一次") || !ns[0].Night || ns[0].Task != id {
			t.Fatalf("round %d: %+v", i, ns)
		}
		f.r.Wake()
		deadline = time.Now().Add(5 * time.Second)
		for f.kiro.calls() < 1+i && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		f.wait(id, "ready")
	}
	if f.kiro.calls() != 1+team.BusyRetries {
		t.Fatalf("calls %d", f.kiro.calls())
	}
	ns := f.coordinate(4*time.Minute, false)
	if noteKinds(ns) != "ask:busyask" || len(ns[0].Options) != 2 {
		t.Fatalf("ask %+v", ns)
	}
	if again := f.coordinate(5*time.Minute, false); len(again) != 0 {
		t.Fatalf("asked twice: %s", noteKinds(again))
	}
	f.kiro.do = f.reviewer("sess_aaaaaaaa-0000-4000-8000-0000000000b1", 0)
	n, text, err := team.ChooseNote(f.ctx, f.db, f.env, ns[0].ID, 0, rid(), clock)
	if err != nil || n.State != "closed" || n.Choice != 0 || !strings.Contains(text, "再试一次") {
		t.Fatalf("%+v %q %v", n, text, err)
	}
	f.r.Wake()
	f.wait(id, "pending")
	if _, text, _ := team.ChooseNote(f.ctx, f.db, f.env, ns[0].ID, 1, rid(), clock); !strings.Contains(text, "已经定了") {
		t.Fatalf("chose twice: %q", text)
	}
}

// 结果不明：过 10 分钟，任务目录里有报告就读，没有就换一次尝试；同一步又不明了就问你。
func TestButlerTakesUnclearOutcome(t *testing.T) {
	f := newFx(t, team.Member{})
	lost := func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		return executor.Result{Outcome: executor.Interrupted}, nil
	}
	f.kiro.do = lost
	f.r.Start(f.ctx)
	// The report was written after all: read.
	id := f.create(1)
	f.r.Wake()
	w := f.wait(id, "unclear")
	if ns := f.coordinate(5*time.Minute, false); len(ns) != 0 {
		t.Fatalf("too early: %s", noteKinds(ns))
	}
	os.WriteFile(w.Report, []byte(header(w, "通过")), 0o600)
	ns := f.coordinate(11*time.Minute, false)
	if noteKinds(ns) != "done:unclear" || !strings.Contains(ns[0].Text, "读到了它写好的报告") {
		t.Fatalf("%+v", ns)
	}
	if w = f.get(id); w.State != "pending" {
		t.Fatalf("state %s", w.State)
	}
	// No report: a new attempt; unclear again on the same step: asked.
	id2 := f.create(2)
	f.r.Wake()
	w2 := f.wait(id2, "unclear")
	ns = f.coordinate(11*time.Minute, false)
	if noteKinds(ns) != "done:unclear" || !strings.Contains(ns[0].Text, "换了一次尝试") {
		t.Fatalf("%+v", ns)
	}
	f.r.Wake()
	w3 := f.wait(id2, "unclear")
	if w3.Step.Attempt.ID == w2.Step.Attempt.ID || f.kiro.calls() != 3 {
		t.Fatalf("attempt %d calls %d", w3.Step.Attempt.ID, f.kiro.calls())
	}
	ns = f.coordinate(11*time.Minute, false)
	if noteKinds(ns) != "ask:unclearask" {
		t.Fatalf("%+v", ns)
	}
	f.kiro.do = f.reviewer("sess_aaaaaaaa-0000-4000-8000-0000000000c1", 0)
	if _, text, err := team.ChooseNote(f.ctx, f.db, f.env, ns[0].ID, 0, rid(), clock); err != nil || !strings.Contains(text, "换了一次尝试") {
		t.Fatal(text, err)
	}
	f.r.Wake()
	f.wait(id2, "pending")
}

// 卡住超过平时两倍：看一眼，记一次；两件活等同一位成员：问你排先后，「T-x 先做」让它插队。
func TestButlerStuckAndPair(t *testing.T) {
	f := newFx(t, team.Member{})
	f.kiro.do = f.reviewer("sess_aaaaaaaa-0000-4000-8000-0000000000d1", 0)
	f.r.Start(f.ctx)
	for i := 1; i <= 3; i++ {
		id := f.create(i)
		f.r.Wake()
		f.wait(id, "pending")
	}
	// Each took 10 minutes.
	f.exec("UPDATE team_run SET started_at=?, ended_at=?", clock.Add(-time.Hour).UnixMilli(), clock.Add(-50*time.Minute).UnixMilli())
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		select {
		case <-release:
		case <-ctx.Done():
		}
		return executor.Result{Outcome: executor.Interrupted}, nil
	}
	busy := f.create(4)
	f.r.Wake()
	deadline := time.Now().Add(5 * time.Second)
	for f.get(busy).State != "running" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	f.exec("UPDATE team_run SET started_at=?, last_step='读取 ledger.go' WHERE task_id=?", clock.UnixMilli(), busy)
	if ns := f.coordinate(15*time.Minute, false); len(ns) != 0 {
		t.Fatalf("not stuck yet: %s", noteKinds(ns))
	}
	a, b := f.create(5), f.create(6)
	f.r.Wake()
	time.Sleep(100 * time.Millisecond)
	ns := f.coordinate(25*time.Minute, false)
	if noteKinds(ns) != "done:stuck,ask:pair" {
		t.Fatalf("%+v", ns)
	}
	if !strings.Contains(ns[0].Text, "做了 25 分钟，平时 10 分钟左右") || !strings.Contains(ns[0].Text, "读取 ledger.go") {
		t.Fatalf("stuck %q", ns[0].Text)
	}
	if ns[1].Task != a || !strings.Contains(ns[1].Text, team.Code(a)+" 和 "+team.Code(b)) || ns[1].Options[1] != team.Code(b)+" 先做" {
		t.Fatalf("pair %+v", ns[1])
	}
	if again := f.coordinate(30*time.Minute, false); len(again) != 0 {
		t.Fatalf("again: %s", noteKinds(again))
	}
	if _, text, err := team.ChooseNote(f.ctx, f.db, f.env, ns[1].ID, 1, rid(), clock); err != nil || !strings.Contains(text, team.Code(b)+" 排到前面") {
		t.Fatal(text, err)
	}
	ids, _ := team.Ready(f.ctx, f.db)
	if len(ids) < 2 || ids[0] != b {
		t.Fatalf("order %v", ids)
	}
	once.Do(func() { close(release) })
}

// 报告格式不对：派活这一轮里让成员改了重交，管家记下一条。
func TestButlerNotesReportFix(t *testing.T) {
	f := newFx(t, team.Member{})
	var mu sync.Mutex
	var posted []team.BNote
	f.r.cfg.ButlerNote = func(_ context.Context, n team.BNote) { mu.Lock(); posted = append(posted, n); mu.Unlock() }
	f.kiro.do = turns(
		f.writer(func(w *team.Work) string { return header(w, "通过（有两条不阻塞的遗留项）") }, 1),
		f.writer(func(w *team.Work) string { return header(w, "通过") }, 0.25),
	)
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	f.wait(id, "pending")
	ns, err := team.Notes(f.ctx, f.db, f.team.ID, clock.Add(-time.Hour))
	if err != nil || len(ns) != 1 || ns[0].Kind != "done" || !strings.Contains(ns[0].Text, "报告格式不对") {
		t.Fatalf("%+v %v", ns, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(posted) != 1 || posted[0].ID != ns[0].ID {
		t.Fatalf("posted %+v", posted)
	}
}
