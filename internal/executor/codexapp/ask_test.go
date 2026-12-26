package codexapp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/netproxy"
)

// askConfig is config/read with everything off that o turned off, and the
// MCP servers of mcp on.
func askConfig(o []string, mcp ...string) string {
	features := map[string]bool{}
	servers := map[string]any{}
	for _, m := range mcp {
		servers[m] = map[string]any{"command": "x"}
	}
	web := "live"
	for _, kv := range o {
		k, v, _ := strings.Cut(kv, "=")
		if f, ok := strings.CutPrefix(k, "features."); ok {
			features[f] = v != "false"
		}
		if k == "web_search" {
			web = strings.Trim(v, `"`)
		}
		if n, ok := strings.CutPrefix(k, "mcp_servers."); ok {
			servers[strings.TrimSuffix(n, ".enabled")] = map[string]any{"enabled": false}
		}
	}
	b, _ := json.Marshal(map[string]any{"config": map[string]any{"web_search": web, "features": features, "mcp_servers": servers}})
	return string(b)
}

type askResult struct {
	a   executor.Answer
	err error
}

func startAsk(t *testing.T, ctx context.Context) (*fake, chan askResult) {
	f := newFake(t, "0.177.4")
	dir := t.TempDir()
	out := make(chan askResult, 1)
	go func() {
		a, err := (&Executor{Bin: f.bin, CodexHome: dir}).Ask(ctx, executor.Env{Path: "/usr/bin:/bin", Home: dir}, dir, "问题：甲", "", "low")
		out <- askResult{a, err}
	}()
	return f, out
}

func (p *fakeProc) openAsk(mcp ...string) {
	p.t.Helper()
	p.reply(p.expect("initialize"), `{}`)
	p.expect("initialized")
	p.reply(p.expect("config/read"), askConfig(p.overrides(), mcp...))
}

// 不带工具问一次：能跑命令的工具、联网和 MCP 都关掉，临时会话不留文件；
// Codex 要求批准什么都拒绝。
func TestAsk(t *testing.T) {
	f, out := startAsk(t, context.Background())
	first := f.next()
	first.openAsk("notion")
	p := f.next() // again, with the MCP server off
	p.openAsk()
	for _, want := range []string{"features.shell_tool=false", "features.unified_exec=false", "features.view_image=false", "mcp_servers.notion.enabled=false", `web_search="disabled"`} {
		if !slices.Contains(p.overrides(), want) {
			t.Errorf("no %s", want)
		}
	}
	th := p.expect("thread/start")
	for _, want := range []string{`"ephemeral":true`, `"sandbox":"read-only"`, `"approvalPolicy":"never"`} {
		if !strings.Contains(string(th.Params), want) {
			t.Errorf("no %s in %s", want, th.Params)
		}
	}
	p.reply(th, `{"thread":{"id":"t1"}}`)
	turn := p.expect("turn/start")
	if !strings.Contains(string(turn.Params), `"effort":"low"`) || strings.Contains(string(turn.Params), `"model"`) {
		t.Errorf("turn %s", turn.Params)
	}
	p.reply(turn, `{"turn":{"id":"u1"}}`)
	p.send(`{"id":77,"method":"item/commandExecution/requestApproval","params":{}}`)
	if m := p.expectError("77"); m.Error == nil {
		t.Error("a request was not refused")
	}
	p.send(`{"method":"item/completed","params":{"threadId":"t1","turnId":"u1","item":{"type":"agentMessage","id":"i","text":"{\"ops\":[]}"}}}`)
	p.send(`{"method":"thread/tokenUsage/updated","params":{"threadId":"t1","tokenUsage":{"total":{"inputTokens":1200,"outputTokens":9}}}}`)
	p.send(`{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"u1","status":"completed"}}}`)
	if r := <-out; r.err != nil || r.a.Text != `{"ops":[]}` || r.a.TokensIn != 1200 || r.a.TokensOut != 9 {
		t.Fatalf("%+v", r)
	}
}

func (p *fakeProc) expectError(id string) message {
	p.t.Helper()
	m := p.recv()
	if string(m.ID) != id || m.Method != "" {
		p.t.Fatalf("client sent %s %s", m.ID, m.Method)
	}
	return m
}

// 工具没关掉就不问；用了工具、失败、超时都不当作回答。
func TestAskRefuses(t *testing.T) {
	f, out := startAsk(t, context.Background())
	p := f.next()
	p.reply(p.expect("initialize"), `{}`)
	p.expect("initialized")
	p.reply(p.expect("config/read"), strings.Replace(askConfig(p.overrides()), `"shell_tool":false`, `"shell_tool":true`, 1))
	if r := <-out; r.err == nil || !strings.Contains(r.err.Error(), "shell_tool") {
		t.Fatalf("%+v", r)
	}
	for name, last := range map[string]string{
		"used":               `{"method":"item/started","params":{"threadId":"t1","item":{"type":"commandExecution","id":"i","command":"ls"}}}`,
		"usageLimitExceeded": `{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"u1","status":"failed","error":{"message":"you@example.com","codexErrorInfo":"usageLimitExceeded"}}}}`,
		"no answer":          `{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"u1","status":"completed"}}}`,
	} {
		f, out := startAsk(t, context.Background())
		p := f.next()
		p.openAsk()
		p.reply(p.expect("thread/start"), `{"thread":{"id":"t1"}}`)
		p.reply(p.expect("turn/start"), `{"turn":{"id":"u1"}}`)
		p.send(last)
		if r := <-out; r.err == nil || !strings.Contains(r.err.Error(), name) || strings.Contains(r.err.Error(), "example.com") {
			t.Errorf("%s: %+v", name, r)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	f, out = startAsk(t, ctx)
	p = f.next()
	p.openAsk()
	p.reply(p.expect("thread/start"), `{"thread":{"id":"t1"}}`)
	p.reply(p.expect("turn/start"), `{"turn":{"id":"u1"}}`)
	cancel()
	if r := <-out; !errors.Is(r.err, context.Canceled) {
		t.Errorf("cancelled: %+v", r)
	}
	<-p.gone // the process is ended
}

// Real Codex, one small turn: AGENTRELAY_REAL_CODEX_ASK=1.
func TestRealAsk(t *testing.T) {
	if os.Getenv("AGENTRELAY_REAL_CODEX_ASK") != "1" {
		t.Skip("set AGENTRELAY_REAL_CODEX_ASK=1")
	}
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Skip(err)
	}
	home, _ := os.UserHomeDir()
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	proxy := strings.TrimPrefix(os.Getenv("HTTPS_PROXY"), "http://")
	a, err := (&Executor{Bin: bin}).Ask(context.Background(), executor.Env{Path: os.Getenv("PATH"), Home: home, User: os.Getenv("USER"), DataDir: dir, TmpDir: dir, Proxy: netproxy.Settings{HTTP: proxy, HTTPS: proxy}}, dir, "只回答两个字母：OK", "", "low")
	t.Logf("%+v", a)
	if err != nil || !strings.Contains(a.Text, "OK") {
		t.Fatal(err)
	}
}
