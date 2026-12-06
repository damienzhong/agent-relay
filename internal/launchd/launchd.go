// Package launchd names the LaunchAgent that runs the background
// (`agentrelay serve`) and wraps the launchctl calls the CLI makes. The GUI
// process registers the agent with SMAppService.agent(plistName:) from the
// plist in AgentRelay.app/Contents/Library/LaunchAgents; the CLI only looks
// it up and kickstarts it. Every launchctl call goes through a Runner, which
// tests replace.
package launchd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
)

const (
	// Label is the launchd service name.
	Label = "com.agentrelay.agent"
	// PlistName is the agent's plist in Contents/Library/LaunchAgents,
	// the name SMAppService.agent(plistName:) takes.
	PlistName = Label + ".plist"
	// BundleID is AgentRelay.app's bundle identifier, the plist's
	// AssociatedBundleIdentifiers.
	BundleID = "com.agentrelay.AgentRelay"
)

// notFound is launchctl's exit status for an unknown service
// ("Could not find service … in domain for user gui: <uid>").
const notFound = 113

// Runner runs launchctl with args and returns its combined output and exit
// status. err is only for launchctl not running at all.
type Runner func(ctx context.Context, args ...string) (out []byte, status int, err error)

// Exec runs /bin/launchctl.
func Exec(ctx context.Context, args ...string) ([]byte, int, error) {
	out, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out, ee.ExitCode(), nil
	}
	if err != nil {
		return out, -1, err
	}
	return out, 0, nil
}

// Target is the service in the user's GUI domain: gui/<uid>/<Label>.
func Target(uid int) string { return "gui/" + strconv.Itoa(uid) + "/" + Label }

// Loaded reports whether the agent is loaded in the user's GUI domain:
// true once the GUI process registered it, false when it never was or the
// user turned it off in System Settings → General → Login Items.
func Loaded(ctx context.Context, run Runner, uid int) (bool, error) {
	out, status, err := run(ctx, "print", Target(uid))
	switch {
	case err != nil:
		return false, fmt.Errorf("launchd: launchctl print: %w", err)
	case status == 0:
		return true, nil
	case status == notFound:
		return false, nil
	default:
		return false, fmt.Errorf("launchd: launchctl print exited %d: %s", status, firstLine(out))
	}
}

// Kickstart starts the agent unless it is running (launchctl kickstart
// without -k leaves a running instance alone).
func Kickstart(ctx context.Context, run Runner, uid int) error {
	out, status, err := run(ctx, "kickstart", Target(uid))
	switch {
	case err != nil:
		return fmt.Errorf("launchd: launchctl kickstart: %w", err)
	case status != 0:
		return fmt.Errorf("launchd: launchctl kickstart exited %d: %s", status, firstLine(out))
	}
	return nil
}

func firstLine(b []byte) string {
	b = bytes.TrimSpace(b)
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b = b[:i]
	}
	if len(b) > 200 {
		b = b[:200]
	}
	return string(b)
}
