package idesessions

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
)

const fakeScript = `{
 "initialize": {"userAgent": "fake"},
 "thread/list": {"data": [
   {"id": "t-1", "name": null, "preview": "第一条", "cwd": "/w/a", "updatedAt": 1765090000, "ephemeral": false, "parentThreadId": null},
   {"id": "t-2", "name": "命名的", "preview": "x", "cwd": "/w/b/", "updatedAt": 1765000000, "ephemeral": false, "parentThreadId": null},
   {"id": "t-3", "name": "子线程", "preview": "x", "cwd": "/w/a", "updatedAt": 1765090001, "ephemeral": false, "parentThreadId": "t-1"},
   {"id": "t-4", "name": "临时", "preview": "x", "cwd": "/w/a", "updatedAt": 1765090002, "ephemeral": true, "parentThreadId": null}
 ], "nextCursor": null, "backwardsCursor": null},
 "thread/fork": {"thread": {"id": "t-fork", "forkedFromId": "t-1"}, "cwd": "/somewhere"},
 "thread/delete": {},
 "config/read": {"config": {"model": "gpt-b", "model_reasoning_effort": null}},
 "model/list": {"data": [
   {"id": "gpt-a", "model": "gpt-a", "displayName": "GPT-A", "hidden": false, "isDefault": true, "defaultReasoningEffort": "low",
    "supportedReasoningEfforts": [{"reasoningEffort": "low", "description": "Fast"}]},
   {"id": "gpt-b", "model": "gpt-b", "displayName": "GPT-B", "hidden": false, "isDefault": false, "defaultReasoningEffort": "high",
    "supportedReasoningEfforts": [{"reasoningEffort": "high", "description": "Deep"}]}
 ], "nextCursor": null},
 "thread/turns/list": {"data": [
   {"items": [{"type": "userMessage", "content": [{"type": "text", "text": "新问", "text_elements": []}]},
              {"type": "commandExecution", "command": "ls", "aggregatedOutput": "TOOL-OUTPUT"},
              {"type": "agentMessage", "text": "新答"}]},
   {"items": [{"type": "userMessage", "content": [{"type": "text", "text": "旧问", "text_elements": []}]},
              {"type": "agentMessage", "text": "旧答"}]}
 ], "nextCursor": null, "backwardsCursor": null}
}`

// The real AppServer client against a fake codex (this test binary):
// version gate, initialize handshake, the request shapes of thread/list,
// thread/fork, thread/delete and thread/turns/list from codex-cli
// 0.174.0's generate-ts, server requests refused, notifications skipped.
func TestAppServerRequests(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "fake.json"), []byte(fakeScript), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &AppServer{Bin: bin, CodexHome: home, Env: executor.Env{Path: "/usr/bin:/bin", Home: t.TempDir(), TmpDir: t.TempDir()},
		Dir: t.TempDir(), Timeout: 30 * time.Second}
	ctx := context.Background()

	threads, err := a.List(ctx, []string{"/w/a", "/w/b"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Thread{
		{ID: "t-1", Preview: "第一条", Cwd: "/w/a", Updated: time.Unix(1765090000, 0)},
		{ID: "t-2", Name: "命名的", Preview: "x", Cwd: "/w/b", Updated: time.Unix(1765000000, 0)},
	}
	if !reflect.DeepEqual(threads, want) {
		t.Fatalf("List %+v", threads)
	}
	fork, err := a.Fork(ctx, "t-1", "/app/ide-import")
	if err != nil || fork != "t-fork" {
		t.Fatalf("Fork %q %v", fork, err)
	}
	if err := a.Delete(ctx, "t-fork"); err != nil {
		t.Fatal(err)
	}
	models, err := a.Models(ctx)
	if err != nil || len(models) != 2 || models[0].Default || !models[1].Default || !models[1].Takes("high") {
		t.Fatalf("Models %+v %v: the owner's configured model is the default", models, err)
	}
	turns, err := a.Turns(ctx, "t-1", 3)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Turn{{User: "旧问", Assistant: "旧答", Last: "旧答"}, {User: "新问", Assistant: "新答", Last: "新答"}}; !reflect.DeepEqual(turns, want) {
		t.Fatalf("Turns %+v", turns)
	}
	// An error answer is reported.
	if err := os.WriteFile(filepath.Join(home, "fake.json"), []byte(`{"initialize": {}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(ctx, "t-missing"); err == nil || !strings.Contains(err.Error(), "unknown method") {
		t.Fatalf("an app-server error answer: %v", err)
	}

	// What the fake received, process by process.
	f, err := os.Open(filepath.Join(home, "requests.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var methods []string
	params := map[string]map[string]any{}
	refused := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
			Error  *rpcError       `json:"error"`
		}
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("line %q: %v", sc.Text(), err)
		}
		switch {
		case m.Method != "":
			methods = append(methods, m.Method)
			if params[m.Method] == nil {
				params[m.Method] = m.Params
			}
		case m.Error != nil && string(m.ID) == `"srv-1"` && m.Error.Code == -32601:
			refused++
		}
	}
	if got := strings.Join(methods[:16], " "); got != "initialize initialized thread/list initialize initialized thread/fork "+
		"initialize initialized thread/delete initialize initialized config/read model/list initialize initialized thread/turns/list" {
		t.Fatalf("methods: %s", got)
	}
	if refused != 1 {
		t.Fatalf("server requests refused: %d", refused)
	}
	check := func(method string, want map[string]any) {
		t.Helper()
		b1, _ := json.Marshal(params[method])
		b2, _ := json.Marshal(want)
		if string(b1) != string(b2) {
			t.Errorf("%s params %s, want %s", method, b1, b2)
		}
	}
	check("thread/list", map[string]any{"archived": false, "cwd": []string{"/w/a", "/w/b"}, "limit": listLimit,
		"sortDirection": "desc", "sortKey": "updated_at", "sourceKinds": listSources})
	check("thread/fork", map[string]any{"cwd": "/app/ide-import", "ephemeral": false, "excludeTurns": true, "threadId": "t-1"})
	check("thread/delete", map[string]any{"threadId": "t-fork"})
	check("thread/turns/list", map[string]any{"itemsView": "full", "limit": 3, "sortDirection": "desc", "threadId": "t-1"})
	check("initialize", map[string]any{"capabilities": map[string]any{"experimentalApi": false, "requestAttestation": false},
		"clientInfo": map[string]any{"name": "agentrelay", "title": "AgentRelay", "version": "1"}})
}

// A codex that is too old is never started as app-server.
func TestAppServerRefusesOldVersion(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n[ \"$1\" = --version ] && echo 'codex-cli 0.173.0' && exit 0\ntouch \""+dir+"/started\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := &AppServer{Bin: bin, CodexHome: dir, Dir: dir}
	if _, err := a.List(context.Background(), []string{"/w"}); err == nil || !strings.Contains(err.Error(), "0.173.0") {
		t.Fatalf("List with codex-cli 0.173.0: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "started")); !os.IsNotExist(err) {
		t.Fatal("app-server was started")
	}
}
