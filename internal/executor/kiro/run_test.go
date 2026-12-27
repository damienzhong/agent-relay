package kiro

import (
	"context"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
)

const fixtureSession = "sess_00000000-0000-4000-8000-000000000001"

// A recorded run: the hook asks for each tool call, the stream gives the
// steps, the reply, the session, the credits and the test result.
func TestRunSucceeds(t *testing.T) {
	for _, kind := range []executor.WorkspaceKind{executor.WorkspaceGit, executor.WorkspacePlain} {
		t.Run(string(kind), func(t *testing.T) {
			e := newEnv(t, kind)
			e.script(fakeScript{Stream: "stream-success.jsonl", Hooks: []fakeHook{
				{Before: 18, Input: hookFixture(t, "read_file")},
				{Before: 26, Input: hookFixture(t, "fs_write")},
				{Before: 29, Input: hookFixture(t, "bash-gotest")},
			}})
			rep := e.run()
			r := rep.Result
			if r.Outcome != executor.Succeeded || r.Reply != "DONE" || r.SessionID != fixtureSession || r.ErrorCode != "" {
				t.Fatalf("result %+v", r)
			}
			if math.Abs(r.Credits-0.011326101492537311) > 1e-12 {
				t.Fatalf("credits %v", r.Credits)
			}
			if r.Test == nil || r.Test.Command != "go test" || r.Test.ExitCode != 0 {
				t.Fatalf("test result %+v", r.Test)
			}
			if want := []string{"读 ws/notes.txt", "改 ws/hello.txt", "Run the Go test suite"}; !reflect.DeepEqual(e.steps, want) {
				t.Fatalf("steps %q; want %q", e.steps, want)
			}
			if e.outputs != 59 || e.started != 1 {
				t.Fatalf("outputs %d, started %d; want 59 and 1", e.outputs, e.started)
			}
			for _, h := range e.hooks() {
				if *h.HookExit != guard.ExitAllow {
					t.Fatalf("hook %+v; want allowed", h)
				}
			}
			if calls := e.judge.Calls(); len(calls) != 3 {
				t.Fatalf("judged %d calls; want 3", len(calls))
			}
			chats := e.chats()
			if len(chats) != 1 {
				t.Fatalf("%d chat runs", len(chats))
			}
			c := chats[0]
			wantArgs := []string{"chat", "--no-interactive", "--agent", "agentrelay-1", "--trust-all-tools",
				"--output-format", "stream-json", "--wrap", "never"}
			if !reflect.DeepEqual(c.Args, wantArgs) {
				t.Fatalf("args %q", c.Args)
			}
			if c.Prompt != e.req.Prompt || strings.Contains(strings.Join(c.Args, " "), "PROMPT-MARKER") {
				t.Fatalf("prompt %q must come on stdin only", c.Prompt)
			}
			sb := e.req
			sb.Env.Sandboxed = true
			if !reflect.DeepEqual(c.Env, sb.KiroEnv(e.kiroHome, e.srv.Path())) {
				t.Fatalf("env %q", c.Env)
			}
			if c.Cwd != e.ws {
				t.Fatalf("cwd %q", c.Cwd)
			}
		})
	}
}

func TestRunArguments(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	e.req.Model, e.req.Effort, e.req.SessionID = "claude-haiku-5.5", "high", fixtureSession
	if r := e.run().Result; r.Outcome != executor.Succeeded {
		t.Fatalf("result %+v", r)
	}
	got := e.chats()[0].Args
	want := []string{"chat", "--no-interactive", "--agent", "agentrelay-1", "--trust-all-tools", "--output-format",
		"stream-json", "--wrap", "never", "--model", "claude-haiku-5.5", "--effort", "high", "--resume-id", fixtureSession}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args %q", got)
	}
	// Values that could read as flags never reach argv.
	for _, bad := range []executor.Request{{Model: "--trust-workspace"}, {Effort: "-x"}, {SessionID: "a b"}} {
		req := e.req
		req.Model, req.Effort, req.SessionID = bad.Model, bad.Effort, bad.SessionID
		rep, err := e.exe.RunReport(context.Background(), req, e.callbacks())
		if err != nil || rep.ErrorCode != ErrBadRequest {
			t.Fatalf("%+v: %+v, %v", bad, rep.Result, err)
		}
	}
	if n := len(e.chats()); n != 1 {
		t.Fatalf("%d chat runs; the bad requests must not start kiro-cli", n)
	}
}

