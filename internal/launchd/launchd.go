// Package launchd names the LaunchAgent that runs the background
// (`agentrelay serve`) and wraps the launchctl calls the CLI makes. The GUI
// process (macapp/Sources/Agent.swift) writes the definition
// ~/Library/LaunchAgents/com.agentrelay.agent.plist with the app's absolute
// path and loads it; the CLI looks the service up, loads the definition
// when it is not loaded and kickstarts it. Every launchctl call goes
// through a Runner, which tests replace.
package launchd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// Label is the launchd service name.
	Label = "com.agentrelay.agent"
	// PlistName is the definition's file name in ~/Library/LaunchAgents.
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

// PlistPath is the definition the GUI process writes:
// <home>/Library/LaunchAgents/com.agentrelay.agent.plist.
func PlistPath(home string) string { return filepath.Join(home, "Library", "LaunchAgents", PlistName) }

// Service is the loaded agent as launchctl print shows it.
type Service struct {
	// Path is the definition it was loaded from; an SMAppService job of
	// earlier versions shows "(submitted by smd.<pid>)".
	Path string
	// Program is the executable, empty for an SMAppService job (which
	// shows a relative "program identifier").
	Program string
}

// Lookup reports whether the agent is loaded in the user's GUI domain and
// how: loaded once the GUI process loaded the definition, not loaded when
// it never did or the user turned it off in System Settings → General →
// Login Items.
func Lookup(ctx context.Context, run Runner, uid int) (Service, bool, error) {
	out, status, err := run(ctx, "print", Target(uid))
	switch {
	case err != nil:
		return Service{}, false, fmt.Errorf("launchd: launchctl print: %w", err)
	case status == notFound:
		return Service{}, false, nil
	case status != 0:
		return Service{}, false, fmt.Errorf("launchd: launchctl print exited %d: %s", status, firstLine(out))
	}
	var s Service
	for _, line := range strings.Split(string(out), "\n") {
		// Only the service's own keys, one tab in.
		if v, ok := strings.CutPrefix(line, "\tpath = "); ok && s.Path == "" {
			s.Path = v
		} else if v, ok := strings.CutPrefix(line, "\tprogram = "); ok && s.Program == "" {
			s.Program = v
		}
	}
	return s, true, nil
}

// Bootstrap loads the definition at plist into the user's GUI domain;
// RunAtLoad starts the background. launchd refuses it when the user turned
// AgentRelay off in Login Items.
func Bootstrap(ctx context.Context, run Runner, uid int, plist string) error {
	out, status, err := run(ctx, "bootstrap", "gui/"+strconv.Itoa(uid), plist)
	switch {
	case err != nil:
		return fmt.Errorf("launchd: launchctl bootstrap: %w", err)
	case status != 0:
		return fmt.Errorf("launchd: launchctl bootstrap exited %d: %s", status, firstLine(out))
	}
	return nil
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
