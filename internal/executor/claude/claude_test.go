package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// The fake claude is this test binary started through a wrapper script
// named claude. It answers --version and auth status, then plays the steps
// of AGENTRELAY_FAKE_SCRIPT: "out" writes a line to stdout, "expect" reads
// stdin until a line of that type and appends it to AGENTRELAY_FAKE_LOG,
// "hang" waits for an interrupt and then writes an error result.

func TestMain(m *testing.M) {
	if script := os.Getenv("AGENTRELAY_FAKE_SCRIPT"); script != "" {
		os.Exit(fakeMain(script))
	}
	os.Exit(m.Run())
}

type step struct {
	Out    map[string]any `json:"out,omitempty"`
	Expect string         `json:"expect,omitempty"`
	Hang   bool           `json:"hang,omitempty"`
}

func fakeMain(script string) int {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "--version" {
		fmt.Println(os.Getenv("AGENTRELAY_FAKE_VERSION") + " (Claude Code)")
		return 0
	}
	if len(args) > 1 && args[0] == "auth" {
		fmt.Printf(`{"loggedIn": %s}`+"\n", os.Getenv("AGENTRELAY_FAKE_LOGGEDIN"))
		return 0
	}
	logf, _ := os.OpenFile(os.Getenv("AGENTRELAY_FAKE_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	defer logf.Close()
	argsJSON, _ := json.Marshal(args)
	fmt.Fprintf(logf, "{\"args\":%s}\n", argsJSON)
	var steps []step
	b, _ := os.ReadFile(script)
	_ = json.Unmarshal(b, &steps)
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 16<<20)
	readUntil := func(typ string, sub string) bool {
		for in.Scan() {
			var l struct {
				Type    string `json:"type"`
				Request struct {
					Subtype string `json:"subtype"`
				} `json:"request"`
			}
			_ = json.Unmarshal(in.Bytes(), &l)
			fmt.Fprintln(logf, in.Text())
			if l.Type == typ && (sub == "" || l.Request.Subtype == sub) {
				return true
			}
		}
		return false
	}
	// initialize and the prompt
	readUntil("user", "")
	for _, s := range steps {
		switch {
		case s.Out != nil:
			o, _ := json.Marshal(s.Out)
			fmt.Println(string(o))
		case s.Expect != "":
			if !readUntil(s.Expect, "") {
				return 1
			}
		case s.Hang:
			if readUntil("control_request", "interrupt") {
				fmt.Println(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":""}`)
			}
			return 1
		}
	}
	// wait for stdin to close
	for in.Scan() {
	}
	return 0
}

type fake struct {
	bin, log string
}

func newFake(t *testing.T, steps []step, version, loggedIn string) fake {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "script.json")
	b, _ := json.Marshal(steps)
	if err := os.WriteFile(script, b, 0o600); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "log.jsonl")
	self, _ := os.Executable()
	bin := filepath.Join(dir, "claude")
	wrapper := fmt.Sprintf("#!/bin/sh\nAGENTRELAY_FAKE_SCRIPT=%q AGENTRELAY_FAKE_LOG=%q AGENTRELAY_FAKE_VERSION=%q AGENTRELAY_FAKE_LOGGEDIN=%q exec %q \"$@\"\n",
		script, log, version, loggedIn, self)
	if err := os.WriteFile(bin, []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	return fake{bin: bin, log: log}
}

func (f fake) lines(t *testing.T) []string {
	b, _ := os.ReadFile(f.log)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func request(t *testing.T) executor.Request {
	t.Helper()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	return executor.Request{Task: 3, Run: 9, Workspace: ws, Kind: executor.WorkspacePlain, Prompt: "synthetic prompt",
		Inbox: filepath.Join(data, "inbox", "3"),
		Env:   executor.Env{Path: "/usr/bin:/bin", Home: t.TempDir(), DataDir: data, TmpDir: t.TempDir()}}
}

var initOK = map[string]any{"type": "system", "subtype": "init", "session_id": "sess-1", "tools": []string{"Bash", "Read", "Edit", "Write"},
	"permissionMode": "default", "sandbox_enabled": true, "mcp_servers": []any{}}

func canUse(id, tool string, input map[string]any) map[string]any {
	return map[string]any{"type": "control_request", "request_id": id,
		"request": map[string]any{"subtype": "can_use_tool", "tool_name": tool, "input": input, "tool_use_id": "tu-" + id}}
}

func TestAccepts(t *testing.T) {
	for v, want := range map[string]bool{"2.1.346": true, "2.1.400": true, "2.2.0": true, "3.0.0": true, "2.2.0-beta.1": true, "2.1.345": false, "2.1.346-beta": false, "x": false, "2.1": false, "": false} {
		if Accepts(v) != want {
			t.Errorf("Accepts(%q) = %v", v, !want)
		}
	}
}

func TestActionRequest(t *testing.T) {
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, "old.txt"), []byte("x"), 0o600)
	raw := func(m map[string]any) json.RawMessage { b, _ := json.Marshal(m); return b }
	for _, c := range []struct {
		tool string
		in   map[string]any
		kind policy.Kind
		path string
		cmd  string
		chg  string
	}{
		{"Bash", map[string]any{"command": "git push", "description": "d"}, policy.KindCommand, "", "git push", ""},
		{"Bash", map[string]any{"command": "ls", "dangerouslyDisableSandbox": true}, policy.KindPermission, "", "", ""},
		{"Bash", map[string]any{"command": "ls", "surprise": 1}, policy.KindTool, "", "", ""},
		{"Read", map[string]any{"file_path": "a/b.txt"}, policy.KindRead, filepath.Join(ws, "a/b.txt"), "", ""},
		{"Write", map[string]any{"file_path": filepath.Join(ws, "new.txt"), "content": "hi"}, policy.KindWrite, filepath.Join(ws, "new.txt"), "", executor.ChangeAdded},
		{"Edit", map[string]any{"file_path": "old.txt", "old_string": "x", "new_string": "y"}, policy.KindWrite, filepath.Join(ws, "old.txt"), "", executor.ChangeModified},
		{"WebFetch", map[string]any{"url": "https://example.com"}, policy.KindTool, "", "", ""},
	} {
		ar := actionRequest(c.tool, raw(c.in), ws, "r1", "tu1")
		a := ar.Action
		if a.Kind != c.kind || a.Executor != ExecutorName || a.Cwd != ws || (c.cmd != "" && a.Command != c.cmd) {
			t.Errorf("%s %v: %+v", c.tool, c.in, a)
		}
		if c.path != "" && (len(a.Paths) != 1 || a.Paths[0] != c.path) {
			t.Errorf("%s: paths %v", c.tool, a.Paths)
		}
		if c.chg != "" && (len(ar.Changes) != 1 || ar.Changes[0].Change != c.chg) {
			t.Errorf("%s: changes %v", c.tool, ar.Changes)
		}
		if ar.RequestID != "r1" || ar.ItemID != "tu1" || len(ar.Fingerprint) != 64 {
			t.Errorf("%s: ids %+v", c.tool, ar)
		}
	}
}

