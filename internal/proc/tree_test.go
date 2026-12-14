package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// testMarker returns an argv[0] prefix unique to this test in this test
// process (other checkouts may run the same tests at the same time) and
// kills every process carrying it when the test ends.
func testMarker(t *testing.T) string {
	t.Helper()
	marker := "agentrelay-proc-" + strconv.Itoa(os.Getpid()) + "-" + strings.ReplaceAll(t.Name(), "/", "-")
	t.Cleanup(func() { exec.Command("/usr/bin/pkill", "-9", "-f", marker).Run() })
	return marker
}

// pidOf waits for the process whose argv[0] is name and returns its PID.
// The pattern is anchored, so the shell scripts that mention name do not
// match.
func pidOf(t *testing.T, name string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, _ := exec.Command("/usr/bin/pgrep", "-f", "^"+name+"( |$)").Output()
		if f := strings.Fields(string(out)); len(f) == 1 {
			pid, err := strconv.Atoi(f[0])
			if err == nil {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no single process named %s: %q", name, out)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (t *Tracker) recorded(pid int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.seen[pid]
	return ok
}

// A grandchild that left the executor's process group and was adopted by
// launchd is still part of the managed tree, as are the executor and its
// child; the test process, launchd and an unrelated process are not.
func TestManagedCoversDetachedGrandchild(t *testing.T) {
	marker := testMarker(t)
	release := filepath.Join(t.TempDir(), "release")
	script := `/usr/bin/perl -e 'exec {"/bin/sleep"} "` + marker + `-child", "300"' &
/usr/bin/perl -e 'if (fork() == 0) { setpgrp(0, 0); exec {"/bin/sleep"} "` + marker + `-grandchild", "300" }
until (-e $ENV{RELEASE}) { select(undef, undef, undef, 0.05) }' &
while :; do sleep 0.1; done
`
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = append(os.Environ(), "RELEASE="+release)
	g, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Stop(Grace)
	child := pidOf(t, marker+"-child")
	grandchild := pidOf(t, marker+"-grandchild")
	waitFor(t, "the tracker to record the grandchild", func() bool { return g.tracker.recorded(grandchild) })
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Precondition: only the tracker's record links the grandchild to the
	// executor; neither its parent chain nor its process group does.
	waitFor(t, "launchd to adopt the grandchild", func() bool {
		chain, err := ParentChain(grandchild)
		return err == nil && chain[0].PPID == 1
	})
	if chain, _ := ParentChain(grandchild); chain[0].PGID == g.Pid() {
		t.Fatalf("grandchild still in the executor's process group: %+v", chain[0])
	}

	unrelatedCmd := exec.Command("/usr/bin/perl", "-e", `exec {"/bin/sleep"} "`+marker+`-unrelated", "300"`)
	if err := unrelatedCmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { unrelatedCmd.Process.Kill(); unrelatedCmd.Wait() }()
	unrelated := pidOf(t, marker+"-unrelated")

	for _, c := range []struct {
		name string
		pid  int
		want bool
	}{
		{"executor", g.Pid(), true},
		{"child in the group", child, true},
		{"detached grandchild", grandchild, true},
		{"unrelated process", unrelated, false},
		{"test process (the executor's parent)", os.Getpid(), false},
		{"launchd", 1, false},
	} {
		got, err := Managed(c.pid)
		if err != nil || got != c.want {
			t.Errorf("Managed(%s %d) = %v, %v; want %v", c.name, c.pid, got, err, c.want)
		}
		root, ok, err := RootOf(c.pid)
		if err != nil || ok != c.want || (ok && root != g.Pid()) {
			t.Errorf("RootOf(%s %d) = %d, %v, %v; want the executor %d: %v", c.name, c.pid, root, ok, err, g.Pid(), c.want)
		}
	}

	if exit := g.Stop(Grace); !exit.Clean() {
		t.Fatalf("survivors: %v", exit.Survivors)
	}
	if got, _ := Managed(grandchild); got {
		t.Error("grandchild still managed after the tree was reaped")
	}
	for _, tr := range liveTrees() {
		if tr.root == g.Pid() {
			t.Error("reaped tracker still registered")
		}
	}
}

// A reused PID is not managed: identity is PID plus start time.
func TestManagedChecksStartTime(t *testing.T) {
	tab := map[int]procInfo{
		1:   {ppid: 0, pgid: 1, start: "Sat Dec  6 00:00:00 2026"},
		100: {ppid: 1, pgid: 100, start: "Sun Dec  7 10:00:00 2026"},
		200: {ppid: 1, pgid: 200, start: "Sun Dec  7 10:00:05 2026"},
		300: {ppid: 1, pgid: 100, start: "Sun Dec  7 10:00:06 2026"},
	}
	trees := []treeSnap{{root: 100, rootStart: "Sun Dec  7 09:00:00 2026", seen: map[int]string{200: "Sun Dec  7 09:30:00 2026"}}}
	for _, pid := range []int{100, 200, 300} {
		if managedIn(tab, trees, pid) {
			t.Errorf("pid %d with a different start time counted as managed", pid)
		}
	}
	trees[0].rootStart = tab[100].start
	trees[0].seen[200] = tab[200].start
	for _, pid := range []int{100, 200, 300} {
		if !managedIn(tab, trees, pid) {
			t.Errorf("pid %d not managed", pid)
		}
	}
}

func TestParentChainReachesLaunchd(t *testing.T) {
	marker := testMarker(t)
	cmd := exec.Command("/bin/sh", "-c", `/usr/bin/perl -e 'exec {"/bin/sleep"} "`+marker+`", "300"' & wait`)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { exec.Command("/usr/bin/pkill", "-9", "-f", marker).Run(); cmd.Wait() }()
	pid := pidOf(t, marker)
	chain, err := ParentChain(pid)
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) < 4 || chain[0].PID != pid || chain[1].PID != cmd.Process.Pid || chain[2].PID != os.Getpid() || chain[len(chain)-1].PID != 1 {
		t.Fatalf("chain = %+v", chain)
	}
	for i := 0; i+1 < len(chain); i++ {
		if chain[i].PPID != chain[i+1].PID {
			t.Fatalf("chain broken at %d: %+v", i, chain)
		}
	}
	self, err := StartTime(os.Getpid())
	if err != nil || !chain[2].Start.Equal(self) {
		t.Fatalf("start of the test process = %s, StartTime = %s, %v", chain[2].Start, self, err)
	}
	if _, err := ParentChain(1 << 30); err == nil {
		t.Fatal("chain of a PID above the macOS limit")
	}
}

// The executable path comes from execve, not from argv[0], and symlinks are
// resolved.
func TestExecutablePath(t *testing.T) {
	link := filepath.Join(t.TempDir(), "sleep-link")
	if err := os.Symlink("/bin/sleep", link); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(link, "300")
	cmd.Args[0] = "/Applications/AgentRelay.app/Contents/MacOS/agentrelay"
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	// Start returns once execve succeeded.
	if got, err := ExecutablePath(cmd.Process.Pid); err != nil || got != "/bin/sleep" {
		t.Fatalf("ExecutablePath = %q, %v; want /bin/sleep", got, err)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(self)
	if got, err := ExecutablePath(os.Getpid()); err != nil || got != want {
		t.Fatalf("ExecutablePath(self) = %q, %v; want %q", got, err, want)
	}
	if _, err := ExecutablePath(1 << 30); err == nil {
		t.Fatal("path of a PID above the macOS limit")
	}
}
