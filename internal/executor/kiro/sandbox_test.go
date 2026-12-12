package kiro

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
)

// streamFile writes a synthetic stream fixture.
func streamFile(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "stream.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	lineStarted  = `{"type":"runStarted","data":{"payloadSchema":"acp","acpProtocolVersion":1,"engine":"v3"}}`
	lineSandbox  = `{"type":"sandboxStatus","data":{"sessionId":"sess_00000000-0000-4000-8000-000000000001","status":"active","backend":"seatbelt","networkMode":"default_allowed","fsMode":"allow"}}`
	lineFinished = `{"type":"runFinished","data":{"sessionId":"sess_00000000-0000-4000-8000-000000000001","status":"success","stopReason":"end_turn","finalText":"OK","finalTextTruncated":false}}`
)

// A sandboxStatus that is not active seatbelt cancels the run at once:
// kiro-cli would otherwise go on (here it blocks for an hour).
func TestSandboxInactiveCancels(t *testing.T) {
	for name, bad := range map[string]string{
		"inactive":   strings.Replace(lineSandbox, `"active"`, `"inactive"`, 1),
		"no backend": strings.Replace(lineSandbox, `"seatbelt"`, `"none"`, 1),
		"later report inactive": lineSandbox + "\n" +
			strings.Replace(lineSandbox, `"active"`, `"unavailable"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, executor.WorkspaceGit)
			e.script(fakeScript{Stream: streamFile(t, lineStarted, bad), Block: true})
			start := time.Now()
			r := e.run().Result
			if r.Outcome != executor.Failed || r.ErrorCode != ErrSandboxInactive || r.NeedsOwner != executor.ConfigCheckFailed {
				t.Fatalf("result %+v", r)
			}
			if d := time.Since(start); d > 30*time.Second {
				t.Fatalf("took %v; the run must be cancelled at once", d)
			}
		})
	}
}

func TestEngineNotV3Cancels(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	e.script(fakeScript{Stream: streamFile(t, strings.Replace(lineStarted, `"v3"`, `"v2"`, 1)), Block: true})
	r := e.run().Result
	if r.Outcome != executor.Failed || r.ErrorCode != ErrEngine || r.NeedsOwner != executor.ConfigCheckFailed {
		t.Fatalf("result %+v", r)
	}
}

// A tool call before kiro-cli reported an active sandbox is blocked
// without asking the judge, and a run that never reports the sandbox is
// not a success.
func TestNoToolBeforeSandbox(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	e.script(fakeScript{
		Stream: streamFile(t, lineStarted, lineFinished),
		Hooks:  []fakeHook{{Before: 1, Input: hookFixture(t, "bash-gotest")}},
	})
	r := e.run().Result
	if r.Outcome != executor.Failed || r.ErrorCode != ErrSandboxInactive || r.NeedsOwner != executor.ConfigCheckFailed {
		t.Fatalf("result %+v", r)
	}
	hooks := e.hooks()
	if len(hooks) != 1 || *hooks[0].HookExit != guard.ExitBlock || hooks[0].HookStderr != msgSandboxUnconfirmed {
		t.Fatalf("hooks %+v", hooks)
	}
	if n := len(e.judge.Calls()); n != 0 {
		t.Fatalf("judge called %d times", n)
	}
}

// The four conditions of the hook self-check (design「Kiro 执行器」): each
// broken alone keeps kiro-cli from starting and pauses the line.
func TestSelfCheckConditions(t *testing.T) {
	cases := map[string]func(exe string) string{
		// Exit within 5 s.
		"slow hook": func(exe string) string { return "sleep 7; " + HookCommand(exe) },
		// Exit code 2.
		"exit code not 2": func(exe string) string { return HookCommand(exe) + "; exit 0" },
		// The agreed reply on stderr.
		"wrong stderr": func(exe string) string {
			return HookCommand(exe) + ` 2>/dev/null; echo "agentrelay guard self-check wrong" >&2; exit 2`
		},
		// The guard service got this call: a hook that only prints the
		// right reply fails.
		"service not reached": func(string) string {
			return `cat >/dev/null; echo "agentrelay guard self-check $AGENTRELAY_RUN" >&2; exit 2`
		},
		"hook command missing": func(string) string { return "'/nonexistent/agentrelay' guard" },
	}
	for name, hookCmd := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, executor.WorkspaceGit)
			e.script(fakeScript{Stream: "stream-success.jsonl"})
			e.exe.testHookCommand = hookCmd
			rep := e.run()
			e.refused(rep.Result, ErrSelfCheck, executor.GuardSelfcheckFailed)
			if !strings.HasPrefix(rep.Check, "selfcheck: ") {
				t.Fatalf("check %q", rep.Check)
			}
		})
	}
}

// The self-check of a round passes through the real service, so the same
// hook command passes when nothing is broken.
func TestSelfCheckPasses(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	e.exe.testHookCommand = func(exe string) string { return HookCommand(exe) }
	if r := e.run().Result; r.Outcome != executor.Succeeded {
		t.Fatalf("result %+v", r)
	}
}

// The agent configuration changed after AgentRelay wrote it (here by the
// hook during the self-check): kiro-cli does not start.
func TestConfigChangedAfterWrite(t *testing.T) {
	for _, file := range []string{"agents/agentrelay-1.json", "settings/sandbox.json"} {
		t.Run(file, func(t *testing.T) {
			e := newEnv(t, executor.WorkspaceGit)
			e.script(fakeScript{Stream: "stream-success.jsonl"})
			e.exe.testHookCommand = func(exe string) string {
				return HookCommand(exe) + `; s=$?; printf ' ' >> "$KIRO_HOME/` + file + `"; exit $s`
			}
			rep := e.run()
			e.refused(rep.Result, ErrConfigChanged, executor.ConfigCheckFailed)
		})
	}
}

// With 完全权限 the sandbox is off on purpose: a report that it is not
// active, or none at all, does not fail the run, and tools are judged at
// once.
func TestFullAccessSandboxOff(t *testing.T) {
	off := strings.Replace(lineSandbox, `"active"`, `"disabled"`, 1)
	for name, lines := range map[string][]string{
		"reported off": {lineStarted, off, lineFinished},
		"not reported": {lineStarted, lineFinished},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, executor.WorkspaceGit)
			e.req.FullAccess = true
			e.script(fakeScript{Stream: streamFile(t, lines...), Hooks: []fakeHook{{Before: 1, Input: hookFixture(t, "bash-gotest")}}})
			if r := e.run().Result; r.Outcome != executor.Succeeded {
				t.Fatalf("result %+v", r)
			}
			if n := len(e.judge.Calls()); n != 1 {
				t.Fatalf("judge calls %d, want 1", n)
			}
		})
	}
}
