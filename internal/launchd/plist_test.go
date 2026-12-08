package launchd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func plist(t *testing.T, path string) map[string]any {
	t.Helper()
	out, err := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", path).Output()
	if err != nil {
		t.Fatalf("plutil %s: %v", path, err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// The bundle files in macapp/ agree with the names the Go side uses, and
// the LaunchAgent definition the GUI process writes (Agent.swift) has the
// keys design「macOS 分发及启动」 asks for.
func TestBundleFilesAgree(t *testing.T) {
	root := filepath.Join("..", "..", "macapp")
	info := plist(t, filepath.Join(root, "Info.plist"))
	exe, _ := info["CFBundleExecutable"].(string)
	if info["CFBundleIdentifier"] != BundleID || info["LSUIElement"] != true || exe == "" {
		t.Errorf("Info.plist: %v", info)
	}
	// APFS is case-insensitive by default: the GUI executable must not
	// collide with Contents/MacOS/agentrelay.
	if strings.EqualFold(exe, "agentrelay") {
		t.Errorf("CFBundleExecutable %q collides with agentrelay", exe)
	}
	b, err := os.ReadFile(filepath.Join(root, "Sources", "Agent.swift"))
	if err != nil {
		t.Fatal(err)
	}
	swift := string(b)
	for _, want := range []string{
		`static let label = "` + Label + `"`,
		`static let plistName = "` + PlistName + `"`,
		`static let bundleID = "` + BundleID + `"`,
		`"Library/LaunchAgents/\(plistName)"`,
		// An absolute program: the bundle's agentrelay serve.
		`appendingPathComponent("Contents/MacOS/agentrelay")`,
		`"ProgramArguments": [program(bundlePath: bundlePath), "serve"]`,
		`"RunAtLoad": true`,
		// Restart after a crash, not after a clean stop (agentrelay stop).
		`"KeepAlive": ["SuccessfulExit": false]`,
		// launchd's SIGKILL comes after the background's stop deadline
		// (app.DefaultStopTimeout, 30 s, plus the grace and closing).
		`"ExitTimeOut": 60`,
		`"AssociatedBundleIdentifiers": [bundleID]`,
		`chmod(tmp, 0o644)`,
	} {
		if !strings.Contains(swift, want) {
			t.Errorf("Agent.swift lacks %s", want)
		}
	}
	if strings.Contains(swift, "BundleProgram") {
		t.Error("Agent.swift writes BundleProgram; the definition takes an absolute ProgramArguments")
	}
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "build-app.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), "Contents/MacOS/"+exe) {
		t.Errorf("build-app.sh does not place %s", exe)
	}
	// Nothing in the bundle for SMAppService any more.
	if strings.Contains(string(script), "Contents/Library/LaunchAgents") || strings.Contains(string(script), "macapp/LaunchAgents") {
		t.Error("build-app.sh still ships Contents/Library/LaunchAgents")
	}
}
