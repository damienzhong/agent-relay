package ops

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"time"
)

// While a task runs, the Mac does not go to sleep by itself: an idle
// sleep in the middle of a round would stop the AI and drop the chat's
// connection until it wakes. It holds /usr/bin/caffeinate -i -s (no idle
// sleep; no system sleep on mains power) tied to this process (-w), and
// lets it go once nothing runs. A closed lid on battery still sleeps:
// macOS decides that. Waiting for the owner's answer is not running.

// awakeEvery is how often the running tasks are counted.
var awakeEvery = 15 * time.Second

// caffeinate starts the assertion; nil when it cannot.
var caffeinate = func(pid int) (*exec.Cmd, error) {
	c := exec.Command("/usr/bin/caffeinate", "-i", "-s", "-w", strconv.Itoa(pid))
	return c, c.Start()
}

// KeepAwake holds the assertion while a task runs, until ctx ends.
func (o *Ops) KeepAwake(ctx context.Context) {
	var held *exec.Cmd
	release := func() {
		if held != nil {
			_ = held.Process.Kill()
			_, _ = held.Process.Wait()
			held = nil
			o.logf("ops: nothing runs; the Mac may sleep again")
		}
	}
	defer release()
	t := time.NewTicker(awakeEvery)
	defer t.Stop()
	for {
		running := o.running(ctx)
		switch {
		case running && held == nil:
			c, err := caffeinate(os.Getpid())
			if err != nil {
				o.logf("ops: keeping the Mac awake: %v", err)
				break
			}
			held = c
			o.logf("ops: a task runs; keeping the Mac awake")
		case !running:
			release()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// running reports whether a round runs now (not one waiting for the owner).
func (o *Ops) running(ctx context.Context) bool {
	if o.cfg.DB == nil {
		return false
	}
	var n int
	if err := o.cfg.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM round WHERE state IN ('accepted', 'running')`).Scan(&n); err != nil {
		return false
	}
	return n > 0
}
