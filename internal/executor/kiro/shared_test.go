package kiro

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
)

// writeJSON writes v to path, making its directory.
func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// 「和 IDE 一样」 shares the owner's ~/.kiro: the run's KIRO_HOME is IDEHome,
// whose session directories link the owner's and whose mcp.json links
// the owner's; the agent gets includeMcpJson and an "@server" tool for each
// server the owner did not disable. 严格模式 keeps the dedicated KiroHome.
func TestLooseSharesTheOwnersKiro(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	ide := filepath.Join(e.appData, "kiro-home-ide")
	e.exe.IDEHome = ide
	owner := filepath.Join(e.home, ".kiro")
	writeJSON(t, filepath.Join(owner, "settings", "mcp.json"), map[string]any{"mcpServers": map[string]any{
		"pencil": map[string]any{"command": "/bin/true"}, "off": map[string]any{"command": "/bin/true", "disabled": true}}})
	e.req.Loose = true
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	// The fake kiro-cli reads its script from the KIRO_HOME it runs with.
	b0, _ := os.ReadFile(filepath.Join(e.kiroHome, "fake.json"))
	if err := os.MkdirAll(ide, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ide, "fake.json"), b0, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := e.run().Result; r.Outcome != executor.Succeeded {
		t.Fatalf("result %+v", r)
	}
	for _, d := range sharedDirs {
		if got, err := os.Readlink(filepath.Join(ide, d)); err != nil || got != filepath.Join(owner, d) {
			t.Errorf("%s -> %q %v", d, got, err)
		}
	}
	if got, err := os.Readlink(filepath.Join(ide, "settings", "mcp.json")); err != nil || got != filepath.Join(owner, "settings", "mcp.json") {
		t.Errorf("mcp.json -> %q %v", got, err)
	}
	b, err := os.ReadFile(AgentFile(ide, 1))
	if err != nil {
		t.Fatal(err)
	}
	var a agentConfig
	_ = json.Unmarshal(b, &a)
	if !a.IncludeMCPJSON || strings.Join(a.Tools, ",") != "read,write,shell,@pencil" || len(a.Hooks) != 1 {
		t.Fatalf("agent %+v", a)
	}
	if _, err := os.Stat(AgentFile(e.kiroHome, 1)); err == nil {
		t.Fatal("the agent went into the dedicated KIRO_HOME")
	}
	if _, err := os.Lstat(filepath.Join(owner, "settings", "sandbox.json")); err == nil {
		t.Fatal("the owner's settings were written")
	}
	// 严格模式: the dedicated home, no MCP servers.
	e.req.Loose = false
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	if r := e.run().Result; r.Outcome != executor.Succeeded {
		t.Fatalf("strict result %+v", r)
	}
	if a := readAgent(t, e); a.IncludeMCPJSON || len(a.Tools) != 3 {
		t.Fatalf("strict agent %+v", a)
	}
}

func TestMCPServers(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	writeJSON(t, a, map[string]any{"mcpServers": map[string]any{"pencil": map[string]any{}, "x y": map[string]any{}}})
	writeJSON(t, b, map[string]any{"mcpServers": map[string]any{"git": map[string]any{}, "pencil": map[string]any{}}})
	if got := strings.Join(mcpServers(a, b, filepath.Join(dir, "none.json")), ","); got != "git,pencil" {
		t.Fatalf("servers %q", got)
	}
}