// The hook blocks the push with the approval message, the model ends the
// turn, and the run reports paused_for_approval. kiro-cli's warning about
// the effort comes back with the values the model offers.
func TestRunPausedForApproval(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	e.script(fakeScript{Stream: "stream-paused.jsonl", Hooks: []fakeHook{{Before: 17, Input: hookFixture(t, "bash-push")}},
		Stderr: []string{readFixture(t, "stderr-effort.txt")}})
	e.req.Effort = "high"
	rep := e.run()
	if rep.Outcome != executor.PausedForApproval || rep.SessionID != fixtureSession {
		t.Fatalf("result %+v", rep.Result)
	}
	if !strings.Contains(rep.Reply, "需要你先确认") {
		t.Fatalf("reply %q", rep.Reply)
	}
	hooks := e.hooks()
	if len(hooks) != 1 || *hooks[0].HookExit != guard.ExitBlock || hooks[0].HookStderr != guard.AskMessage("推送和 PR（git push）") {
		t.Fatalf("hooks %+v", hooks)
	}
	if d, ok := e.judge.Pending(); !ok || !d.Proxy {
		t.Fatalf("pending approval %+v %v; want the push", d, ok)
	}
	if want := []string{"low", "medium", "high", "xhigh", "max"}; !reflect.DeepEqual(rep.EffortOffers, want) {
		t.Fatalf("effort offers %q", rep.EffortOffers)
	}
}

func TestRunErrors(t *testing.T) {
	cases := []struct {
		stream string
		code   string
		owner  executor.OwnerReason
	}{
		{"stream-invalid-model.jsonl", ErrInvalidModel, ""},
		{"stream-not-logged-in.jsonl", ErrLoginExpired, executor.LoginExpired},
	}
	for _, c := range cases {
		t.Run(c.stream, func(t *testing.T) {
			e := newEnv(t, executor.WorkspaceGit)
			e.script(fakeScript{Stream: c.stream, Exit: 1})
			r := e.run().Result
			if r.Outcome != executor.Failed || r.ErrorCode != c.code || r.NeedsOwner != c.owner {
				t.Fatalf("result %+v", r)
			}
			if Reason(r.ErrorCode) == "" {
				t.Fatalf("no reason text for %s", r.ErrorCode)
			}
			// kiro_error keeps what kiro-cli said (Kiro 未知错误留原因).
			if (r.ErrorCode == ErrKiro) != (r.ErrorDetail != "") || r.ErrorCode == ErrKiro && !strings.Contains(r.ErrorDetail, "not found") {
				t.Fatalf("detail %q for %s", r.ErrorDetail, r.ErrorCode)
			}
		})
	}
}

// --resume-id of a session kiro-cli cannot load (recorded from the real
// kiro-cli 3.8.2 by TestRealKiroResumeMissing) is ErrResumeFailed, so the
// scheduler starts a new session on the same copy. The same runError
// without a session to resume, or the message alone without the session's
// ID and the stderr line, stays kiro_error.
func TestRunResumeFailed(t *testing.T) {
	const missing = "sess_00000000-0000-4000-8000-000000000009"
	stderr := readFixture(t, "stderr-resume-missing.txt")
	cases := []struct {
		name    string
		session string
		stderr  []string
		want    string
	}{
		{"recorded", missing, []string{stderr}, ErrResumeFailed},
		{"message names the session", missing, nil, ErrResumeFailed},
		{"stderr only", "sess_00000000-0000-4000-8000-00000000000a", []string{stderr}, ErrResumeFailed},
		{"no session to resume", "", []string{stderr}, ErrKiro},
		{"another init error", "sess_00000000-0000-4000-8000-00000000000a", nil, ErrKiro},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, executor.WorkspacePlain)
			e.script(fakeScript{Stream: "stream-resume-missing.jsonl", Stderr: c.stderr, Exit: 1})
			e.req.SessionID = c.session
			r := e.run().Result
			if r.Outcome != executor.Failed || r.ErrorCode != c.want || r.NeedsOwner != "" {
				t.Fatalf("result %+v; want failed %s", r, c.want)
			}
			if Reason(r.ErrorCode) == "" {
				t.Fatalf("no reason text for %s", r.ErrorCode)
			}
		})
	}
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := readTestdata(name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// A blocked kiro-cli is cancelled, its processes are gone, and the run
// reports cancelled.
func TestRunCancel(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	e.script(fakeScript{Stream: "stream-invalid-model.jsonl", Block: true})
	ctx, cancel := context.WithCancel(context.Background())
	cb := e.callbacks()
	var once bool
	cb.Output = func() {
		if !once {
			once = true
			go func() { time.Sleep(200 * time.Millisecond); cancel() }()
		}
	}
	start := time.Now()
	rep, err := e.exe.RunReport(ctx, e.req, cb)
	if err != nil || rep.Outcome != executor.Cancelled {
		t.Fatalf("%+v, %v", rep.Result, err)
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Fatalf("cancel took %v", d)
	}
}

// errorDetail：类型和原话一行，遮掉像密钥的内容，最多 200 字。
func TestErrorDetail(t *testing.T) {
	d := errorDetail(&runError{ErrorType: "WeirdError", Message: "boom\n token=ghp_abcdefghijklmnopqrstuvwxyz0123456789 " + strings.Repeat("长", 300)})
	if !strings.HasPrefix(d, "WeirdError：boom ") || strings.Contains(d, "ghp_abcdefghijklmnopqrstuvwxyz0123456789") || strings.Contains(d, "\n") || !strings.HasSuffix(d, "…") {
		t.Fatalf("detail %q", d)
	}
	if errorDetail(&runError{Message: "只有原话"}) != "只有原话" || errorDetail(&runError{ErrorType: "X"}) != "X" {
		t.Fatal("partial detail")
	}
}
