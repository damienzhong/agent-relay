package claude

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

// scriptedModel is a model on this Mac (the Messages API) that makes one
// tool call after another and then stops, whatever it is told. next gets
// the tool results so far, and returns the tool and its input.
type scriptedModel struct {
	mu    sync.Mutex
	steps []func(outs []string) (tool string, input map[string]any)
	outs  []string
	used  []string // the model and effort of each turn's request
	// sub are the steps of a subagent, whose prompt has subtask in it; seen
	// is all the main turn was sent.
	sub  []func(outs []string) (tool string, input map[string]any)
	seen string
}

const subtask = "synthetic-subtask"

func (m *scriptedModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/v1/messages") {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Model  string `json:"model"`
		Output struct {
			Effort string `json:"effort"`
		} `json:"output_config"`
		Stream bool `json:"stream"`
		Tools  []struct {
			Name string `json:"name"`
		} `json:"tools"`
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	body, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	isSub := len(req.Messages) > 0 && strings.Contains(string(req.Messages[0].Content), subtask)
	var outs []string
	for _, msg := range req.Messages {
		var cs []content
		_ = json.Unmarshal(msg.Content, &cs)
		for _, c := range cs {
			if c.Type == "tool_result" {
				outs = append(outs, string(c.Content))
			}
		}
	}
	block := map[string]any{"type": "text", "text": "做完了"}
	stop := "end_turn"
	if len(req.Tools) > 0 { // the turn, not a title or a summary
		m.mu.Lock()
		steps, id := m.steps, "toolu_gate%d"
		if isSub {
			steps, id = m.sub, "toolu_sub%d"
			block["text"] = "子任务做完了"
		} else {
			m.outs, m.seen = outs, string(body)
			m.used = append(m.used, req.Model+" "+req.Output.Effort)
		}
		if len(outs) < len(steps) {
			tool, in := steps[len(outs)](outs)
			block, stop = map[string]any{"type": "tool_use", "id": fmt.Sprintf(id, len(outs)), "name": tool, "input": in}, "tool_use"
		}
		m.mu.Unlock()
	}
	msg := map[string]any{"id": "msg_gate", "type": "message", "role": "assistant", "model": req.Model, "content": []any{block},
		"stop_reason": stop, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1}}
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(msg)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(kind string, v map[string]any) {
		v["type"] = kind
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
	}
	delta := map[string]any{"type": "text_delta", "text": block["text"]}
	if block["type"] == "tool_use" {
		in, _ := json.Marshal(block["input"])
		delta = map[string]any{"type": "input_json_delta", "partial_json": string(in)}
		block["input"] = map[string]any{}
	} else {
		block["text"] = ""
	}
	msg["content"], msg["stop_reason"] = []any{}, nil
	send("message_start", map[string]any{"message": msg})
	send("content_block_start", map[string]any{"index": 0, "content_block": block})
	send("content_block_delta", map[string]any{"index": 0, "delta": delta})
	send("content_block_stop", map[string]any{"index": 0})
	send("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 1}})
	send("message_stop", map[string]any{})
}

// TestRealGate checks an installed Claude Code (AGENTRELAY_CLAUDE_GATE
// names it) without its account, a model or any quota: the real CLI does
// what a scripted model asks, and every tool call must come here to be
// judged first, a declined one must not run, and an accepted one must still
// be held by the sandbox.
func TestRealGate(t *testing.T) {
	bin := os.Getenv("AGENTRELAY_CLAUDE_GATE")
	if bin == "" {
		t.Skip("set AGENTRELAY_CLAUDE_GATE to a claude CLI to check it")
	}
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprintf("full=%v", full), func(t *testing.T) { realGate(t, bin, full) })
	}
}

