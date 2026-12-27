package codexapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/proc"
)

// AskTimeout bounds one Ask with its processes.
const AskTimeout = 60 * time.Second

// askOff are the features an Ask turns off besides Features: every tool
// that runs commands, starts agents or loads more tools (codex-cli
// 0.177.4 then offers the model message_user only).
var askOff = []string{"shell_tool", "unified_exec", "multi_agent", "goals", "tool_search"}

// askArgs are app-server's arguments for an Ask.
func askArgs(mcp []string) []string {
	a := []string{"app-server", "--listen", "stdio://"}
	for _, f := range append(append([]string(nil), Features...), askOff...) {
		a = append(a, "--config", "features."+f+"=false")
	}
	for _, o := range []string{"allow_login_shell=false", `web_search="disabled"`, "include_apply_patch_tool=false", "project_doc_max_bytes=0"} {
		a = append(a, "--config", o)
	}
	for _, name := range mcp {
		a = append(a, "--config", "mcp_servers."+name+".enabled=false")
	}
	return a
}

// ask is one Ask process.
type ask struct {
	g      *proc.Group
	c      *conn
	in     interface{ Close() error }
	stderr *tail

	mu     sync.Mutex
	thread string
	ans    executor.Answer
	acted  string // an item that is more than text
	turn   *turnNotification
	once   sync.Once
	done   chan struct{}
}

// Ask runs one tool-less Codex turn in dir, an empty folder of
// AgentRelay's own: an ephemeral thread (Codex keeps no session) in the
// read-only sandbox, with the command tools, the web, MCP servers and
// subagents off, so it can only answer. An empty model is the owner's
// default.
func (e *Executor) Ask(ctx context.Context, env executor.Env, dir, prompt, model, effort string) (executor.Answer, error) {
	if model != "" && !executor.ValidModel(model) || effort != "" && !executor.ValidEffort(effort) {
		return executor.Answer{}, errors.New("codexapp: bad model or effort")
	}
	bin, version, err := Resolve(e.Bin)
	if err != nil {
		return executor.Answer{}, err
	}
	if !Accepts(version) {
		return executor.Answer{}, fmt.Errorf("codexapp: codex-cli %s is not accepted", version)
	}
	ctx, cancel := context.WithTimeout(ctx, AskTimeout)
	defer cancel()
	req := executor.Request{Env: env}
	start := func(mcp []string) (*ask, []string, error) {
		cmd := exec.Command(bin, askArgs(mcp)...)
		cmd.Dir, cmd.Env = dir, req.CodexEnv(e.codexHome(req))
		a := &ask{done: make(chan struct{})}
		g, in, out, stderr, err := spawn(cmd)
		if err != nil {
			return nil, nil, err
		}
		a.g, a.in, a.stderr = g, in, stderr
		c := newConn(in, e.tap)
		// Nothing may be asked for: every request is refused.
		c.onRequest = func(m message) { _ = c.replyError(m.ID, -32601, "not available") }
		c.onNotify = a.onNotify
		a.c = c
		go func() {
			c.read(out)
			out.Close()
		}()
		on, err := a.open(ctx, dir)
		if err != nil {
			err = fmt.Errorf("%w; stderr: %s", err, stderr.String())
			a.close()
			return nil, nil, err
		}
		return a, on, nil
	}
	// The MCP servers' names are only known from config/read: a second
	// process starts with them off.
	a, on, err := start(nil)
	if err != nil {
		return executor.Answer{}, err
	}
	if len(on) > 0 {
		a.close()
		if bad := invalidNames(on); len(bad) > 0 {
			return executor.Answer{}, fmt.Errorf("codexapp: MCP servers %q cannot be turned off", bad)
		}
		if a, on, err = start(on); err != nil {
			return executor.Answer{}, err
		}
		if len(on) > 0 {
			a.close()
			return executor.Answer{}, errors.New("codexapp: ask: MCP servers are still on")
		}
	}
	defer a.close()
	return a.ask(ctx, dir, prompt, model, effort)
}

