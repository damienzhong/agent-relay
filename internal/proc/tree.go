package proc

import (
	"fmt"
	"sync"
	"time"
)

// live holds every Tracker whose recorded processes are not yet confirmed
// gone: from Track until a Reap that leaves no survivors.
var live struct {
	sync.Mutex
	trackers map[*Tracker]struct{}
}

func register(t *Tracker) {
	live.Lock()
	defer live.Unlock()
	if live.trackers == nil {
		live.trackers = map[*Tracker]struct{}{}
	}
	live.trackers[t] = struct{}{}
}

func unregister(t *Tracker) {
	live.Lock()
	defer live.Unlock()
	delete(live.trackers, t)
}

// treeSnap is a copy of one Tracker's state, taken without holding the
// registry lock and the tracker lock together.
type treeSnap struct {
	root      int
	rootStart string
	seen      map[int]string
}

func liveTrees() []treeSnap {
	live.Lock()
	ts := make([]*Tracker, 0, len(live.trackers))
	for t := range live.trackers {
		ts = append(ts, t)
	}
	live.Unlock()
	snaps := make([]treeSnap, 0, len(ts))
	for _, t := range ts {
		t.mu.Lock()
		s := treeSnap{root: t.root, rootStart: t.rootStart, seen: make(map[int]string, len(t.seen))}
		for pid, start := range t.seen {
			s.seen[pid] = start
		}
		t.mu.Unlock()
		snaps = append(snaps, s)
	}
	return snaps
}

// Managed reports whether pid belongs to a process tree started with Start
// (or watched with Track) that is not yet confirmed gone: the executor
// process itself, a member of its process group, a recorded descendant that
// is still the same process (including ones that left the group and were
// adopted by launchd), or a descendant of any of these. control.sock uses
// it to refuse peers (LOCAL_PEERPID) from executor process trees.
//
// A descendant that left the group and lost its parent between two scans
// of the tracker is never recorded, so it does not count (see Tracker).
func Managed(pid int) (bool, error) {
	trees := liveTrees()
	if len(trees) == 0 {
		return false, nil
	}
	tab, err := table()
	if err != nil {
		return false, err
	}
	return managedIn(tab, trees, pid), nil
}

func managedIn(tab map[int]procInfo, trees []treeSnap, pid int) bool {
	_, ok := rootIn(tab, trees, pid)
	return ok
}

// RootOf returns the root of the managed process tree pid belongs to (the
// PID given to Start or Track, as Managed decides it); ok is false when
// pid is in none.
func RootOf(pid int) (root int, ok bool, err error) {
	trees := liveTrees()
	if len(trees) == 0 {
		return 0, false, nil
	}
	tab, err := table()
	if err != nil {
		return 0, false, err
	}
	root, ok = rootIn(tab, trees, pid)
	return root, ok, nil
}

func rootIn(tab map[int]procInfo, trees []treeSnap, pid int) (int, bool) {
	for p, hops := pid, 0; hops <= len(tab); hops++ {
		info, ok := tab[p]
		if !ok {
			return 0, false
		}
		for _, t := range trees {
			if t.owns(tab, p, info) {
				return t.root, true
			}
		}
		if info.ppid <= 0 || info.ppid == p {
			return 0, false
		}
		p = info.ppid
	}
	return 0, false
}

// owns reports whether the process pid (described by info) is t's root,
// a member of t's process group while the root lives, or recorded by t.
// Start times guard against reused PIDs.
func (t treeSnap) owns(tab map[int]procInfo, pid int, info procInfo) bool {
	if start, ok := t.seen[pid]; ok && start == info.start {
		return true
	}
	if t.rootStart == "" {
		return false
	}
	if pid == t.root && info.start == t.rootStart {
		return true
	}
	root, ok := tab[t.root]
	return ok && info.pgid == t.root && root.start == t.rootStart
}

// Process is one entry of the process table.
type Process struct {
	PID, PPID, PGID int
	// Start is the start time ps reports. With the PID it identifies the
	// process across PID reuse, as Group.StartedAt does.
	Start time.Time
}

// ParentChain returns pid's process followed by its parent, grandparent and
// so on up to launchd, all from one snapshot of the process table. The
// parent links are kept by the kernel, so a process cannot fake them.
func ParentChain(pid int) ([]Process, error) {
	tab, err := table()
	if err != nil {
		return nil, err
	}
	var chain []Process
	for p := pid; len(chain) <= len(tab); {
		info, ok := tab[p]
		if !ok {
			break
		}
		start, err := parseStart(info.start)
		if err != nil {
			return nil, fmt.Errorf("proc: start time of %d: %w", p, err)
		}
		chain = append(chain, Process{PID: p, PPID: info.ppid, PGID: info.pgid, Start: start})
		if info.ppid <= 0 || info.ppid == p {
			break
		}
		p = info.ppid
	}
	if len(chain) == 0 {
		return nil, fmt.Errorf("proc: no process %d", pid)
	}
	return chain, nil
}
