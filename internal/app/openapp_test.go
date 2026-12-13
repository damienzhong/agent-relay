package app

import (
	"bytes"
	"log"
	"testing"
)

// A GUI process that is running is left to take the request when it polls:
// open -a would send it a reopen event, and the app answers that like a
// double-click by opening the setup page again (two tabs on every start).
func TestOpenAppLeavesARunningGUIProcess(t *testing.T) {
	var buf bytes.Buffer
	asked := 0
	launch := openApp("/Applications/AgentRelay.app/Contents/MacOS/agentrelay", func() bool { asked++; return true }, log.New(&buf, "", 0))
	if err := launch(); err != nil {
		t.Fatal(err)
	}
	if asked != 1 || buf.Len() != 0 {
		t.Fatalf("asked %d, log %q: the running GUI process was started again", asked, buf.String())
	}
	if err := openApp("/usr/local/bin/agentrelay", func() bool { return false }, log.New(&buf, "", 0))(); err == nil {
		t.Fatal("started a GUI process outside AgentRelay.app")
	}
}
