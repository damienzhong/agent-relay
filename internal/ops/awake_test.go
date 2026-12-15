package ops

import (
	"context"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// The Mac is kept awake while a round runs, not while one only waits for
// the owner or nothing runs.
func TestKeepAwakeWhileATaskRuns(t *testing.T) {
	f := newFixture(t)
	o := f.ops(0)
	var mu sync.Mutex
	held := 0
	starts := 0
	awakeEvery = 50 * time.Millisecond
	caffeinate = func(int) (*exec.Cmd, error) {
		c := exec.Command("/bin/sleep", "60")
		mu.Lock()
		held++
		starts++
		mu.Unlock()
		return c, c.Start()
	}
	t.Cleanup(func() { awakeEvery = 15 * time.Second })
	alive := func() bool { mu.Lock(); defer mu.Unlock(); return held > 0 }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { o.KeepAwake(ctx); close(done) }()
	f.sql(`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source, last_activity_at, created_at)
		VALUES (1, 1, 'lark', 1, 1, 'kiro', 1, 1, 'message', 0, 0)`)
	f.sql(`INSERT INTO round (id, task_id, kind, state, created_at) VALUES (1, 1, 'initial', 'waiting_approval', 0)`)
	time.Sleep(200 * time.Millisecond)
	if alive() {
		t.Fatal("kept awake while only waiting for the owner")
	}
	f.sql(`UPDATE round SET state='running' WHERE id=1`)
	deadline := time.Now().Add(2 * time.Second)
	for !alive() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !alive() {
		t.Fatal("not kept awake while a round runs")
	}
	f.sql(`UPDATE round SET state='done' WHERE id=1`)
	time.Sleep(300 * time.Millisecond)
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if starts != 1 {
		t.Fatalf("started %d times", starts)
	}
}