// open initializes the process and checks that the tools are off; it
// returns the MCP servers that are on.
func (a *ask) open(ctx context.Context, dir string) (mcp []string, err error) {
	if _, err := a.c.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "agentrelay", "title": "AgentRelay", "version": "1"},
		"capabilities": map[string]any{"experimentalApi": false, "requestAttestation": false},
	}, setupTimeout); err != nil {
		return nil, err
	}
	if err := a.c.notify("initialized"); err != nil {
		return nil, err
	}
	raw, err := a.c.call(ctx, "config/read", map[string]any{"includeLayers": false, "cwd": dir}, setupTimeout)
	if err != nil {
		return nil, err
	}
	var cr struct {
		Config struct {
			WebSearch  string                     `json:"web_search"`
			Features   map[string]json.RawMessage `json:"features"`
			MCPServers map[string]struct {
				Enabled *bool `json:"enabled"`
			} `json:"mcp_servers"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &cr); err != nil {
		return nil, fmt.Errorf("codexapp: config/read: %w", err)
	}
	if cr.Config.WebSearch != "disabled" {
		return nil, errors.New("codexapp: ask: web_search is on")
	}
	for _, f := range append(append([]string(nil), Features...), askOff...) {
		if string(cr.Config.Features[f]) != "false" {
			return nil, fmt.Errorf("codexapp: ask: features.%s is on", f)
		}
	}
	for name, s := range cr.Config.MCPServers {
		if s.Enabled == nil || *s.Enabled {
			mcp = append(mcp, name)
		}
	}
	return mcp, nil
}

func (a *ask) ask(ctx context.Context, dir, prompt, model, effort string) (executor.Answer, error) {
	raw, err := a.c.call(ctx, "thread/start", map[string]any{
		"cwd": dir, "approvalPolicy": "never", "sandbox": "read-only", "ephemeral": true, "serviceName": "agentrelay",
	}, setupTimeout)
	if err != nil {
		return executor.Answer{}, err
	}
	var ts threadStarted
	if json.Unmarshal(raw, &ts) != nil || ts.Thread.ID == "" {
		return executor.Answer{}, errors.New("codexapp: ask: no thread")
	}
	a.mu.Lock()
	a.thread = ts.Thread.ID
	a.mu.Unlock()
	params := map[string]any{"threadId": ts.Thread.ID, "input": []map[string]any{{"type": "text", "text": prompt, "text_elements": []any{}}}}
	if model != "" {
		params["model"] = model
	}
	if effort != "" {
		params["effort"] = effort
	}
	if _, err := a.c.call(ctx, "turn/start", params, setupTimeout); err != nil {
		return executor.Answer{}, err
	}
	select {
	case <-a.done:
	case <-ctx.Done():
	case <-a.c.done:
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.acted != "":
		return a.ans, fmt.Errorf("codexapp: ask: the turn used %s", a.acted)
	case a.turn == nil && ctx.Err() != nil:
		return a.ans, ctx.Err()
	case a.turn == nil:
		return a.ans, fmt.Errorf("codexapp: ask: %w", errClosed)
	case a.turn.Turn.Status != "completed":
		return a.ans, fmt.Errorf("codexapp: ask: the turn %s (%s)", a.turn.Turn.Status, errorKind(a.turn.Turn.Error))
	case strings.TrimSpace(a.ans.Text) == "":
		return a.ans, errors.New("codexapp: ask: no answer")
	}
	return a.ans, nil
}

func (a *ask) onNotify(m message) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch m.Method {
	case "item/started", "item/completed":
		var n itemNotification
		if json.Unmarshal(m.Params, &n) != nil {
			return
		}
		if actionItems[n.Item.Type] {
			a.acted = n.Item.Type
			a.once.Do(func() { close(a.done) })
		} else if n.Item.Type == "agentMessage" && n.Item.Text != "" && n.ThreadID == a.thread {
			a.ans.Text = n.Item.Text
		}
	case "thread/tokenUsage/updated":
		var n struct {
			TokenUsage struct {
				Total struct {
					Input  int64 `json:"inputTokens"`
					Output int64 `json:"outputTokens"`
				} `json:"total"`
			} `json:"tokenUsage"`
		}
		if json.Unmarshal(m.Params, &n) == nil {
			a.ans.TokensIn, a.ans.TokensOut = n.TokenUsage.Total.Input, n.TokenUsage.Total.Output
		}
	case "turn/completed":
		var n turnNotification
		if json.Unmarshal(m.Params, &n) == nil && n.ThreadID == a.thread {
			a.turn = &n
			a.once.Do(func() { close(a.done) })
		}
	}
}

// close ends the process and its descendants. Nothing is kept, so it does
// not wait for a rollout.
func (a *ask) close() {
	a.in.Close()
	a.g.Stop(proc.Grace)
}
