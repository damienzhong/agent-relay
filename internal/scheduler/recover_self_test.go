package scheduler

import (
	"os"
	"testing"
	"time"

	"agentrelay/internal/proc"
)

// A custom model's run records AgentRelay's own process (it has none of
// its own). Reaping that run must never stop AgentRelay, even when the
// start time matches.
func TestReapLeftoverSparesItself(t *testing.T) {
	pid := os.Getpid()
	started, err := proc.StartTime(pid)
	if err != nil {
		t.Skipf("no start time of this process: %v", err)
	}
	if err := reapLeftover(pid, started); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if now, err := proc.StartTime(pid); err != nil || !now.Equal(started) {
		t.Fatalf("this process changed after the reap: %v %v", now, err)
	}
}
