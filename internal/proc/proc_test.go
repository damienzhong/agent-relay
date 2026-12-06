package proc

import (
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fixture returns a leader script that starts a child in its own process
// group (as Codex and Kiro do for tool commands) and then runs tail. The
// child's argv[0] is a per-test marker so the test can find it.
func fixture(t *testing.T, tail string) (*exec.Cmd, string) {
	t.Helper()
	marker := "agentrelay-proc-" + strings.ReplaceAll(t.Name(), "/", "-")
	t.Cleanup(func() { exec.Command("/usr/bin/pkill", "-9", "-f", marker).Run() })
	script := `/usr/bin/perl -e 'setpgrp(0,0); exec {"/bin/sleep"} "` + marker + `", "300"' &
` + tail
	return exec.Command("/bin/sh", "-c", script), marker
}

func running(marker string) string {
	out, _ := exec.Command("/usr/bin/pgrep", "-f", marker).Output()
	return strings.TrimSpace(string(out))
}

// waitDetached waits until the detached child exists and the tracker has
// had time to record it.
func waitDetached(t *testing.T, marker string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for running(marker) == "" {
		if time.Now().After(deadline) {
			t.Fatal("detached child did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(2 * scanInterval)
}

// Control: killing only the process group leaves the detached child alive,
// so the fixture really escapes the group and the reaping tests below fail
// without Reap.
func TestFixtureSurvivesGroupKill(t *testing.T) {
	cmd, marker := fixture(t, "while :; do sleep 0.1; done\n")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitDetached(t, marker)
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	cmd.Wait()
	time.Sleep(200 * time.Millisecond)
	if running(marker) == "" {
		t.Fatal("detached child died with the group; the fixture does not test reaping")
	}
}

func TestStopReapsDetachedDescendants(t *testing.T) {
	cmd, marker := fixture(t, "while :; do sleep 0.1; done\n")
	g, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	waitDetached(t, marker)
	start := time.Now()
	exit := g.Stop(Grace)
	if !exit.Clean() {
		t.Fatalf("survivors: %v", exit.Survivors)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("stop took %s, SIGTERM should have ended the leader", d)
	}
	if s := running(marker); s != "" {
		t.Fatalf("detached child left running: %s", s)
	}
}

func TestWaitReapsAfterNaturalExit(t *testing.T) {
	cmd, marker := fixture(t, "sleep 1\nexit 0\n")
	g, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	waitDetached(t, marker)
	exit := g.Wait()
	if exit.Err != nil || !exit.Clean() {
		t.Fatalf("exit = %+v", exit)
	}
	if s := running(marker); s != "" {
		t.Fatalf("detached child left running: %s", s)
	}
}

func TestStopEscalatesToSIGKILL(t *testing.T) {
	cmd, marker := fixture(t, "trap '' TERM\nwhile :; do sleep 0.1; done\n")
	g, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	waitDetached(t, marker)
	start := time.Now()
	exit := g.Stop(500 * time.Millisecond)
	if d := time.Since(start); d < 500*time.Millisecond || d > 5*time.Second {
		t.Errorf("stop took %s", d)
	}
	ee, ok := exit.Err.(*exec.ExitError)
	if !ok || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Errorf("leader exit = %v, want SIGKILL", exit.Err)
	}
	if !exit.Clean() || running(marker) != "" {
		t.Fatalf("exit = %+v, marker running = %q", exit, running(marker))
	}
}

func TestStopAfterExitOnlyReaps(t *testing.T) {
	g, err := Start(exec.Command("/usr/bin/true"))
	if err != nil {
		t.Fatal(err)
	}
	<-g.Exited()
	if exit := g.Stop(Grace); exit.Err != nil || !exit.Clean() {
		t.Fatalf("exit = %+v", exit)
	}
	if exit := g.Wait(); exit.Err != nil {
		t.Fatalf("second call = %+v", exit)
	}
}

func TestStartedAtComesFromPS(t *testing.T) {
	g, err := Start(exec.Command("/bin/sleep", "5"))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Stop(Grace)
	if d := time.Since(g.StartedAt()); d < 0 || d > 5*time.Second {
		t.Fatalf("StartedAt = %s, now = %s", g.StartedAt(), time.Now())
	}
	again, err := StartTime(g.Pid())
	if err != nil || !again.Equal(g.StartedAt()) {
		t.Fatalf("StartTime = %s, %v; want %s", again, err, g.StartedAt())
	}
}

func TestParseStart(t *testing.T) {
	got, err := parseStart("Sat Dec  6 18:22:09 2026")
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 12, 6, 18, 22, 9, 0, time.Local); !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
}
