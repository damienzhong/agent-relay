package appmode

import (
	"strings"
	"testing"
)

func TestBundledIsTheAppLayout(t *testing.T) {
	for p, want := range map[string]bool{
		"/Applications/AgentRelay.app/Contents/MacOS/agentrelay":            true,
		"/Users/x/Applications/AgentRelay.app/Contents/MacOS/AgentRelayApp": true,
		"/Users/x/Library/Application Support/AgentRelay/bin/agentrelay":    false,
		"/Users/x/project/agent-relay/dist/AgentRelay/agentrelay":           false,
		"/Applications/AgentRelay.app/Contents/Resources/agentrelay":        false,
	} {
		if got := bundled(p); got != want {
			t.Errorf("bundled(%q) = %v, want %v", p, got, want)
		}
	}
}

// The test binary is not in an app, so the script wording is what it gets.
func TestScriptWording(t *testing.T) {
	if InBundle() {
		t.Skip("test binary inside an app bundle")
	}
	if strings.Contains(Open(), "双击") || strings.Contains(Install(), "双击") {
		t.Errorf("script mode names a double click: open %q, install %q", Open(), Install())
	}
	if !strings.Contains(Install(), "install-cli.sh") || !strings.HasPrefix(Setup(), "运行 ") {
		t.Errorf("script wording: install %q, setup %q", Install(), Setup())
	}
}

func TestShellQuoteKeepsSpacesAndQuotes(t *testing.T) {
	if got := shellQuote("/a b/it's"); got != `'/a b/it'\''s'` {
		t.Errorf("shellQuote = %q", got)
	}
}
