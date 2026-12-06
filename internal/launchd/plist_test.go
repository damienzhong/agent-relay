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

// The bundle files in macapp/ agree with the names the Go side uses.
func TestBundleFilesAgree(t *testing.T) {
	root := filepath.Join("..", "..", "macapp")
	agent := plist(t, filepath.Join(root, "LaunchAgents", PlistName))
	if agent["Label"] != Label || agent["BundleProgram"] != "Contents/MacOS/agentrelay" {
		t.Errorf("agent plist: Label %v, BundleProgram %v", agent["Label"], agent["BundleProgram"])
	}
	if args, _ := agent["ProgramArguments"].([]any); len(args) != 2 || args[1] != "serve" {
		t.Errorf("ProgramArguments %v; want the bundle's agentrelay serve", agent["ProgramArguments"])
	}
	if ids, _ := agent["AssociatedBundleIdentifiers"].([]any); len(ids) != 1 || ids[0] != BundleID {
		t.Errorf("AssociatedBundleIdentifiers %v", agent["AssociatedBundleIdentifiers"])
	}
	// Restart after a crash, not after a clean stop (agentrelay stop).
	if ka, _ := agent["KeepAlive"].(map[string]any); ka["SuccessfulExit"] != false || agent["RunAtLoad"] != true {
		t.Errorf("KeepAlive %v, RunAtLoad %v", agent["KeepAlive"], agent["RunAtLoad"])
	}
	// launchd's SIGKILL must come after the background's stop deadline
	// (app.DefaultStopTimeout, 30 s, plus the grace and closing).
	if exit, _ := agent["ExitTimeOut"].(float64); exit < 45 {
		t.Errorf("ExitTimeOut %v; want at least 45", agent["ExitTimeOut"])
	}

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

	swift, err := os.ReadFile(filepath.Join(root, "Sources", "App.swift"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{`"` + PlistName + `"`, `"` + Label + `"`} {
		if !strings.Contains(string(swift), name) {
			t.Errorf("App.swift lacks %s", name)
		}
	}
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "build-app.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), "Contents/MacOS/"+exe) || !strings.Contains(string(script), "LaunchAgents/"+PlistName) {
		t.Errorf("build-app.sh does not place %s and %s", exe, PlistName)
	}
}
