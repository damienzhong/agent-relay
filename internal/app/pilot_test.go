package app

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/store"
	"agentrelay/internal/team"
)

// 试用进程写进发件箱的，正在用的这一代各发一次；试用进程只认这次在跑的、同一版本
// 的试用。
func TestPilotOutboxAndTrial(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "agentrelay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	l := log.New(io.Discard, "", 0)
	post := outbox(db, l)
	post(ctx, "notice", "派发：T-9")
	post(ctx, "progress", "T-9 做完了")
	post(ctx, "result", team.Card{Task: 9, Title: "成品第 1 版", Kind: "product"})
	post(ctx, "retro", team.Retro{ID: 3, Title: "复盘"})
	post(ctx, "check", team.CheckCard{ID: 4, Title: "每日检查"})
	db.Exec("INSERT INTO pilot_outbox(kind,body,at) VALUES('nonesuch','{}',0)")
	var got []string
	p := TeamPosts{
		Notice:   func(_ context.Context, s string) { got = append(got, "notice:"+s) },
		Progress: func(_ context.Context, s string) { got = append(got, "progress:"+s) },
		Result:   func(_ context.Context, c team.Card) { got = append(got, "result:"+c.Title+":"+c.Kind) },
		Check:    func(_ context.Context, c team.CheckCard) { got = append(got, "check:"+c.Title) },
		Retro:    func(_ context.Context, r team.Retro) { got = append(got, "retro:"+r.Title) },
	}
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, f) }
	DrainPilot(ctx, db, p, logf)
	DrainPilot(ctx, db, p, logf)
	want := "notice:派发：T-9|progress:T-9 做完了|result:成品第 1 版:product|retro:复盘|check:每日检查"
	if strings.Join(got, "|") != want || len(logs) != 1 {
		t.Fatalf("%v logs %v", got, logs)
	}

	if _, err := pilotTeam(ctx, db, 1, "bbbbbbb"); err == nil {
		t.Fatal("no trial")
	}
	db.Exec("INSERT INTO evo_pilot(id,candidate_id,team_id,from_ver,version,state,started_at,ends_at) VALUES(1,1,2,'aaaaaaa','bbbbbbb','running',0,?)", time.Now().UnixMilli())
	if id, err := pilotTeam(ctx, db, 1, "bbbbbbb"); err != nil || id != 2 {
		t.Fatalf("%d %v", id, err)
	}
	if _, err := pilotTeam(ctx, db, 1, "ccccccc"); err == nil {
		t.Fatal("another version")
	}
	db.Exec("UPDATE evo_pilot SET state='stopped'")
	if _, err := pilotTeam(ctx, db, 1, "bbbbbbb"); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("stopped: %v", err)
	}
	// RunPilot does not start for a trial that is over.
	if err := RunPilot(ctx, PilotOptions{DataDir: dir, Version: "bbbbbbb", Pilot: 1}); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("run: %v", err)
	}
}

// 试用进程真的起来：只看自己的团队；这次试用停了就自己退出。
func TestRunPilotExitsWhenTheTrialEnds(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "arp")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	db, err := store.Open(filepath.Join(dir, "agentrelay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Exec("INSERT INTO evo_pilot(id,candidate_id,team_id,from_ver,version,state,started_at,ends_at) VALUES(1,1,2,'aaaaaaa','dev','running',0,0)")
	home := filepath.Join(dir, "home")
	os.MkdirAll(home, 0o700)
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	go func() {
		done <- RunPilot(ctx, PilotOptions{DataDir: dir, Version: "dev", Pilot: 1, Assembly: Assembly{Home: home, User: "tester", Executors: []executor.Executor{}}})
	}()
	time.Sleep(2 * time.Second)
	if _, err := acquire(PilotLockPath(dir)); err == nil {
		t.Fatal("the trial process does not hold its lock")
	}
	db.Exec("UPDATE evo_pilot SET state='stopped'")
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(PilotPoll + 10*time.Second):
		t.Fatal("still running after the trial ended")
	}
}
