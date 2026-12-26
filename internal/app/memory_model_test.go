package app

import (
	"testing"

	"agentrelay/internal/setup"
)

// Reading a Kiro conversation uses the smallest model the owner allows.
func TestCheapest(t *testing.T) {
	ids := []string{"auto", "claude-opus-4.8", "claude-sonnet-4.5", "claude-haiku-4.5"}
	for _, c := range []struct {
		name string
		ids  []string
		st   setup.Settings
		want string
	}{
		{"any", ids, setup.Settings{}, "claude-haiku-4.5"},
		{"allowed", ids, setup.Settings{ModelsAllowed: []string{"claude-opus-4.8", "claude-sonnet-4.5"}}, "claude-sonnet-4.5"},
		{"none of the allowed is offered", ids, setup.Settings{ModelsAllowed: []string{"gone"}}, "claude-haiku-4.5"},
		{"unknown names", []string{"auto", "x"}, setup.Settings{}, ""},
	} {
		if got := cheapest(c.ids, c.st); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
