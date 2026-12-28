package runcheck

import (
	"strings"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/claude"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/setup"
)

// The items fail in the order the executor checks them, which differs
// from the order the page lists them.
var (
	kiroOrder   = map[string]int{"version": 0, "login": 1, "selfcheck": 2, "engine": 3, "sandbox": 4, "guard": 5}
	codexOrder  = map[string]int{"version": 0, "config": 1, "login": 2, "sandbox": 3, "approval": 4}
	claudeOrder = map[string]int{"version": 0, "login": 1, "config": 2, "approval": 3}
)

var claudeCodes = map[string]string{
	claude.CodeMissing:      "version",
	claude.CodeVersion:      "version",
	claude.CodeNotLoggedIn:  "login",
	claude.CodeUnauthorized: "login",
	claude.CodeStart:        "config",
	claude.CodeConfig:       "config",
}

// claudeItems turns a Claude Code run into the checks: version, login,
// the session's init (tools, sandbox, permission mode) and the
// can_use_tool request of the read-only command.
func claudeItems(r executor.Result, calls int) []setup.Item {
	if item, ok := claudeCodes[r.ErrorCode]; ok && (calls == 0 || item == "login") {
		return items(setup.Claude, claudeOrder, item, r.ErrorCode)
	}
	if calls == 0 {
		code := r.ErrorCode
		if code == "" {
			code = "no_approval_request"
		}
		return items(setup.Claude, claudeOrder, "approval", code)
	}
	out := items(setup.Claude, claudeOrder, "", "")
	if r.Outcome != executor.Succeeded {
		code := r.ErrorCode
		if code == "" {
			code = "run_failed"
		}
		out = append(out, finished(code))
	}
	return out
}

var kiroCodes = map[string]string{
	kiro.ErrNotInstalled:      "version",
	kiro.ErrVersionUnverified: "version",
	kiro.ErrLoginExpired:      "login",
	kiro.ErrSelfCheck:         "selfcheck",
	kiro.ErrConfigChanged:     "selfcheck",
	kiro.ErrEngine:            "engine",
	kiro.ErrSandboxInactive:   "sandbox",
}

var codexCodes = map[string]string{
	codexapp.CodeCodexMissing: "version",
	codexapp.CodeVersion:      "version",
	codexapp.CodeStart:        "config",
	codexapp.CodeConfig:       "config",
	codexapp.CodeNotLoggedIn:  "login",
	codexapp.CodeUnauthorized: "login",
	codexapp.CodeSandbox:      "sandbox",
}

// items fills in the page's labels: items checked before the failing one
// passed, the failing one failed with code, the rest were not reached.
// fail "" means everything passed.
func items(exec string, order map[string]int, fail, code string) []setup.Item {
	labels := setup.VerifyLabels(exec)
	out := make([]setup.Item, len(labels))
	at := len(order)
	if fail != "" {
		at = order[fail]
	}
	for i, l := range labels {
		it := setup.Item{ID: l[0], Label: l[1], Status: setup.Todo}
		switch o := order[l[0]]; {
		case o < at:
			it.Status = setup.Pass
		case o == at:
			it.Status, it.Code = setup.Fail, code
		}
		out[i] = it
	}
	return out
}

// finished is the extra item for a run that got through every check but
// did not end well.
func finished(code string) setup.Item {
	return setup.Item{ID: "finished", Label: "这次试跑正常结束", Status: setup.Fail, Code: code}
}

// kiroItems turns a Kiro run into the design's checks: version, hook
// self-check, login, runStarted.engine v3, sandboxStatus active seatbelt,
// and the guard request of the read-only command.
func kiroItems(r executor.Result, calls int) []setup.Item {
	if item, ok := kiroCodes[r.ErrorCode]; ok {
		return items(setup.Kiro, kiroOrder, item, r.ErrorCode)
	}
	if calls == 0 {
		code := r.ErrorCode
		if code == "" {
			code = "no_guard_request"
		}
		// Without a judged request the run never confirmed the sandbox
		// (the executor blocks every tool until it does).
		return items(setup.Kiro, kiroOrder, "guard", code)
	}
	out := items(setup.Kiro, kiroOrder, "", "")
	if r.Outcome != executor.Succeeded {
		code := r.ErrorCode
		if code == "" {
			code = "run_failed"
		}
		out = append(out, finished(code))
	}
	return out
}

// codexItems turns a Codex run into the design's checks: version,
// config/read, login, the thread/start sandbox and requestApproval for the
// read-only command.
func codexItems(r executor.Result, calls int) []setup.Item {
	if item, ok := codexCodes[r.ErrorCode]; ok && (calls == 0 || item == "login") {
		return items(setup.Codex, codexOrder, item, r.ErrorCode)
	}
	if calls == 0 {
		code := r.ErrorCode
		if code == "" {
			code = "no_approval_request"
		}
		return items(setup.Codex, codexOrder, "approval", code)
	}
	out := items(setup.Codex, codexOrder, "", "")
	if r.Outcome != executor.Succeeded {
		code := r.ErrorCode
		if code == "" {
			code = "run_failed"
		}
		out = append(out, finished(code))
	}
	return out
}

var customOrder = map[string]int{"connect": 0, "read": 1, "command": 2, "guard": 3}

// customItems turns a custom model's real run into the checks: the model
// answered, it read a file and ran the read-only command, each through the
// judge.
func customItems(r executor.Result, read, command bool) []setup.Item {
	code := r.ErrorCode
	switch {
	case strings.HasPrefix(code, "custom_") && !read && !command:
		return items(setup.Custom, customOrder, "connect", code)
	case !read:
		return items(setup.Custom, customOrder, "read", orCode(code, "no_read"))
	case !command:
		return items(setup.Custom, customOrder, "command", orCode(code, "no_command"))
	}
	out := items(setup.Custom, customOrder, "", "")
	if r.Outcome != executor.Succeeded {
		out = append(out, finished(orCode(code, "run_failed")))
	}
	return out
}

func orCode(code, def string) string {
	if code == "" {
		return def
	}
	return code
}
