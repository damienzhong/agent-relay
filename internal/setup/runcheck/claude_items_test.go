package runcheck

import (
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/claude"
	"agentrelay/internal/setup"
)

func claudeStatuses(items []setup.Item) string {
	s := ""
	for _, it := range items {
		s += it.ID + ":" + string(it.Status) + ":" + it.Code + " "
	}
	return s
}

// A Claude Code run maps onto version, login, config and approval: a
// judged request proves the last; a failure before it marks the step it
// stopped at and leaves the rest unchecked.
func TestClaudeItems(t *testing.T) {
	for _, c := range []struct {
		name  string
		r     executor.Result
		calls int
		want  string
	}{
		{"ok", executor.Result{Outcome: executor.Succeeded}, 1,
			"version:pass: login:pass: config:pass: approval:pass: "},
		{"old", executor.Result{Outcome: executor.Failed, ErrorCode: claude.CodeVersion}, 0,
			"version:fail:" + claude.CodeVersion + " login:todo: config:todo: approval:todo: "},
		{"logged out", executor.Result{Outcome: executor.Failed, ErrorCode: claude.CodeNotLoggedIn}, 0,
			"version:pass: login:fail:" + claude.CodeNotLoggedIn + " config:todo: approval:todo: "},
		{"config", executor.Result{Outcome: executor.Failed, ErrorCode: claude.CodeConfig}, 0,
			"version:pass: login:pass: config:fail:" + claude.CodeConfig + " approval:todo: "},
		{"no request", executor.Result{Outcome: executor.Succeeded}, 0,
			"version:pass: login:pass: config:pass: approval:fail:no_approval_request "},
		{"failed after", executor.Result{Outcome: executor.Failed, ErrorCode: "turn_failed"}, 1,
			"version:pass: login:pass: config:pass: approval:pass: finished:fail:turn_failed "},
	} {
		if got := claudeStatuses(claudeItems(c.r, c.calls)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}
