package custom

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/executor"
	"agentrelay/internal/proc"
)

// MCP (design 第 3 版 「复用 Kiro 的配置」): under 「和 IDE 一样」 the MCP
// servers of ~/.kiro/settings/mcp.json (and the workspace's
// .kiro/settings/mcp.json) that are not disabled are started for the run
// and their tools offered to the model as mcp__<server>__<tool>. Every call
// is judged first. 严格模式 loads none. Only stdio servers are run; the API
// key is never in their environment.

const (
	mcpStart    = 20 * time.Second
	mcpCall     = 5 * time.Minute
	mcpMaxTools = 100
)

type mcpConfig struct {
	Servers map[string]struct {
		Command  string            `json:"command"`
		Args     []string          `json:"args"`
		Env      map[string]string `json:"env"`
		Disabled bool              `json:"disabled"`
	} `json:"mcpServers"`
}

type mcpServer struct {
	name  string
	group *proc.Group
	in    *os.File
	out   *bufio.Reader
	mu    sync.Mutex
	next  int
	tools []custommodel.Tool
	names map[string]string // our tool name → the server's
}

// mcpSet is the run's MCP servers.
type mcpSet struct {
	servers []*mcpServer
	byTool  map[string]*mcpServer
	notes   []string // servers that did not start, for the log
}

var mcpNameRE = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// mcpConfigs are the configuration files of a run, the owner's first.
func mcpConfigs(req executor.Request) []string {
	var out []string
	if req.Env.Home != "" {
		out = append(out, filepath.Join(req.Env.Home, ".kiro", "settings", "mcp.json"))
	}
	return append(out, filepath.Join(req.Workspace, ".kiro", "settings", "mcp.json"))
}

// startMCP starts the servers; one that fails is left out.
func startMCP(ctx context.Context, req executor.Request) *mcpSet {
	set := &mcpSet{byTool: map[string]*mcpServer{}}
	if sandboxed(req) {
		return set
	}
	seen := map[string]bool{}
	for _, path := range mcpConfigs(req) {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var c mcpConfig
		if json.Unmarshal(b, &c) != nil {
			set.notes = append(set.notes, path+": 格式不对")
			continue
		}
		names := make([]string, 0, len(c.Servers))
		for n := range c.Servers {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			sc := c.Servers[n]
			if sc.Disabled || sc.Command == "" || seen[n] {
				continue
			}
			seen[n] = true
			s, err := runMCP(ctx, req, n, sc.Command, sc.Args, sc.Env)
			if err != nil {
				set.notes = append(set.notes, n+": "+err.Error())
				continue
			}
			set.servers = append(set.servers, s)
			for our := range s.names {
				if len(set.byTool) < mcpMaxTools {
					set.byTool[our] = s
				}
			}
		}
	}
	return set
}

func runMCP(ctx context.Context, req executor.Request, name, command string, args []string, env map[string]string) (*mcpServer, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	cmd := exec.Command(command, args...)
	cmd.Dir = req.Workspace
	cmd.Env = req.CustomEnv()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+os.ExpandEnv(v))
	}
	cmd.Stdin, cmd.Stdout = inR, outW
	g, err := proc.Start(cmd)
	inR.Close()
	outW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		return nil, err
	}
	s := &mcpServer{name: name, group: g, in: inW, out: bufio.NewReaderSize(outR, 1<<20), names: map[string]string{}}
	sctx, cancel := context.WithTimeout(ctx, mcpStart)
	defer cancel()
	if _, err := s.call(sctx, "initialize", map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "AgentRelay", "version": "1"}}); err != nil {
		s.stop()
		return nil, err
	}
	s.notify("notifications/initialized")
	res, err := s.call(sctx, "tools/list", map[string]any{})
	if err != nil {
		s.stop()
		return nil, err
	}
	var list struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if json.Unmarshal(res, &list) != nil {
		s.stop()
		return nil, errors.New("tools/list 的回答看不懂")
	}
	for _, t := range list.Tools {
		our := "mcp__" + mcpNameRE.ReplaceAllString(name, "_") + "__" + mcpNameRE.ReplaceAllString(t.Name, "_")
		if len(our) > 64 {
			our = our[:64]
		}
		schema := t.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		s.names[our] = t.Name
		s.tools = append(s.tools, decl(our, "（MCP 服务器 "+name+"）"+t.Description, string(schema)))
	}
	return s, nil
}

func (s *mcpServer) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.in.Write(append(b, '\n'))
	return err
}

func (s *mcpServer) notify(method string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.write(map[string]any{"jsonrpc": "2.0", "method": method})
}

// call sends a request and reads lines until its answer (notifications and
// the server's own requests are skipped).
func (s *mcpServer) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	id := s.next
	if err := s.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	type answer struct {
		res json.RawMessage
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		for {
			line, err := s.out.ReadBytes('\n')
			if err != nil {
				ch <- answer{err: errors.New("MCP 服务器退出了")}
				return
			}
			var m struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(line, &m) != nil || m.ID == nil || m.Method != "" || *m.ID != id {
				continue
			}
			if m.Error != nil {
				ch <- answer{err: errors.New(m.Error.Message)}
				return
			}
			ch <- answer{res: m.Result}
			return
		}
	}()
	select {
	case a := <-ch:
		return a.res, a.err
	case <-ctx.Done():
		s.stopLocked()
		return nil, errors.New("MCP 服务器没有及时回答")
	}
}

func (s *mcpServer) stopLocked() {
	s.in.Close()
	s.group.Stop(proc.Grace)
}

func (s *mcpServer) stop() {
	s.in.Close()
	s.group.Stop(proc.Grace)
}

// tools are the MCP tools for the model.
func (m *mcpSet) tools() []custommodel.Tool {
	var out []custommodel.Tool
	for _, s := range m.servers {
		for _, t := range s.tools {
			if m.byTool[t.Function.Name] == s {
				out = append(out, t)
			}
		}
	}
	return out
}

func (m *mcpSet) close() {
	for _, s := range m.servers {
		s.stop()
	}
}

// callTool runs an MCP tool and returns its text for the model.
func (m *mcpSet) callTool(ctx context.Context, our, rawArgs string) string {
	s := m.byTool[our]
	var args map[string]any
	if strings.TrimSpace(rawArgs) == "" {
		rawArgs = "{}"
	}
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return "没执行：参数不是一个合法的 JSON 对象（" + err.Error() + "）。按工具说明重新调用。"
	}
	cctx, cancel := context.WithTimeout(ctx, mcpCall)
	defer cancel()
	res, err := s.call(cctx, "tools/call", map[string]any{"name": s.names[our], "arguments": args})
	if err != nil {
		return "MCP 工具出错了：" + err.Error()
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(res, &out) != nil {
		return string(res)
	}
	var b strings.Builder
	if out.IsError {
		b.WriteString("（工具报错）")
	}
	for _, c := range out.Content {
		if c.Type == "text" {
			b.WriteString(c.Text + "\n")
		} else {
			fmt.Fprintf(&b, "（%s 内容，没有转成文字）\n", c.Type)
		}
	}
	text := b.String()
	if len(text) > maxResult {
		text = text[:maxResult] + "\n…（太长，后面省略）"
	}
	return text
}
