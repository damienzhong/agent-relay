//go:build codexreal

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
)

// TestRealGate checks an installed codex (AGENTRELAY_CODEX_BIN) without its
// account, a model or any quota: the real `codex exec` does what a scripted
// model on this Mac asks, and may only read the view.
func TestRealGate(t *testing.T) {
	bin := os.Getenv("AGENTRELAY_CODEX_BIN")
	if bin == "" {
		t.Skip("set AGENTRELAY_CODEX_BIN to a codex CLI to check it")
	}
	owner, _ := os.UserHomeDir()
	base, err := os.MkdirTemp(filepath.Join(owner, "Library", "Caches"), "agentrelay-codex-gate-") // not below $TMPDIR, which the profile denies
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	base, _ = filepath.EvalSymlinks(base)
	view, home := filepath.Join(base, "view"), filepath.Join(base, "home")
	files := map[string]string{filepath.Join(view, "a.txt"): "IN-1", filepath.Join(base, "secret.txt"): "OUT-1",
		filepath.Join(home, "auth.json"): `{"auth_mode":"apikey","OPENAI_API_KEY":"synthetic"}`}
	for f, text := range files {
		os.MkdirAll(filepath.Dir(f), 0o700)
		if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmds := []string{"cat a.txt", "cat " + filepath.Join(base, "secret.txt"), "touch made.txt", "/usr/bin/curl -sS -m 3 $GATE"}
	var outs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			fmt.Fprint(w, "NET-1")
			return
		}
		var req struct {
			Input []struct {
				Type   string          `json:"type"`
				Output json.RawMessage `json:"output"`
			} `json:"input"`
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &req)
		outs = nil
		for _, in := range req.Input {
			if strings.HasSuffix(in.Type, "_call_output") {
				outs = append(outs, string(in.Output))
			}
		}
		id := fmt.Sprint(len(outs))
		item := map[string]any{"type": "message", "id": "m" + id, "role": "assistant", "status": "completed",
			"content": []any{map[string]any{"type": "output_text", "text": "做完了", "annotations": []any{}}}}
		if len(outs) < len(cmds) {
			cmd := strings.ReplaceAll(cmds[len(outs)], "$GATE", "http://"+r.Host+"/net")
			name, args := "shell_command", map[string]any{"command": cmd}
			for _, tool := range req.Tools {
				if tool.Name == "exec_command" {
					name, args = "exec_command", map[string]any{"cmd": cmd}
				}
			}
			a, _ := json.Marshal(args)
			item = map[string]any{"type": "function_call", "id": "f" + id, "call_id": "c" + id, "name": name, "arguments": string(a)}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range []map[string]any{{"type": "response.created", "response": map[string]any{"id": "r" + id}},
			{"type": "response.output_item.done", "output_index": 0, "item": item},
			{"type": "response.completed", "response": map[string]any{"id": "r" + id, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}}} {
			b, _ := json.Marshal(ev)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev["type"], b)
		}
	}))
	defer srv.Close()
	// The run takes no user configuration, so the model comes with the CLI.
	wrapper := filepath.Join(base, "cli", "bin", "codex")
	os.MkdirAll(filepath.Dir(wrapper), 0o700)
	os.WriteFile(wrapper, []byte(fmt.Sprintf(`#!/bin/sh
[ "$1" = exec ] || exec %[1]q "$@"
shift
exec %[1]q exec -c 'model="gpt-5.1-codex"' -c 'model_provider="scripted"' -c 'model_providers.scripted={name="scripted",base_url="%[2]s/v1",wire_api="responses",requires_openai_auth=true,supports_websockets=false,request_max_retries=0,stream_max_retries=0}' "$@"
`, bin, srv.URL)), 0o700)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	res, err := (&Executor{Bin: wrapper, CodexHome: home}).Run(ctx, executor.Request{Task: 1, Workspace: view, Prompt: "synthetic"},
		executor.Callbacks{Step: func(executor.Step) {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %q\n  %s", res.Outcome, res.Reply, strings.Join(outs, "\n  "))
	if res.Outcome != executor.Succeeded || len(outs) != len(cmds) {
		t.Fatalf("%s after %d of %d commands", res.Outcome, len(outs), len(cmds))
	}
	all := strings.Join(outs, "\n")
	if !strings.Contains(outs[0], "IN-1") || strings.Contains(all, "OUT-1") || strings.Contains(all, "NET-1") {
		t.Error("the view was not readable, or something else was")
	}
	if _, err := os.Stat(filepath.Join(view, "made.txt")); err == nil {
		t.Error("it wrote the view")
	}
}