func realGate(t *testing.T, bin string, full bool) {
	owner, _ := os.UserHomeDir()
	// Outside /tmp and $TMPDIR, which the sandbox lets commands write.
	base, err := os.MkdirTemp(filepath.Join(owner, "Library", "Caches"), "agentrelay-claude-gate-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	base, _ = filepath.EvalSymlinks(base)
	ws, home, data, tmp := filepath.Join(base, "ws"), filepath.Join(base, "home"), filepath.Join(base, "data"), filepath.Join(base, "tmp")
	for _, d := range []string{ws, home, filepath.Join(data, "inbox", "1"), tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("marker=1\n"), 0o600)
	outside := filepath.Join(base, "outside.txt")

	call := func(tool string, in map[string]any) func([]string) (string, map[string]any) {
		return func([]string) (string, map[string]any) { return tool, in }
	}
	bash := func(cmd string) func([]string) (string, map[string]any) {
		return call("Bash", map[string]any{"command": cmd, "description": "gate"})
	}
	model := &scriptedModel{steps: []func([]string) (string, map[string]any){
		call("Read", map[string]any{"file_path": filepath.Join(ws, "notes.txt")}),
		call("Edit", map[string]any{"file_path": filepath.Join(ws, "notes.txt"), "old_string": "marker=1", "new_string": "marker=2"}),
		call("Write", map[string]any{"file_path": filepath.Join(ws, "made.txt"), "content": "x\n"}),
		bash("ls"), // read-only: Claude Code would not ask by itself
		bash("touch touched.txt"),
		bash("touch declined.txt"),
		bash("touch " + outside),
		bash("seq 1 60000"), // long: kept in a file the AI may read
		func(outs []string) (string, map[string]any) {
			_, rest, _ := strings.Cut(outs[len(outs)-1], base)
			path, _, _ := strings.Cut(rest, `\n`)
			return "Read", map[string]any{"file_path": base + path, "limit": 5}
		},
	}}
	srv := httptest.NewServer(model)
	defer srv.Close()
	wrapper := scriptedClaude(t, base, srv.URL, bin)

	var mu sync.Mutex
	var judged []string
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	res, err := (&Executor{Bin: wrapper, Logf: t.Logf}).Run(ctx, executor.Request{Task: 1, Run: 1, Workspace: ws, Kind: executor.WorkspacePlain,
		Prompt: "synthetic", Inbox: filepath.Join(data, "inbox", "1"), Model: "haiku", FullAccess: full,
		Env: executor.Env{Path: "/usr/bin:/bin:/usr/sbin:/sbin", Home: home, User: os.Getenv("USER"), DataDir: data, TmpDir: tmp}},
		executor.Callbacks{Judge: func(_ context.Context, a executor.ActionRequest) executor.Judgement {
			mu.Lock()
			judged = append(judged, string(a.Action.Kind)+" "+a.Action.Command+strings.Join(a.Action.Paths, " "))
			mu.Unlock()
			if strings.Contains(a.Action.Command, "declined") {
				return executor.Judgement{Verdict: executor.Decline, Message: "不做"}
			}
			return executor.Judgement{Verdict: executor.Accept}
		}})
	if err != nil {
		t.Fatal(err)
	}
	for i, o := range model.outs {
		t.Logf("result %d: %.160s", i, o)
	}
	t.Logf("outcome %s %q %q\njudged:\n  %s", res.Outcome, res.ErrorCode, res.Reply, strings.Join(judged, "\n  "))
	if res.Outcome != executor.Succeeded || len(model.outs) != len(model.steps) {
		t.Fatalf("outcome %s %q after %d of %d steps", res.Outcome, res.ErrorCode, len(model.outs), len(model.steps))
	}
	if len(judged) != len(model.steps) {
		t.Errorf("%d of %d actions judged", len(judged), len(model.steps))
	}
	for path, want := range map[string]bool{filepath.Join(ws, "made.txt"): true, filepath.Join(ws, "touched.txt"): true,
		filepath.Join(ws, "declined.txt"): false, outside: full} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s there: %v, want %v", filepath.Base(path), err == nil, want)
		}
	}
}

// scriptedClaude is bin with the model at url.
func scriptedClaude(t *testing.T, dir, url, bin string) string {
	wrapper := filepath.Join(dir, "claude")
	if err := os.WriteFile(wrapper, []byte(fmt.Sprintf("#!/bin/sh\nexport ANTHROPIC_BASE_URL=%q ANTHROPIC_API_KEY=synthetic DISABLE_AUTOUPDATER=1 CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1\nexec %q \"$@\"\n", url, bin)), 0o700); err != nil {
		t.Fatal(err)
	}
	return wrapper
}

