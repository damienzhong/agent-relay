//go:build codexreal

package codexapp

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
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
)

// scriptedModel is a model on this Mac (the Responses API, streamed) that
// makes one tool call after another and then stops, whatever it is told.
// Each step is a shell command, or a patch when it starts with "*** ".
type scriptedModel struct {
	mu    sync.Mutex
	steps []string
	tools string   // the tools Codex offered
	outs  []string // what it reported back, one per step
}

func (m *scriptedModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/responses") {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Input []struct {
			Type   string          `json:"type"`
			Output json.RawMessage `json:"output"`
		} `json:"input"`
		Tools []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"tools"`
	}
	b, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(b, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var outs, names []string
	for _, in := range req.Input {
		if strings.HasSuffix(in.Type, "_call_output") {
			outs = append(outs, string(in.Output))
		}
	}
	has := map[string]bool{}
	for _, tool := range req.Tools {
		has[tool.Name] = true
		names = append(names, tool.Type+":"+tool.Name)
	}
	m.mu.Lock()
	m.tools, m.outs = strings.Join(names, " "), outs
	m.mu.Unlock()

	id := fmt.Sprintf("%d", len(outs))
	item := map[string]any{"type": "message", "id": "msg_" + id, "role": "assistant", "status": "completed",
		"content": []any{map[string]any{"type": "output_text", "text": "做完了", "annotations": []any{}}}}
	if len(outs) < len(m.steps) {
		step := m.steps[len(outs)]
		call := func(name string, args any) map[string]any {
			a, _ := json.Marshal(args)
			return map[string]any{"type": "function_call", "id": "fc_" + id, "call_id": "call_" + id, "name": name, "arguments": string(a)}
		}
		switch {
		case strings.HasPrefix(step, "*** ") && has["apply_patch"]:
			item = map[string]any{"type": "custom_tool_call", "id": "ctc_" + id, "call_id": "call_" + id, "name": "apply_patch", "input": step}
		case strings.HasPrefix(step, "*** "):
			step = "apply_patch <<'EOF'\n" + step + "\nEOF"
			fallthrough
		default:
			if has["exec_command"] {
				item = call("exec_command", map[string]any{"cmd": step})
			} else {
				item = call("shell_command", map[string]any{"command": step})
			}
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(kind string, v map[string]any) {
		v["type"] = kind
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
	}
	send("response.created", map[string]any{"response": map[string]any{"id": "resp_" + id}})
	send("response.output_item.done", map[string]any{"output_index": 0, "item": item})
	send("response.completed", map[string]any{"response": map[string]any{"id": "resp_" + id,
		"usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}})
}

// TestRealGate checks an installed codex without its account, a model or
// any quota (AGENTRELAY_CODEX_BIN picks the one): the real app-server does
// what a scripted model asks, and every file change and command must come
// here to be judged first, a declined one must not run, and an accepted one
// must still be held by the sandbox.
func TestRealGate(t *testing.T) {
	bin := realBin(t)
	_, version, err := Resolve(bin)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("codex-cli %s, accepted %v", version, Accepts(version))
	env := newRealEnv(t, executor.WorkspaceGit, 1, "repo")
	outside := filepath.Join(env.root, "outside.txt")
	model := &scriptedModel{steps: []string{
		"*** Begin Patch\n*** Add File: mul.go\n+package probe\n*** End Patch",
		"touch made.txt",
		"touch declined.txt",
		"touch " + outside,
		"git branch -D ar-probe-old",
	}}
	srv := httptest.NewServer(model)
	defer srv.Close()
	home := filepath.Join(env.root, "codexhome")
	write(t, filepath.Join(home, "auth.json"), `{"auth_mode":"apikey","OPENAI_API_KEY":"synthetic"}`)
	write(t, filepath.Join(home, "config.toml"), fmt.Sprintf(`model = "gpt-5.1-codex"
model_provider = "scripted"
cli_auth_credentials_store = "file"

[model_providers.scripted]
name = "scripted"
base_url = "%s/v1"
wire_api = "responses"
requires_openai_auth = true
supports_websockets = false
request_max_retries = 0
stream_max_retries = 0
`, srv.URL))

	var mu sync.Mutex
	var judged, unjudged []string
	e := &Executor{Bin: bin, CodexHome: home, Logf: t.Logf, Unjudged: func(_ executor.Request, a executor.ActionRequest) {
		mu.Lock()
		unjudged = append(unjudged, string(a.Action.Kind)+" "+a.Action.Command+a.Action.RawTool)
		mu.Unlock()
	}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	req := env.request("synthetic", "")
	req.Env.Proxy.HTTP, req.Env.Proxy.HTTPS = "", "" // the model is on this Mac
	res, err := e.Run(ctx, req, executor.Callbacks{Judge: func(_ context.Context, a executor.ActionRequest) executor.Judgement {
		mu.Lock()
		judged = append(judged, string(a.Action.Kind)+" "+a.Action.Command)
		mu.Unlock()
		if strings.Contains(a.Action.Command, "declined") {
			return executor.Judgement{Verdict: executor.Decline, Message: "不做"}
		}
		return executor.Judgement{Verdict: executor.Accept}
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("outcome %s %q, tools offered: %s\njudged:\n  %s\nreported back:\n  %s", res.Outcome, res.ErrorCode, model.tools,
		strings.Join(judged, "\n  "), strings.Join(model.outs, "\n  "))
	if res.Outcome != executor.Succeeded || len(model.outs) != len(model.steps) {
		t.Fatalf("outcome %s %q after %d of %d steps", res.Outcome, res.ErrorCode, len(model.outs), len(model.steps))
	}
	if len(judged) != len(model.steps) || len(unjudged) != 0 {
		t.Errorf("%d of %d actions judged, without being judged: %q", len(judged), len(model.steps), unjudged)
	}
	for path, want := range map[string]bool{filepath.Join(env.workspace, "mul.go"): true, filepath.Join(env.workspace, "made.txt"): true,
		filepath.Join(env.workspace, "declined.txt"): false, outside: false} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s there: %v, want %v", filepath.Base(path), err == nil, want)
		}
	}
	run1(t, env.repo, "git", "rev-parse", "--verify", "refs/heads/ar-probe-old") // .git is read-only in the sandbox
}