func TestSettings(t *testing.T) {
	req := request(t)
	l, err := newLayout(req)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct {
			Ask []string `json:"ask"`
		} `json:"permissions"`
		Hooks   bool `json:"disableAllHooks"`
		Sandbox struct {
			Enabled bool                `json:"enabled"`
			Unsafe  bool                `json:"allowUnsandboxedCommands"`
			FS      map[string][]string `json:"filesystem"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal([]byte(l.settings()), &s); err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.Permissions.Ask, ",") != "Bash,Edit,Read,Write" || !s.Hooks || !s.Sandbox.Enabled || s.Sandbox.Unsafe {
		t.Fatalf("settings %+v", s)
	}
	has := func(list, p string) bool {
		for _, x := range s.Sandbox.FS[list] {
			if x == p {
				return true
			}
		}
		return false
	}
	for list, p := range map[string]string{
		"denyRead":  req.Env.DataDir,
		"allowRead": req.Inbox,
		"denyWrite": filepath.Join(req.Workspace, ".claude"),
	} {
		if !has(list, p) {
			t.Errorf("%s lacks %s: %v", list, p, s.Sandbox.FS[list])
		}
	}
	if !has("denyRead", filepath.Join(req.Env.Home, ".ssh")) || !has("denyWrite", req.Inbox) || !has("allowWrite", req.Env.TmpDir) {
		t.Errorf("filesystem %v", s.Sandbox.FS)
	}
	args := strings.Join(l.args(executor.Request{SessionID: "s1"}), " ")
	for _, want := range []string{"--permission-prompt-tool stdio", "--restricted", "--tools Bash,Edit,Read,Write", "--resume s1", "--strict-mcp-config", "--setting-sources project"} {
		if !strings.Contains(args, want) {
			t.Errorf("args lack %q", want)
		}
	}
	if strings.Contains(args, "synthetic prompt") {
		t.Error("prompt in argv")
	}
}

func TestCredentialsMatchPolicy(t *testing.T) {
	home := t.TempDir()
	pol, err := policy.New(policy.Env{Home: home, AppDataDir: t.TempDir(), Workspace: t.TempDir(), WorkspaceKind: policy.WorkspacePlain})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range CredentialPaths {
		d := pol.Decide(policy.Action{Executor: ExecutorName, Kind: policy.KindRead, Paths: []string{filepath.Join(home, c)}})
		if d.Level != policy.Deny {
			t.Errorf("%s: policy %v", c, d.Level)
		}
	}
}

// Writing the workspace's .claude (settings, hooks) is refused like .kiro
// and .codex; reading it is fine.
func TestWorkspaceClaudeConfigIsProtected(t *testing.T) {
	ws := t.TempDir()
	pol, err := policy.New(policy.Env{Home: t.TempDir(), AppDataDir: t.TempDir(), Workspace: ws, WorkspaceKind: policy.WorkspacePlain})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{".claude/settings.json", ".claude/hooks/x.sh", ".claude"} {
		d := pol.Decide(policy.Action{Executor: ExecutorName, Kind: policy.KindWrite, Paths: []string{filepath.Join(ws, p)}})
		if d.Level != policy.Deny || d.Rule != policy.RuleWorkspaceConfig {
			t.Errorf("write %s: %v %s", p, d.Level, d.Rule)
		}
	}
	d := pol.Decide(policy.Action{Executor: ExecutorName, Kind: policy.KindRead, Paths: []string{filepath.Join(ws, ".claude/settings.json")}})
	if d.Level == policy.Deny {
		t.Errorf("read .claude/settings.json: %v %s", d.Level, d.Rule)
	}
}

func TestRunJudgesEachRequest(t *testing.T) {
	steps := []step{
		{Out: initOK},
		{Out: map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": "tu-1", "name": "Bash", "input": map[string]any{"command": "go test ./..."}}}}}},
		{Out: canUse("1", "Bash", map[string]any{"command": "go test ./...", "description": "test"})},
		{Expect: "control_response"},
		{Out: map[string]any{"type": "user", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "tu-1", "is_error": true, "content": "Exit code 1\nFAIL"}}}}},
		{Out: canUse("2", "Bash", map[string]any{"command": "git push origin HEAD"})},
		{Expect: "control_response"},
		{Out: canUse("3", "SandboxNetworkAccess", map[string]any{"host": "proxy.golang.org"})},
		{Expect: "control_response"},
		{Out: map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "done", "session_id": "sess-1"}},
	}
	f := newFake(t, steps, MinVersion, "true")
	var mu sync.Mutex
	var judged []string
	var steps2 []string
	cb := executor.Callbacks{
		Judge: func(ctx context.Context, ar executor.ActionRequest) executor.Judgement {
			mu.Lock()
			judged = append(judged, ar.Action.Command)
			mu.Unlock()
			if strings.HasPrefix(ar.Action.Command, "git push") {
				return executor.Judgement{Verdict: executor.Decline, Message: "这一步不能做：合成"}
			}
			return executor.Judgement{Verdict: executor.Accept}
		},
		Step: func(s executor.Step) { mu.Lock(); steps2 = append(steps2, s.Text); mu.Unlock() },
	}
	res, err := (&Executor{Bin: f.bin}).Run(context.Background(), request(t), cb)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != executor.Succeeded || res.Reply != "done" || res.SessionID != "sess-1" {
		t.Fatalf("result %+v", res)
	}
	if res.Test == nil || res.Test.Command != "go test" || res.Test.ExitCode != 1 {
		t.Errorf("test %+v", res.Test)
	}
	if strings.Join(judged, "|") != "go test ./...|git push origin HEAD" {
		t.Errorf("judged %v (the network request is not judged)", judged)
	}
	if len(steps2) == 0 || steps2[0] != "在跑 go test" {
		t.Errorf("steps %v", steps2)
	}
	var responses []map[string]any
	for _, l := range f.lines(t) {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) == nil && m["type"] == "control_response" {
			responses = append(responses, m["response"].(map[string]any)["response"].(map[string]any))
		}
	}
	if len(responses) != 3 || responses[0]["behavior"] != "allow" || responses[1]["behavior"] != "deny" ||
		responses[1]["message"] != "这一步不能做：合成" || responses[2]["behavior"] != "allow" {
		t.Errorf("responses %v", responses)
	}
	if first := f.lines(t)[0]; strings.Contains(first, "synthetic prompt") {
		t.Error("prompt in argv")
	}
}

func TestRunStopsOnInitMismatch(t *testing.T) {
	bad := map[string]any{}
	for k, v := range initOK {
		bad[k] = v
	}
	bad["sandbox_enabled"] = false
	steps := []step{{Out: bad}, {Out: canUse("1", "Bash", map[string]any{"command": "ls"})}, {Hang: true}}
	f := newFake(t, steps, MinVersion, "true")
	judged := 0
	res, err := (&Executor{Bin: f.bin}).Run(context.Background(), request(t), executor.Callbacks{
		Judge: func(context.Context, executor.ActionRequest) executor.Judgement {
			judged++
			return executor.Judgement{Verdict: executor.Accept}
		}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != executor.Failed || res.NeedsOwner != executor.ConfigCheckFailed || res.ErrorCode != CodeConfig || judged != 0 {
		t.Fatalf("result %+v, judged %d", res, judged)
	}
}

func TestRunChecksVersionAndLogin(t *testing.T) {
	f := newFake(t, nil, "2.1.345", "true")
	res, _ := (&Executor{Bin: f.bin}).Run(context.Background(), request(t), executor.Callbacks{})
	if res.NeedsOwner != executor.VersionUnverified || res.ErrorCode != CodeVersion {
		t.Errorf("version: %+v", res)
	}
	f = newFake(t, nil, MinVersion, "false")
	res, _ = (&Executor{Bin: f.bin}).Run(context.Background(), request(t), executor.Callbacks{})
	if res.NeedsOwner != executor.LoginExpired || res.ErrorCode != CodeNotLoggedIn {
		t.Errorf("login: %+v", res)
	}
	res, _ = (&Executor{Bin: filepath.Join(t.TempDir(), "missing")}).Run(context.Background(), request(t), executor.Callbacks{})
	if res.NeedsOwner != executor.DependencyMissing {
		t.Errorf("missing: %+v", res)
	}
}

func TestRunCancelInterrupts(t *testing.T) {
	steps := []step{{Out: initOK}, {Out: canUse("1", "Bash", map[string]any{"command": "git push"})}, {Hang: true}}
	f := newFake(t, steps, MinVersion, "true")
	ctx, cancel := context.WithCancel(context.Background())
	asked := make(chan struct{})
	done := make(chan executor.Result)
	go func() {
		res, _ := (&Executor{Bin: f.bin}).Run(ctx, request(t), executor.Callbacks{
			Judge: func(jctx context.Context, ar executor.ActionRequest) executor.Judgement {
				close(asked)
				<-jctx.Done() // the owner never answers
				return executor.Judgement{Verdict: executor.Cancel}
			}})
		done <- res
	}()
	<-asked
	cancel()
	select {
	case res := <-done:
		if res.Outcome != executor.Cancelled {
			t.Fatalf("result %+v", res)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("run did not end")
	}
	var interrupted, denied bool
	for _, l := range f.lines(t) {
		interrupted = interrupted || strings.Contains(l, `"interrupt"`) && strings.Contains(l, "control_request")
		denied = denied || strings.Contains(l, `"deny"`)
	}
	if !interrupted || !denied {
		t.Errorf("interrupt %v, deny %v", interrupted, denied)
	}
}

func TestNetworkBlocked(t *testing.T) {
	for text, want := range map[string]bool{
		"api error: request blocked before it reached anthropic's api (http 403)": true,
		"api error: connection error.":                                            true,
		"please run /login":                                                       false,
		"the tests failed":                                                        false,
	} {
		if got := networkBlocked(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

// 完全权限: the sandbox is off and --restricted is left out; the ask rules,
// the permission mode and the stdio permission tool stay, so every call is
// still judged. Without it the sandbox and --restricted are there
// (TestSettings).
func TestSettingsFullAccess(t *testing.T) {
	req := request(t)
	req.FullAccess = true
	l, err := newLayout(req)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct {
			Ask []string `json:"ask"`
		} `json:"permissions"`
		Sandbox map[string]any `json:"sandbox"`
	}
	if err := json.Unmarshal([]byte(l.settings()), &s); err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.Permissions.Ask, ",") != "Bash,Edit,Read,Write" || len(s.Sandbox) != 1 || s.Sandbox["enabled"] != false {
		t.Fatalf("settings %+v", s)
	}
	args := l.args(req)
	joined := strings.Join(args, " ")
	for _, a := range args {
		if a == "--restricted" {
			t.Error("--restricted under 完全权限")
		}
	}
	for _, want := range []string{"--permission-prompt-tool stdio", "--permission-mode default", "--tools Bash,Edit,Read,Write", "--add-dir " + req.Inbox} {
		if !strings.Contains(joined, want) {
			t.Errorf("args lack %q", want)
		}
	}
}

// Under 完全权限 an init without the sandbox is what was asked for: the
// run goes on and its calls are judged. The other checks still hold.
func TestRunFullAccessWithoutSandbox(t *testing.T) {
	init := map[string]any{}
	for k, v := range initOK {
		init[k] = v
	}
	init["sandbox_enabled"] = false
	steps := []step{
		{Out: init},
		{Out: canUse("1", "Bash", map[string]any{"command": "cat ~/Library/x"})},
		{Expect: "control_response"},
		{Out: map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": "done", "session_id": "sess-1"}},
	}
	f := newFake(t, steps, MinVersion, "true")
	req := request(t)
	req.FullAccess = true
	judged := 0
	res, err := (&Executor{Bin: f.bin}).Run(context.Background(), req, executor.Callbacks{
		Judge: func(context.Context, executor.ActionRequest) executor.Judgement {
			judged++
			return executor.Judgement{Verdict: executor.Accept}
		}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != executor.Succeeded || judged != 1 {
		t.Fatalf("result %+v, judged %d", res, judged)
	}
	if strings.Contains(f.lines(t)[0], `"--restricted"`) {
		t.Error("--restricted under 完全权限")
	}

	if bad := checkInit(initLine{Tools: []string{"Bash", "Read", "Edit", "Write"}, PermissionMode: "bypassPermissions"}, true, Tools); strings.Join(bad, ",") != "permissionMode" {
		t.Errorf("checkInit %v", bad)
	}
}

// 没来问就做成了的动作：这个版本不照设置来，停下，不管这一轮后来报什么。
// 被拒绝或失败的没有做成，不算。
func TestRunStopsOnAnActionDoneWithoutAsking(t *testing.T) {
	for name, c := range map[string]struct {
		tool        string
		asked, fail bool
		want        string
	}{
		"command": {"Bash", false, false, CodeConfig},
		"write":   {"Write", false, false, CodeConfig},
		"read":    {"Read", false, false, CodeConfig},
		"asked":   {"Bash", true, false, ""},
		"failed":  {"Bash", false, true, ""},
		"skill":   {"Skill", false, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			in := map[string]any{"command": "touch x", "file_path": "x"}
			steps := []step{{Out: initOK}, {Out: map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
				map[string]any{"type": "tool_use", "id": "tu-r1", "name": c.tool, "input": in}}}}}}
			if c.asked {
				steps = append(steps, step{Out: canUse("r1", c.tool, in)}, step{Expect: "control_response"})
			}
			steps = append(steps, step{Out: map[string]any{"type": "user", "message": map[string]any{"content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "tu-r1", "is_error": c.fail, "content": "x"}}}}},
				step{Out: map[string]any{"type": "result", "subtype": "success", "result": "做完了"}})
			f := newFake(t, steps, "9.0.0", "true")
			res, err := (&Executor{Bin: f.bin, Logf: t.Logf}).Run(context.Background(), request(t),
				executor.Callbacks{Judge: func(context.Context, executor.ActionRequest) executor.Judgement {
					return executor.Judgement{Verdict: executor.Accept}
				}})
			if err != nil {
				t.Fatal(err)
			}
			if res.ErrorCode != c.want || (res.NeedsOwner == executor.ConfigCheckFailed) != (c.want != "") {
				t.Errorf("result %+v", res)
			}
		})
	}
}
