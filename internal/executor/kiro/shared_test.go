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

// kiro-cli writes its model into the session it continues; the IDE's is
// put back afterwards, so the IDE goes on with the model chosen there.
func TestRestoreModel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.json")
	writeJSON(t, path, map[string]any{"id": "s", "modelId": "claude-opus-5.5", "contextSnapshotModelDisplay": map[string]any{"modelId": "claude-opus-5.5"}, "title": "t"})
	m, ok := readModel(dir)
	if !ok || m.ID != "claude-opus-5.5" {
		t.Fatalf("read %+v %v", m, ok)
	}
	writeJSON(t, path, map[string]any{"id": "s", "modelId": "auto", "status": "idle", "title": "t"})
	restoreModel(dir, m)
	var got map[string]any
	b, _ := os.ReadFile(path)
	_ = json.Unmarshal(b, &got)
	if got["modelId"] != "claude-opus-5.5" || got["title"] != "t" || got["contextSnapshotModelDisplay"] == nil {
		t.Fatalf("restored %v", got)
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