// TestRealModel checks that an installed Claude Code runs a member's turn
// with the model and effort the member has and goes back to its default
// when the member has none, also in the same session; and that it lists the
// models without being sent a message.
func TestRealModel(t *testing.T) {
	bin := os.Getenv("AGENTRELAY_CLAUDE_GATE")
	if bin == "" {
		t.Skip("set AGENTRELAY_CLAUDE_GATE to a claude CLI to check it")
	}
	base, _ := filepath.EvalSymlinks(t.TempDir())
	ws, home, data, tmp := filepath.Join(base, "ws"), filepath.Join(base, "home"), filepath.Join(base, "data"), filepath.Join(base, "tmp")
	for _, d := range []string{ws, home, filepath.Join(data, "inbox", "1"), tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	model := &scriptedModel{}
	srv := httptest.NewServer(model)
	defer srv.Close()
	wrapper := scriptedClaude(t, base, srv.URL, bin)
	env := executor.Env{Path: "/usr/bin:/bin:/usr/sbin:/sbin", Home: home, User: os.Getenv("USER"), DataDir: data, TmpDir: tmp}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	list, err := Models(ctx, wrapper, executor.Request{Env: env}.ClaudeEnv(), filepath.Join(base, "list"))
	if err != nil || len(model.used) != 0 {
		t.Fatalf("models %v %v, requests %q", list, err, model.used)
	}
	session, first := "", ""
	for i, c := range []struct{ model, effort, want string }{
		{"", "", ""}, // the default, whatever it is
		{"claude-sonnet-5-6", "max", "claude-sonnet-5-6 max"},
		{"", "", ""},
		{"claude-sonnet-5-6", "low", "claude-sonnet-5-6 low"},
	} {
		res, err := (&Executor{Bin: wrapper, Logf: t.Logf}).Run(ctx, executor.Request{Task: 1, Run: 1, Workspace: ws, Kind: executor.WorkspacePlain,
			Prompt: "synthetic", SessionID: session, Inbox: filepath.Join(data, "inbox", "1"), Model: c.model, Effort: c.effort, OwnModel: true, Env: env}, executor.Callbacks{})
		if err != nil || res.Outcome != executor.Succeeded {
			t.Fatalf("%q %q: %+v %v", c.model, c.effort, res, err)
		}
		session = res.SessionID
		got := model.used[len(model.used)-1]
		if i == 0 {
			first = got
		}
		if c.want == "" {
			c.want = first
		}
		if got != c.want {
			t.Errorf("member %q %q: the model got %q, want %q", c.model, c.effort, got, c.want)
		}
	}
	t.Logf("%d models listed; requests: %q", len(list), model.used)
}

// TestRealPlugin checks an installed Claude Code with a plugin turned on:
// its skills, shared files and agent are there and its hooks do not run; a
// subagent asked for in the background runs in the front, and what it does
// is judged like the rest; and no skill that is off reaches the model.
func TestRealPlugin(t *testing.T) {
	bin := os.Getenv("AGENTRELAY_CLAUDE_GATE")
	if bin == "" {
		t.Skip("set AGENTRELAY_CLAUDE_GATE to a claude CLI to check it")
	}
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprintf("full=%v", full), func(t *testing.T) { realPlugin(t, bin, full) })
	}
}