// A session the Kiro IDE holds is taken over as kiro-bridge did: once it is
// idle, the IDE's lease is removed and the IDE is given time to let go;
// another program's lease, or the IDE taking it back, refuses the run.
func TestTakeover(t *testing.T) {
	takeoverWait, idleWait, idlePoll = 50*time.Millisecond, 200*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { takeoverWait, idleWait, idlePoll = 35*time.Second, 90*time.Second, 3*time.Second })
	home := t.TempDir()
	id := "sess_11111111-2222-3333-4444-555555555555"
	dir := filepath.Join(home, "sessions", "abc", id)
	writeJSON(t, filepath.Join(dir, "session.json"), map[string]any{"id": id, "status": "idle"})
	leaseFile := filepath.Join(home, "session-leases", id+".lease")
	ctx := context.Background()
	if got := takeover(ctx, home, id, nil); got != "" {
		t.Fatalf("free session: %q", got)
	}
	writeJSON(t, leaseFile, map[string]any{"pid": os.Getpid(), "clientName": ideClient})
	waited := false
	if got := takeover(ctx, home, id, func() { waited = true }); got != "" || !waited {
		t.Fatalf("idle IDE session: %q waited %v", got, waited)
	}
	if _, err := os.Stat(leaseFile); err == nil {
		t.Fatal("the IDE's lease is still there")
	}
	// Running in the IDE the whole time: not taken.
	writeJSON(t, leaseFile, map[string]any{"pid": os.Getpid(), "clientName": ideClient})
	writeJSON(t, filepath.Join(dir, "session.json"), map[string]any{"id": id, "status": "in_progress"})
	if got := takeover(ctx, home, id, nil); got != ErrSessionInIDE {
		t.Fatalf("running session: %q", got)
	}
	// Another program: not taken. A dead holder: free.
	writeJSON(t, filepath.Join(dir, "session.json"), map[string]any{"id": id, "status": "idle"})
	writeJSON(t, leaseFile, map[string]any{"pid": os.Getpid(), "clientName": "Kiro CLI (non-interactive)"})
	if got := takeover(ctx, home, id, nil); got != ErrSessionInIDE {
		t.Fatalf("other program: %q", got)
	}
	writeJSON(t, leaseFile, map[string]any{"pid": 999999, "clientName": ideClient})
	if got := takeover(ctx, home, id, nil); got != "" {
		t.Fatalf("dead holder: %q", got)
	}
}

// kiro-cli writes its own settings into the session it continues (its
// agent, the phone's model and effort, switches it adds); the IDE's are
// put back afterwards, so the IDE goes on as it was set there. What the
// run changed otherwise (the title, the status) stays. A session made on
// the phone only gets the IDE's agent mode; one the IDE runs again is
// left alone.
func TestRestoreSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.json")
	read := func() map[string]any {
		var got map[string]any
		b, _ := os.ReadFile(path)
		_ = json.Unmarshal(b, &got)
		return got
	}
	writeJSON(t, path, map[string]any{"id": "s", "modelId": "claude-opus-5.5", "contextSnapshotModelDisplay": map[string]any{"modelId": "claude-opus-5.5"},
		"agentMode": "vibe", "effortLevel": "high", "modelNamedBy": map[string]any{"modelId": "claude-opus-5.5", "by": "client"}, "title": "t"})
	st, ok := readSettings(dir)
	if !ok || string(st["modelId"]) != `"claude-opus-5.5"` {
		t.Fatalf("read %v %v", st, ok)
	}
	writeJSON(t, path, map[string]any{"id": "s", "modelId": "claude-haiku-5.5", "agentMode": "agentrelay-2", "effortLevel": "low",
		"modelNamedBy": map[string]any{"modelId": "claude-haiku-5.5", "by": "client"}, "autoMoveToBackground": true, "status": "idle", "title": "t2"})
	restoreSettings(dir, st)
	got := read()
	if got["modelId"] != "claude-opus-5.5" || got["agentMode"] != "vibe" || got["effortLevel"] != "high" || got["contextSnapshotModelDisplay"] == nil ||
		got["modelNamedBy"].(map[string]any)["modelId"] != "claude-opus-5.5" || got["autoMoveToBackground"] != nil || got["title"] != "t2" || got["status"] != "idle" {
		t.Fatalf("restored %v", got)
	}
	// Made on the phone: only the agent mode.
	writeJSON(t, path, map[string]any{"id": "s", "modelId": "claude-sonnet-5.5", "agentMode": "agentrelay-1", "effortLevel": "medium", "status": "idle"})
	restoreSettings(dir, nil)
	if got := read(); got["agentMode"] != "vibe" || got["modelId"] != "claude-sonnet-5.5" || got["effortLevel"] != "medium" {
		t.Fatalf("a phone session %v", got)
	}
	// The IDE runs it again: left as it is.
	writeJSON(t, path, map[string]any{"id": "s", "agentMode": "agentrelay-1", "effortLevel": "low", "status": "in_progress"})
	restoreSettings(dir, st)
	if got := read(); got["agentMode"] != "agentrelay-1" || got["effortLevel"] != "low" {
		t.Fatalf("a running session was changed %v", got)
	}
}

