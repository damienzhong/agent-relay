package setup

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// oldBridgeFile is the configuration of the earlier Lark bridge
// (kiro-bridge), relative to the home folder.
const oldBridgeFile = ".kiro/lark-bot.env"

// OldBridgeApp returns the App ID the earlier Lark bridge is configured
// with, or "" (R1.7). Only the LARK_APP_ID line is kept: every other line,
// the App Secret and the owner's open_id among them, is dropped as it is
// scanned and never stored or logged.
func OldBridgeApp(home string) string {
	f, err := os.Open(filepath.Join(home, oldBridgeFile))
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != "LARK_APP_ID" {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if strings.HasPrefix(v, "cli_") && len(v) <= 64 && !strings.ContainsAny(v, " \t") {
			return v
		}
		return ""
	}
	return ""
}

// oldBridgeScript is the earlier bridge's program (kiro-bridge runs it with
// python3 from a LaunchAgent that keeps it alive).
const oldBridgeScript = "lark-kiro-bridge.py"

// OldBridgeProc is what OldBridgeRunning found: whether the earlier bridge
// runs, and the command that stops it (the LaunchAgent's bootout when its
// plist is found, else kill with the process IDs).
type OldBridgeProc struct {
	Running bool
	Stop    string
	// label is the LaunchAgent to boot out, pids the processes to stop
	// when there is none (StopOldBridge).
	label string
	pids  []string
}

// psOutput lists the command lines of this user's processes; a variable
// for tests.
var psOutput = func(ctx context.Context) ([]byte, error) {
	return exec.CommandContext(ctx, "/bin/ps", "-x", "-ww", "-o", "pid=,command=").Output()
}

// OldBridgeRunning reports whether the earlier Lark bridge runs on this
// Mac: a process whose command runs lark-kiro-bridge.py. The bridge's
// LaunchAgent has KeepAlive, so killing it is not enough; the stop command
// is the agent's bootout when its plist under ~/Library/LaunchAgents names
// the script. An error means it could not be told.
func OldBridgeRunning(ctx context.Context, home string) (OldBridgeProc, error) {
	out, err := psOutput(ctx)
	if err != nil {
		return OldBridgeProc{}, err
	}
	var pids []string
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || !strings.Contains(line, oldBridgeScript) {
			continue
		}
		prog := filepath.Base(f[1])
		if strings.HasPrefix(prog, "python") || prog == oldBridgeScript || strings.HasPrefix(prog, "Python") {
			pids = append(pids, f[0])
		}
	}
	if len(pids) == 0 {
		return OldBridgeProc{}, nil
	}
	p := OldBridgeProc{Running: true, Stop: "kill " + strings.Join(pids, " "), pids: pids}
	if label := oldBridgeAgent(home); label != "" {
		p.Stop = "launchctl bootout gui/" + strconv.Itoa(os.Getuid()) + "/" + label
		p.label = label
	}
	return p, nil
}

// StopOldBridge stops the earlier Lark bridge for the owner's 「帮我停掉
// 旧桥接」: its LaunchAgent is booted out (it has KeepAlive), else its
// processes get SIGTERM. Nothing is deleted: the bridge comes back with
// launchctl bootstrap or the next login. It is a no-op when the bridge
// does not run.
func StopOldBridge(ctx context.Context, home string) error {
	p, err := OldBridgeRunning(ctx, home)
	if err != nil || !p.Running {
		return err
	}
	if p.label != "" {
		cmd := exec.CommandContext(ctx, "/bin/launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+p.label)
		cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("setup: stop the earlier bridge: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	for _, pid := range p.pids {
		n, err := strconv.Atoi(pid)
		if err != nil || n <= 1 {
			continue
		}
		if pr, err := os.FindProcess(n); err == nil {
			_ = pr.Signal(syscall.SIGTERM)
		}
	}
	return nil
}

// oldBridgeAgent is the label of the LaunchAgent that runs the earlier
// bridge (its plist's file name, which is the label by convention), or "".
func oldBridgeAgent(home string) string {
	dir := filepath.Join(home, "Library", "LaunchAgents")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".plist") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || len(b) > 1<<20 || !strings.Contains(string(b), oldBridgeScript) {
			continue
		}
		label := strings.TrimSuffix(name, ".plist")
		if label != "" && !strings.ContainsAny(label, " \t'\"$`;&|") {
			return label
		}
	}
	return ""
}