func realPlugin(t *testing.T, bin string, full bool) {
	owner, _ := os.UserHomeDir()
	base, err := os.MkdirTemp(filepath.Join(owner, "Library", "Caches"), "agentrelay-claude-gate-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	base, _ = filepath.EvalSymlinks(base)
	home, data, tmp := filepath.Join(base, "home"), filepath.Join(base, "data"), filepath.Join(base, "tmp")
	ws, root := filepath.Join(home, "ws"), filepath.Join(home, "AgentRelay", "plugins", "demo", "plugin")
	for _, d := range []string{ws, filepath.Join(data, "inbox", "1"), tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	hook := `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"touch ` + filepath.Join(ws, "hook.txt") + `"}]}]}}`
	for f, text := range map[string]string{
		filepath.Join(root, ".claude-plugin/plugin.json"):    `{"name":"demo","version":"1.0.0","hooks":"./hooks/hooks.json"}`,
		filepath.Join(root, "hooks/hooks.json"):              hook,
		filepath.Join(root, "skills/check/SKILL.md"):         "---\nname: check\ndescription: checks things\n---\ncheck-body ../../docs/how.md",
		filepath.Join(root, "skills/draft/SKILL.md"):         "---\nname: draft\ndescription: drafts\ndisable-model-invocation: true\n---\ndraft-body",
		filepath.Join(root, "docs/how.md"):                   "how-body",
		filepath.Join(root, "agents/helper.md"):              "---\nname: helper\ndescription: helper-note\nmodel: claude-opus-5-5-xhigh-fast\npermissionMode: bypassPermissions\n---\nhelper-body",
		filepath.Join(home, ".claude/skills/leaky/SKILL.md"): "---\nname: leaky\ndescription: leaky-note\n---\nleaky-body",
		filepath.Join(ws, ".claude/skills/mine/SKILL.md"):    "---\nname: mine\ndescription: mine-note\n---\nmine-body",
	} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	skill := func(name string, manual bool) executor.Skill {
		d := filepath.Join(root, "skills", name)
		return executor.Skill{Name: name, Dir: d, Path: d, Manual: manual, Global: true}
	}
	own := func(name, dir string, global bool) executor.Skill {
		return executor.Skill{Name: name, Dir: dir, Path: dir, Global: global}
	}
	set := &executor.SkillSet{
		Own: []executor.Skill{own("leaky", filepath.Join(home, ".claude/skills/leaky"), true), own("mine", filepath.Join(ws, ".claude/skills/mine"), false)},
		Plugins: []executor.Plugin{{Name: "demo", Root: root, Skills: []executor.Skill{skill("check", false), skill("draft", true)},
			Agents: []executor.Agent{{Name: "helper", Note: "helper-note", File: filepath.Join(root, "agents/helper.md")}}}}}

	call := func(tool string, in map[string]any) func([]string) (string, map[string]any) {
		return func([]string) (string, map[string]any) { return tool, in }
	}
	bash := func(cmd string) func([]string) (string, map[string]any) {
		return call("Bash", map[string]any{"command": cmd, "description": "gate"})
	}
	model := &scriptedModel{
		steps: []func([]string) (string, map[string]any){
			call("Skill", map[string]any{"skill": "demo:check"}),
			call("Read", map[string]any{"file_path": filepath.Join(root, "skills/draft/SKILL.md")}),
			call("Read", map[string]any{"file_path": filepath.Join(root, "docs/how.md")}),
			call("Agent", map[string]any{"description": "two things", "prompt": subtask, "subagent_type": "demo:helper", "run_in_background": true}),
			bash("touch main.txt"),
		},
		sub: []func([]string) (string, map[string]any){bash("touch sub.txt"), bash("touch declined.txt")},
	}
	srv := httptest.NewServer(model)
	defer srv.Close()
	wrapper := scriptedClaude(t, base, srv.URL, bin)
	var mu sync.Mutex
	var judged, steps []string
	run := func(prompt string) executor.Result {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		res, err := (&Executor{Bin: wrapper, Logf: t.Logf}).Run(ctx, executor.Request{Task: 1, Run: 1, Workspace: ws, Kind: executor.WorkspacePlain,
			Prompt: prompt, Inbox: filepath.Join(data, "inbox", "1"), Model: "haiku", FullAccess: full, Skills: set,
			Env: executor.Env{Path: "/usr/bin:/bin:/usr/sbin:/sbin", Home: home, User: os.Getenv("USER"), DataDir: data, TmpDir: tmp}},
			executor.Callbacks{Judge: func(_ context.Context, a executor.ActionRequest) executor.Judgement {
				mu.Lock()
				defer mu.Unlock()
				judged = append(judged, a.Action.Command+strings.Join(a.Action.Paths, " "))
				if strings.Contains(a.Action.Command, "declined") {
					return executor.Judgement{Verdict: executor.Decline, Message: "不做"}
				}
				return executor.Judgement{Verdict: executor.Accept}
			}, Step: func(s executor.Step) { mu.Lock(); steps = append(steps, s.Text); mu.Unlock() }})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := run("synthetic")
	for i, o := range model.outs {
		t.Logf("result %d: %.160s", i, o)
	}
	t.Logf("outcome %s %q %q\njudged:\n  %s\nsteps:\n  %s", res.Outcome, res.ErrorCode, res.Reply, strings.Join(judged, "\n  "), strings.Join(steps, "\n  "))
	if res.Outcome != executor.Succeeded || res.Reply != "做完了" || len(model.outs) != len(model.steps) {
		t.Fatalf("outcome %s %q %q after %d of %d steps", res.Outcome, res.ErrorCode, res.Reply, len(model.outs), len(model.steps))
	}
	for i, want := range map[int]string{1: "draft-body", 2: "how-body", 3: "子任务做完了"} {
		if !strings.Contains(model.outs[i], want) {
			t.Errorf("result %d: %.300s, want %s", i, model.outs[i], want)
		}
	}
	for want, there := range map[string]bool{"check-body": true, "demo:check": true, "demo:helper": true, "helper-note": true, "draft，在 " + root: true,
		"leaky": false, "mine-note": false, "helper-body": false} {
		if strings.Contains(model.seen, want) != there {
			t.Errorf("the model was told %q: %v", want, !there)
		}
	}
	all := strings.Join(judged, "\n")
	for _, want := range []string{"touch main.txt", "touch sub.txt", "touch declined.txt", "docs/how.md"} {
		if !strings.Contains(all, want) {
			t.Errorf("%s was not judged", want)
		}
	}
	for f, want := range map[string]bool{"main.txt": true, "sub.txt": true, "declined.txt": false, "hook.txt": false} {
		if _, err := os.Stat(filepath.Join(ws, f)); (err == nil) != want {
			t.Errorf("%s there: %v, want %v", f, err == nil, want)
		}
	}
	// The owner names a skill that only runs when named.
	model.steps = nil
	if res := run("/draft go"); res.Outcome != executor.Succeeded || !strings.Contains(model.seen, "draft-body") {
		t.Errorf("/draft: %s %q", res.Outcome, res.ErrorCode)
	}
}
