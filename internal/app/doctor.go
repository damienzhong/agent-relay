package app

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"agentrelay/internal/control"
	"agentrelay/internal/doctor"
	"agentrelay/internal/launchd"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/setup"
)

// healthTTL is how long the overview's model service and power check is
// reused (design: the power cached 1 minute).
const healthTTL = time.Minute

// checkup runs the health check inside the background for the console
// (setup.ConsoleDoctor): the same checks as `agentrelay doctor`, with the
// background's own lines.
type checkup struct {
	sys  *System
	home string

	mu      sync.Mutex
	health  []doctor.Finding
	at      time.Time
	running bool
}

func (c *checkup) status(ctx context.Context) *control.Status {
	p := c.sys.components()
	st := &control.Status{PID: os.Getpid(), State: control.StateRunning}
	if lines, err := p.Channels.Lines(ctx); err == nil {
		st.Lines = lines
	}
	sp := schedulerPart{c.sys}
	st.DevChat, st.Intake = sp.DevChat(), sp.Intake(ctx)
	return st
}

func (c *checkup) config(st *control.Status) doctor.Config {
	dir := c.sys.deps.DataDir
	return doctor.Config{DataDir: dir, Home: c.home, DBPath: DatabasePath(dir), Status: st,
		Executable: c.sys.deps.Executable, Bundle: AppBundle,
		Launchctl: launchd.Exec, UID: os.Getuid(), AgentPlist: launchd.PlistPath(c.home),
		Files: func() []string { return CheckFiles(dir) }, Sockets: []string{ControlSocket(dir), GuardSocket(dir)},
		Proxy: func(ctx context.Context) netproxy.Settings {
			var st setup.Settings
			if c.sys.Setup != nil {
				st = c.sys.Setup.Settings()
			}
			return setup.ProxyFor(ctx, st, netproxy.System)
		}}
}

// Doctor is 「一键体检」.
func (c *checkup) Doctor(ctx context.Context) []doctor.Finding {
	st := c.status(ctx)
	fs := []doctor.Finding{{Level: doctor.OK, Name: "后台", Text: fmt.Sprintf("正在运行（pid %d）", st.PID)}}
	return append(fs, doctor.Run(ctx, c.config(st))...)
}

// Health is the overview's model services and power. It never waits for
// the network: a stale result starts a check in the background and the
// last one is returned (nil before the first ended).
func (c *checkup) Health(context.Context) []doctor.Finding {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running && (c.health == nil || time.Since(c.at) >= healthTTL) {
		c.running = true
		go c.refresh()
	}
	return c.health
}

// RecheckHealth is the overview's 「再查一次」: a check now, waited for
// (one already running is waited for instead of starting another).
func (c *checkup) RecheckHealth(ctx context.Context) {
	c.mu.Lock()
	start := !c.running
	c.running = true
	c.mu.Unlock()
	if start {
		c.refresh()
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
		c.mu.Lock()
		running := c.running
		c.mu.Unlock()
		if !running {
			return
		}
	}
}

func (c *checkup) refresh() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := c.status(ctx)
	var execs []string
	for _, l := range st.Lines {
		execs = append(execs, l.Executor)
	}
	fs := doctor.Health(ctx, c.config(st), execs)
	for _, f := range fs {
		if f.Level == doctor.Fail && c.sys.logf != nil {
			c.sys.logf("health: %s: %s", f.Name, f.Text)
		}
	}
	c.mu.Lock()
	c.health, c.at, c.running = fs, time.Now(), false
	c.mu.Unlock()
}
