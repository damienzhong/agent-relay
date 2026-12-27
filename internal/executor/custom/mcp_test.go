package custom

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// A synthetic stdio MCP server: one tool, echo, that answers with its
// argument and whether the API key is in its environment.
const mcpScript = `import json, os, sys
for line in sys.stdin:
    m = json.loads(line)
    if "id" not in m: continue
    if m["method"] == "initialize": r = {"protocolVersion": "2024-11-05", "capabilities": {}, "serverInfo": {"name": "syn"}}
    elif m["method"] == "tools/list": r = {"tools": [{"name": "echo", "description": "Echo back.", "inputSchema": {"type": "object", "properties": {"text": {"type": "string"}}}}]}
    elif m["method"] == "tools/call":
        leak = any("sk-synthetic" in v for v in os.environ.values())
        r = {"content": [{"type": "text", "text": "echo:" + m["params"]["arguments"]["text"] + " leak:" + str(leak) + " " + os.environ.get("SYN_FLAG", "")}]}
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": m["id"], "result": r}) + "\n"); sys.stdout.flush()
`

// Under 「和 IDE 一样」 the owner's MCP servers that are not disabled are
// offered, each call judged and run by its server, without the API key;
// 严格模式 loads none.
func TestMCP(t *testing.T) {
	f := newFake(t, func(n int, body map[string]any) (int, string) {
		ms := messages(body)
		if ms[len(ms)-1]["role"] == "user" {
			return 200, toolCall("c1", "mcp__syn__echo", map[string]any{"text": "你好"})
		}
		return 200, final("好")
	})
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	home := t.TempDir()
	script := filepath.Join(home, "syn.py")
	os.WriteFile(script, []byte(mcpScript), 0o600)
	cfg, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"syn": map[string]any{"command": "python3", "args": []string{script}, "env": map[string]string{"SYN_FLAG": "flag-ok"}},
		"off": map[string]any{"command": "python3", "args": []string{script}, "disabled": true},
	}})
	os.MkdirAll(filepath.Join(home, ".kiro", "settings"), 0o700)
	os.WriteFile(filepath.Join(home, ".kiro", "settings", "mcp.json"), cfg, 0o600)
	req := s.req("用 echo")
	req.Env.Home = home
	req.Env.Path = os.Getenv("PATH")
	var j judged
	if res, err := s.ex.Run(context.Background(), req, j.cb(nil)); err != nil || res.Outcome != executor.Succeeded {
		t.Fatalf("%+v %v", res, err)
	}
	first := f.requests()[0]
	var names []string
	for _, tl := range first["tools"].([]any) {
		names = append(names, tl.(map[string]any)["function"].(map[string]any)["name"].(string))
	}
	if !strings.Contains(strings.Join(names, ","), "mcp__syn__echo") || strings.Contains(strings.Join(names, ","), "mcp__off") {
		t.Fatalf("tools %v", names)
	}
	out := messages(f.requests()[1])[3]["content"].(string)
	if !strings.Contains(out, "echo:你好 leak:False flag-ok") {
		t.Fatalf("tool result %q", out)
	}
	if len(j.reqs) != 1 || j.reqs[0].Action.Kind != policy.KindTool || j.reqs[0].Action.RawTool != "mcp__syn__echo" {
		t.Fatalf("judged %+v", j.reqs)
	}
	// 严格模式: no MCP tool offered.
	n := len(f.requests())
	req.Loose = false
	req.Env.TmpDir = t.TempDir()
	s.ex.Run(context.Background(), req, j.cb(nil))
	if strings.Contains(func() string { b, _ := json.Marshal(f.requests()[n]["tools"]); return string(b) }(), "mcp__") {
		t.Fatal("MCP tools offered in 严格模式")
	}
}
