// Package proc runs executor processes in their own process group and makes
// sure that, when a run ends, the process, its group and every descendant
// that left the group are gone.
//
// Coding assistant CLIs put tool commands in their own process groups, so
// signalling the executor's group alone leaves them running. A Tracker
// records every descendant and group member while the run is alive; after
// the executor exits, Reap kills the recorded ones that are still the same
// process (same PID and start time). Until then Managed counts the tree as
// managed, so the local sockets can refuse peers from it.
package proc

import (
	"errors"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Grace is how long Stop waits after SIGTERM before SIGKILL.
const Grace = 5 * time.Second

const scanInterval = 300 * time.Millisecond

// Group is a started process that leads its own process group.
type Group struct {
	cmd       *exec.Cmd
	tracker   *Tracker
	startedAt time.Time
	exited    chan struct{}
	waitErr   error

	once sync.Once
	exit Exit
}

// Exit is how a group ended.
type Exit struct {
	Err error // from exec.Cmd.Wait
	// Survivors are recorded processes that could not be confirmed gone.
	// A run with survivors must be treated as interrupted, never re-run.
	Survivors []int
}

// Clean reports whether every recorded process is confirmed gone.
func (e Exit) Clean() bool { return len(e.Survivors) == 0 }

// Start starts cmd as the leader of a new process group and begins tracking
// its descendants. Give cmd an *os.File (for example from os.Pipe) for
// stdout rather than cmd.StdoutPipe: the group waits for the process in the
// background, and Wait would close a StdoutPipe before it is fully read.
func Start(cmd *exec.Cmd) (*Group, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := cmd.Process.Pid
	g := &Group{cmd: cmd, exited: make(chan struct{})}
	start, err := lstart(pid)
	if t, perr := parseStart(start); err == nil && perr == nil {
		g.startedAt = t
	} else {
		start = ""
		g.startedAt = time.Now() // already exited; identity no longer matters
	}
	g.tracker = track(pid, start)
	go func() {
		g.waitErr = cmd.Wait()
		close(g.exited)
	}()
	return g, nil
}

// Pid is the leader's PID, which is also the process group ID.
func (g *Group) Pid() int { return g.cmd.Process.Pid }

// StartedAt is the leader's start time as reported by ps. Together with
// the PID it identifies the process across a restart of AgentRelay.
func (g *Group) StartedAt() time.Time { return g.startedAt }

// Recorded reports whether the group's tracker has recorded pid as a
// descendant or a member of the group.
func (g *Group) Recorded(pid int) bool {
	g.tracker.mu.Lock()
	defer g.tracker.mu.Unlock()
	_, ok := g.tracker.seen[pid]
	return ok
}

// Exited is closed when the leader has exited.
func (g *Group) Exited() <-chan struct{} { return g.exited }

// Wait waits for the leader to exit on its own, then kills every recorded
// descendant still alive.
func (g *Group) Wait() Exit {
	<-g.exited
	return g.finish()
}

// Stop ends the group: SIGTERM to the process group, wait up to grace for
// the leader, SIGKILL to the group if it is still there, then kill every
// recorded descendant that left the group. It returns once all of them are
// confirmed gone, or reports the survivors. Close the process's stdin
// before calling Stop when the protocol uses it.
func (g *Group) Stop(grace time.Duration) Exit {
	select {
	case <-g.exited:
	default:
		pid := g.Pid()
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		select {
		case <-g.exited:
		case <-time.After(grace):
			// The leader is alive, so the group ID is still ours.
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			<-g.exited
		}
	}
	return g.finish()
}

func (g *Group) finish() Exit {
	g.once.Do(func() {
		g.tracker.Stop()
		g.exit = Exit{Err: g.waitErr, Survivors: g.tracker.Reap()}
	})
	return g.exit
}

// Tracker records every descendant of root, and every member of root's
// process group, while it runs. root itself is not recorded.
type Tracker struct {
	root int
	mu   sync.Mutex
	// rootStart is root's start time as ps reports it, "" until known.
	rootStart string
	seen      map[int]string // pid -> start time
	done      chan struct{}
	wg        sync.WaitGroup
	once      sync.Once
}

// Track starts recording the descendants of root. Until Reap confirms every
// recorded process gone, Managed counts root's tree as managed.
func Track(root int) *Tracker {
	return track(root, "")
}

func track(root int, rootStart string) *Tracker {
	t := &Tracker{root: root, rootStart: rootStart, seen: map[int]string{}, done: make(chan struct{})}
	register(t)
	t.wg.Add(1)
	go t.run()
	return t
}

func (t *Tracker) run() {
	defer t.wg.Done()
	tick := time.NewTicker(scanInterval)
	defer tick.Stop()
	for {
		t.scan()
		select {
		case <-t.done:
			return
		case <-tick.C:
		}
	}
}

// Stop ends periodic scanning after one last scan.
func (t *Tracker) Stop() {
	t.once.Do(func() {
		close(t.done)
		t.wg.Wait()
		t.scan()
	})
}

func (t *Tracker) scan() {
	tab, err := table()
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if p, ok := tab[t.root]; ok && t.rootStart == "" {
		t.rootStart = p.start
	}
	for changed := true; changed; {
		changed = false
		for pid, p := range tab {
			if pid == t.root {
				continue
			}
			if _, ok := t.seen[pid]; ok {
				continue
			}
			_, parentSeen := t.seen[p.ppid]
			if p.ppid == t.root || parentSeen || p.pgid == t.root {
				t.seen[pid] = p.start
				changed = true
			}
		}
	}
}

// Reap SIGKILLs every recorded process that is still the same process and
// returns the PIDs it could not confirm gone. Zombies count as gone. Once
// none is left, the tree no longer counts as managed.
func (t *Tracker) Reap() []int {
	survivors := t.reap()
	if len(survivors) == 0 {
		unregister(t)
	}
	return survivors
}

func (t *Tracker) reap() []int {
	t.mu.Lock()
	defer t.mu.Unlock()
	var alive []int
	for round := 0; round < 5; round++ {
		if round > 0 {
			time.Sleep(200 * time.Millisecond)
		}
		tab, err := table()
		alive = alive[:0]
		for pid, start := range t.seen {
			if err != nil {
				alive = append(alive, pid) // cannot confirm
				continue
			}
			if p, ok := tab[pid]; ok && p.start == start && !p.zombie {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				alive = append(alive, pid)
			}
		}
		if len(alive) == 0 {
			return nil
		}
	}
	sort.Ints(alive)
	return alive
}

// StartTime returns the start time ps reports for pid.
func StartTime(pid int) (time.Time, error) {
	s, err := lstart(pid)
	if err != nil {
		return time.Time{}, err
	}
	return parseStart(s)
}

// lstart returns pid's start time as ps prints it, with spaces normalized
// as in table, so the two can be compared.
func lstart(pid int) (string, error) {
	out, err := ps("-o", "lstart=", "-p", strconv.Itoa(pid))
	if err != nil {
		return "", err
	}
	return strings.Join(strings.Fields(string(out)), " "), nil
}

func parseStart(s string) (time.Time, error) {
	return time.ParseInLocation("Mon Jan _2 15:04:05 2006", strings.Join(strings.Fields(s), " "), time.Local)
}

type procInfo struct {
	ppid, pgid int
	zombie     bool
	start      string
}

func table() (map[int]procInfo, error) {
	out, err := ps("-axo", "pid=,ppid=,pgid=,stat=,lstart=")
	if err != nil {
		return nil, err
	}
	res := map[int]procInfo{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		pgid, err3 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		res[pid] = procInfo{ppid: ppid, pgid: pgid, zombie: strings.HasPrefix(f[3], "Z"), start: strings.Join(f[4:], " ")}
	}
	if len(res) == 0 {
		return nil, errors.New("proc: empty process table")
	}
	return res, nil
}

func ps(args ...string) ([]byte, error) {
	cmd := exec.Command("/bin/ps", args...)
	cmd.Env = []string{"LC_ALL=C"}
	return cmd.Output()
}