// A task started under the other mode is continued, not started over: its
// session is copied into the home the run uses.
func TestCarrySession(t *testing.T) {
	from, home := t.TempDir(), t.TempDir()
	id := "sess_aaaa"
	writeJSON(t, filepath.Join(from, "sessions", "x", id, "session.json"), map[string]any{"id": id})
	carrySession(home, from, "/work/app", id)
	if sessionDir(home, id) != filepath.Join(home, "sessions", hashDir("/work/app"), id) {
		t.Fatalf("not carried: %q", sessionDir(home, id))
	}
}

func TestSessionHeldElsewhereIsSessionInIDE(t *testing.T) {
	if got := errorCode(&runError{Stage: "prompt", ErrorType: "SessionHeldElsewhereError"}); got != ErrSessionInIDE {
		t.Fatalf("code %q", got)
	}
}

// 「和 IDE 一样」 uses the owner's steering and skills themselves: KIRO_HOME's
// steering and skills link them (a skill that is itself a link is reached
// through it, and there is no size limit), and an earlier sync's copy is
// replaced. 严格模式 keeps its own copy, without the linked skill.
func TestLooseSharesSteeringAndSkills(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	ide := filepath.Join(e.appData, "kiro-home-ide")
	e.exe.IDEHome = ide
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(e.steering, "reply-language.md"), "一律用中文回复")
	write(filepath.Join(e.skills, "own", "SKILL.md"), "own skill")
	other := filepath.Join(e.home, "elsewhere", "lark-doc")
	write(filepath.Join(other, "SKILL.md"), "linked skill")
	if err := os.Symlink(other, filepath.Join(e.skills, "lark-doc")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(ide, "steering", "stale.md"), "an earlier sync's copy")
	e.req.Loose = true
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	b0, _ := os.ReadFile(filepath.Join(e.kiroHome, "fake.json"))
	if err := os.WriteFile(filepath.Join(ide, "fake.json"), b0, 0o600); err != nil {
		t.Fatal(err)
	}
	rep := e.run()
	if rep.Result.Outcome != executor.Succeeded || rep.SyncNote != "" {
		t.Fatalf("result %+v note %q", rep.Result, rep.SyncNote)
	}
	for name, src := range map[string]string{"steering": e.steering, "skills": e.skills} {
		if got, err := os.Readlink(filepath.Join(ide, name)); err != nil || got != src {
			t.Errorf("%s -> %q %v", name, got, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(ide, "skills", "lark-doc", "SKILL.md")); err != nil || string(b) != "linked skill" {
		t.Errorf("linked skill: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(e.steering, "stale.md")); err == nil {
		t.Error("the old copy went into the owner's steering")
	}
	// 严格模式: its own copy, regular files only.
	e.req.Loose = false
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	if r := e.run().Result; r.Outcome != executor.Succeeded {
		t.Fatalf("strict result %+v", r)
	}
	if fi, err := os.Lstat(filepath.Join(e.kiroHome, "steering")); err != nil || !fi.IsDir() {
		t.Fatalf("strict steering %v %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(e.kiroHome, "skills", "lark-doc")); err == nil {
		t.Error("strict mode followed the linked skill")
	}
}

// The IDE's lease a takeover removed goes back when kiro-cli never ran (a
// stop during the wait): written as it was, only while nobody holds the
// session and the IDE runs.
func TestTakeoverGivesBack(t *testing.T) {
	takeoverWait, idleWait, idlePoll = 5*time.Second, 200*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { takeoverWait, idleWait, idlePoll = 35*time.Second, 90*time.Second, 3*time.Second })
	home := t.TempDir()
	id := "sess_11111111-2222-3333-4444-666666666666"
	dir := filepath.Join(home, "sessions", "abc", id)
	writeJSON(t, filepath.Join(dir, "session.json"), map[string]any{"id": id, "status": "idle"})
	leaseFile := filepath.Join(home, "session-leases", id+".lease")
	writeJSON(t, leaseFile, map[string]any{"pid": os.Getpid(), "clientName": ideClient})
	before, _ := os.ReadFile(leaseFile)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for {
			if _, err := os.Stat(leaseFile); err != nil {
				cancel() // stopped while waiting for the IDE to let go
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	code, back := takeoverBack(ctx, home, id, nil)
	if code != ErrSessionInIDE || back == nil {
		t.Fatalf("cancelled takeover: %q %v", code, back)
	}
	if !back.give() {
		t.Fatal("not given back")
	}
	if after, _ := os.ReadFile(leaseFile); string(after) != string(before) || holder(home, id) != ideClient {
		t.Fatalf("lease after giving back: %s", after)
	}
	// Someone holds it now: not overwritten.
	if back.give() {
		t.Fatal("given back over a lease")
	}
	// The IDE is gone: nothing to give back to.
	os.Remove(leaseFile)
	gone := &handback{file: leaseFile, lease: before, pid: 999999}
	if gone.give() {
		t.Fatal("given back to a dead IDE")
	}
	var none *handback
	if none.give() {
		t.Fatal("nil handback")
	}
}

// ModelCheck (AI team dispatches): a model the account cannot use stops the
// run before the IDE's session is touched (E0: otherwise an empty failed
// turn and the status failed), and the list is read with the run's proxy.
func TestModelCheckBeforeTakeover(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	ide := filepath.Join(e.appData, "kiro-home-ide")
	e.exe.IDEHome = ide
	owner := filepath.Join(e.home, ".kiro")
	id := "sess_11111111-2222-3333-4444-777777777777"
	sess := filepath.Join(owner, "sessions", hashDir(e.ws), id)
	writeJSON(t, filepath.Join(sess, "session.json"), map[string]any{"id": id, "status": "idle", "modelId": "ide-model"})
	leaseFile := filepath.Join(owner, "session-leases", id+".lease")
	writeJSON(t, leaseFile, map[string]any{"pid": os.Getpid(), "clientName": ideClient})
	e.req.Loose, e.req.ModelCheck, e.req.SessionID, e.req.Model = true, true, id, "claude-sonnet-4.5"
	e.req.Env.Proxy.HTTPS = "127.0.0.1:7890"
	for _, home := range []string{e.kiroHome, ide} {
		os.MkdirAll(home, 0o700)
		e.script(fakeScript{Stream: "stream-success.jsonl", Models: []string{"auto", "deepseek-v3"}})
		if home == ide {
			b, _ := os.ReadFile(filepath.Join(e.kiroHome, "fake.json"))
			os.WriteFile(filepath.Join(ide, "fake.json"), b, 0o600)
		}
	}
	r := e.run().Result
	if r.Outcome != executor.Failed || r.ErrorCode != ErrInvalidModel || r.TookFromIDE {
		t.Fatalf("result %+v", r)
	}
	if holder(owner, id) != ideClient {
		t.Fatal("the IDE's lease was touched")
	}
	var listed bool
	for _, rec := range readRecords(t, e.log) {
		if len(rec.Args) > 1 && rec.Args[1] == "--list-models" {
			listed = true
			if !strings.Contains(strings.Join(rec.Env, "\n"), "HTTPS_PROXY=http://127.0.0.1:7890") {
				t.Fatalf("model list without the proxy: %v", rec.Env)
			}
		}
		if len(rec.Args) > 0 && rec.Args[0] == "chat" && rec.Prompt != "" {
			t.Fatal("kiro-cli ran the prompt")
		}
	}
	if !listed {
		t.Fatal("the model list was not read")
	}
	// The list cannot be read (the proxy is down): nothing starts either.
	e.script(fakeScript{Stream: "stream-success.jsonl", ModelsExit: 1})
	if r := e.run().Result; r.ErrorCode != ErrModelList || holder(owner, id) != ideClient {
		t.Fatalf("list failed: %+v", r)
	}
}
