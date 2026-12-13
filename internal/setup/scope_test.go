package setup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestTooBroadAndGuarded(t *testing.T) {
	home := "/Users/someone"
	for p, want := range map[string]bool{"/": true, "/Users": true, home: true, home + "/": true, home + "/workspace": false, "/tmp/x": false, "/Volumes": true} {
		if got := tooBroad(p, home); got != want {
			t.Errorf("tooBroad(%q) = %v, want %v", p, got, want)
		}
	}
	for p, want := range map[string]bool{home + "/Desktop": true, home + "/Documents/合同": true, home + "/Downloads/x": true, home + "/DesktopX": false, home + "/workspace": false} {
		if got := guarded(p, home); got != want {
			t.Errorf("guarded(%q) = %v, want %v", p, got, want)
		}
	}
}

// A folder with two or more git repositories inside is a folder of
// projects: they come first, newest first, then plain folders; hidden ones
// are left out. One repository inside is not enough.
func TestChildProjects(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string, git bool, age time.Duration) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if git {
			if err := os.Mkdir(filepath.Join(p, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			os.Chtimes(filepath.Join(p, ".git"), at, at)
		}
		os.Chtimes(p, at, at)
	}
	mk("old-repo", true, 48*time.Hour)
	if got := childProjects(dir); got != nil {
		t.Fatalf("one repository: %+v", got)
	}
	mk("new-repo", true, time.Hour)
	mk("notes", false, 0)
	mk(".hidden", true, 0)
	os.WriteFile(filepath.Join(dir, "file.txt"), nil, 0o644)
	got := childProjects(dir)
	if len(got) != 3 || got[0].Name != "new-repo" || got[1].Name != "old-repo" || got[2].Name != "notes" ||
		got[0].Source != "child_git" || got[2].Source != "child" {
		t.Fatalf("projects %+v", got)
	}
}

// 「帮我停掉旧桥接」 without its LaunchAgent stops the bridge's processes.
func TestStopOldBridgeKillsTheProcess(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer cmd.Process.Kill()
	old := psOutput
	defer func() { psOutput = old }()
	psOutput = func(context.Context) ([]byte, error) {
		return []byte(strconv.Itoa(cmd.Process.Pid) + " /usr/bin/python3 /Users/x/.kiro/bin/lark-kiro-bridge.py\n"), nil
	}
	home := t.TempDir() // no LaunchAgents
	p, err := OldBridgeRunning(context.Background(), home)
	if err != nil || !p.Running || p.label != "" {
		t.Fatalf("running %+v %v", p, err)
	}
	if err := StopOldBridge(context.Background(), home); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the bridge process was not stopped")
	}
}

func TestEmailLine(t *testing.T) {
	out := "Logged in with IAM Identity Center (https://d-1.awsapps.com/start/)\nEmail: someone@example.com\nProfile:\n"
	if m := emailLine.FindStringSubmatch(out); m == nil || m[1] != "someone@example.com" {
		t.Fatalf("email %v", m)
	}
	if m := emailLine.FindStringSubmatch("Logged in using ChatGPT\n"); m != nil {
		t.Fatalf("no email: %v", m)
	}
	if shortAccount("用公司账号（IAM Identity Center）登录") != "公司账号" || shortAccount("已登录") != "" {
		t.Fatal("shortAccount")
	}
}
