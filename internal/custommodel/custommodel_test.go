package custommodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentrelay/internal/netproxy"
	"agentrelay/internal/secret"
	"agentrelay/internal/testports"
)

// listen binds one of the ports the tests may use (testports).
func listen(t *testing.T) net.Listener { return testports.Listen(t) }

// serve starts a synthetic service and returns its base URL.
func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	l := listen(t)
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	// The next test may get the same port: no kept-alive connection to this
	// server may be reused for it.
	t.Cleanup(func() { srv.Close(); http.DefaultClient.CloseIdleConnections() })
	return "http://" + l.Addr().String()
}

var fast = Retry{Times: 3, Wait: func(int) time.Duration { return time.Millisecond }}

func TestCleanURL(t *testing.T) {
	for _, c := range []struct {
		in     string
		custom bool
		want   string
	}{
		{"api.deepseek.com", false, "https://api.deepseek.com"},
		{" https://api.example.com/v1/ ", false, "https://api.example.com/v1"},
		{"https://api.example.com/v1/chat/completions", false, "https://api.example.com/v1"},
		{"localhost:11434/v1", false, "http://localhost:11434/v1"},
		{"127.0.0.1:8000/v1", false, "http://127.0.0.1:8000/v1"},
		{"https://gw.example.com/openai/chat?ver=2", true, "https://gw.example.com/openai/chat?ver=2"},
	} {
		got, err := CleanURL(c.in, c.custom)
		if err != nil || got != c.want {
			t.Errorf("CleanURL(%q, %v) = %q, %v; want %q", c.in, c.custom, got, err, c.want)
		}
	}
	for _, bad := range []string{"", "ftp://x.example.com", "https://", "https://user:pw@x.example.com"} {
		if _, err := CleanURL(bad, false); err == nil {
			t.Errorf("CleanURL(%q) accepted", bad)
		}
	}
	m := Model{BaseURL: "https://api.example.com/v1"}
	if m.Endpoint() != "https://api.example.com/v1/chat/completions" || m.Base() != "https://api.example.com/v1" {
		t.Errorf("preset endpoint %q base %q", m.Endpoint(), m.Base())
	}
	m = Model{BaseURL: "https://gw.example.com/openai/chat", CustomProtocol: true}
	if m.Endpoint() != "https://gw.example.com/openai/chat" || m.Base() != "" {
		t.Errorf("custom protocol endpoint %q base %q", m.Endpoint(), m.Base())
	}
}

func TestCleanKey(t *testing.T) {
	for in, want := range map[string]string{"  sk-abc \n": "sk-abc", "Bearer sk-abc": "sk-abc", "bearer   sk-abc ": "sk-abc"} {
		if got := CleanKey(in); got != want {
			t.Errorf("CleanKey(%q) = %q", in, got)
		}
	}
}

func TestNames(t *testing.T) {
	models := []Model{{ID: "a", Name: "DeepSeek"}, {ID: "b", Name: "本机 Qwen"}}
	for name, want := range map[string]error{
		"":                      ErrNameEmpty,
		strings.Repeat("长", 25): ErrNameLong,
		strings.Repeat("长", 24): nil,
		"deepseek":              ErrNameTaken,
		"Kiro":                  ErrNameTaken,
		"openai codex":          ErrNameTaken,
		"DeepSeek 深度":           nil,
	} {
		if err := CheckName(name, models, ""); !errors.Is(err, want) {
			t.Errorf("CheckName(%q) = %v, want %v", name, err, want)
		}
	}
	if err := CheckName("DeepSeek", models, "a"); err != nil {
		t.Errorf("renaming a model to its own name: %v", err)
	}
	if got := CleanName("  本机   Qwen "); got != "本机 Qwen" {
		t.Errorf("CleanName = %q", got)
	}
	if got := SuggestName(DeepSeek, "deepseek-flash", nil); got != "DeepSeek" {
		t.Errorf("first DeepSeek name = %q", got)
	}
	if got := SuggestName(DeepSeek, "deepseek-pro", models); got != "DeepSeek 2" {
		t.Errorf("second DeepSeek name = %q", got)
	}
	if got := SuggestName(Local, "qwen3:8b", models); got != "qwen3:8b" {
		t.Errorf("local name = %q", got)
	}
}

func TestReplacement(t *testing.T) {
	avail := []string{"deepseek-flash-0901", "deepseek-flash-0601", "deepseek-pro", "qwen-max"}
	if got := Replacement("deepseek-flash-0301", avail); got != "deepseek-flash-0901" {
		t.Errorf("same series = %q", got)
	}
	if got := Replacement("llama-3", avail); got != "" {
		t.Errorf("no series = %q", got)
	}
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	secrets := secret.NewFile(filepath.Join(dir, "secrets"))
	s := NewStore(dir, secrets)
	m, err := s.Add(Model{Provider: DeepSeek, BaseURL: DeepSeekBase, Model: "deepseek-flash", Caps: CapsFor(DeepSeek, "deepseek-flash")})
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "DeepSeek" || !strings.HasPrefix(m.ID, "cm-") || m.Effort != "high" {
		t.Fatalf("first model %+v", m)
	}
	st, _ := s.Load()
	if st.Default != m.ID || st.Fast != m.ID || st.Balanced != m.ID || st.Max != m.ID {
		t.Fatalf("the first model is not the default and every tier's: %+v", st)
	}
	if s.Complete(m) {
		t.Fatal("a DeepSeek model without a key is complete")
	}
	const key = "sk-synthetic-0123456789abcdef"
	if err := s.SetKey(m, "Bearer "+key); err != nil {
		t.Fatal(err)
	}
	if !s.Complete(m) || s.Key(m) != key {
		t.Fatalf("after SetKey: complete %v key %q", s.Complete(m), s.Key(m))
	}
	if _, err := s.Add(Model{Name: "deepseek", Provider: DeepSeek, BaseURL: DeepSeekBase, Model: "deepseek-pro"}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
	pro, err := s.Add(Model{Name: "DeepSeek 深度", Provider: DeepSeek, BaseURL: DeepSeekBase, Model: "deepseek-pro"})
	if err != nil || s.Key(pro) != key {
		t.Fatalf("second DeepSeek model shares the key: %v %q", err, s.Key(pro))
	}
	local, err := s.Add(Model{Name: "本机 Qwen", Provider: Local, BaseURL: LocalBase, Model: "qwen3:8b"})
	if err != nil || !s.Complete(local) {
		t.Fatalf("a local model needs no key: %v %v", err, s.Complete(local))
	}

	// Rename: the ID stays, the name shows at once.
	if _, err := s.Rename(m.ID, "  DeepSeek   主力 "); err != nil {
		t.Fatal(err)
	}
	if s.Name(m.ID) != "DeepSeek 主力" {
		t.Fatalf("Name after rename = %q", s.Name(m.ID))
	}
	if _, err := s.Rename(m.ID, "本机 qwen"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("rename onto another name: %v", err)
	}

	// No key in the configuration file.
	b, _ := os.ReadFile(filepath.Join(dir, FileName))
	if strings.Contains(string(b), key) || strings.Contains(string(b), "sk-") {
		t.Fatalf("the configuration file holds the key:\n%s", b)
	}
	var raw map[string]any
	if json.Unmarshal(b, &raw) != nil {
		t.Fatal("configuration is not JSON")
	}

	// Delete the default: the first model left takes its places; the key
	// stays while deepseek-pro uses it, and goes with the last one.
	next, err := s.Delete(m.ID)
	if err != nil || next != pro.ID {
		t.Fatalf("Delete = %q, %v", next, err)
	}
	st, _ = s.Load()
	if st.Default != pro.ID || st.Max != pro.ID || s.Name(m.ID) != "" {
		t.Fatalf("after delete %+v", st)
	}
	if s.Key(pro) != key {
		t.Fatal("the shared key went with the first model")
	}
	if _, err := s.Delete(pro.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := secrets.Get(KeyService, "deepseek"); !errors.Is(err, secret.ErrNotFound) {
		t.Fatalf("the key stayed after the last DeepSeek model: %v", err)
	}
}

func TestClientErrors(t *testing.T) {
	var n atomic.Int32
	status := 0
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if status != 200 {
			w.WriteHeader(status)
			io.WriteString(w, `{"error":{"message":"synthetic"}}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	})
	c := &Client{Retry: fast, Key: "sk-synthetic-key-123"}
	for _, tc := range []struct {
		status int
		kind   Kind
		tries  int32
	}{
		{401, ErrKey, 1}, {402, ErrBalance, 1}, {404, ErrModel, 1}, {400, ErrRequest, 1},
		{429, ErrBusy, 4}, {500, ErrServer, 4}, {503, ErrServer, 4},
	} {
		n.Store(0)
		status = tc.status
		_, err := c.Chat(context.Background(), base+"/chat/completions", ChatRequest{Model: "m"})
		var e *Error
		if !errors.As(err, &e) || e.Kind != tc.kind || n.Load() != tc.tries || !e.Sent {
			t.Errorf("HTTP %d: %v after %d tries, want %s after %d", tc.status, err, n.Load(), tc.kind, tc.tries)
			continue
		}
		if strings.Contains(e.Detail, c.Key) || strings.Contains(e.Message("DeepSeek 主力"), "自定义模型") ||
			!strings.Contains(e.Message("DeepSeek 主力"), "「DeepSeek 主力」") {
			t.Errorf("HTTP %d: detail %q message %q", tc.status, e.Detail, e.Message("DeepSeek 主力"))
		}
	}
}

func TestClientRetryThenOK(t *testing.T) {
	var n atomic.Int32
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) < 3 {
			w.WriteHeader(429)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":7,"completion_tokens":2}}`)
	})
	res, err := (&Client{Retry: fast}).Chat(context.Background(), base+"/chat/completions", ChatRequest{Model: "m"})
	if err != nil || res.Content != "ok" || res.Usage.Input != 7 || n.Load() != 3 {
		t.Fatalf("%+v %v after %d", res, err, n.Load())
	}
}

func TestClientUnreachableAndIncompatible(t *testing.T) {
	addr := testports.Closed(t)
	_, err := (&Client{Retry: fast}).Chat(context.Background(), "http://"+addr+"/v1/chat/completions", ChatRequest{Model: "m"})
	var e *Error
	if !errors.As(err, &e) || e.Kind != ErrUnreachable || !e.Local || e.Sent || !strings.Contains(e.Message("本机 Qwen"), "本机的模型服务没开") {
		t.Fatalf("closed local port: %v", err)
	}
	base := serve(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>gateway</html>") })
	_, err = (&Client{}).Chat(context.Background(), base+"/chat/completions", ChatRequest{Model: "m"})
	if !errors.As(err, &e) || e.Kind != ErrIncompatible || !strings.Contains(e.Message("x"), "自定义协议") {
		t.Fatalf("html answer: %v", err)
	}
}

func TestModelsBalanceAndBody(t *testing.T) {
	var body map[string]any
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-synthetic" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/models":
			io.WriteString(w, `{"object":"list","data":[{"id":"deepseek-pro"},{"id":"deepseek-flash"}]}`)
		case "/user/balance":
			io.WriteString(w, `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"110.00"}]}`)
		case "/chat/completions":
			json.NewDecoder(r.Body).Decode(&body)
			io.WriteString(w, `{"choices":[{"message":{"content":null,"reasoning_content":"think","tool_calls":[{"id":"c1","type":"function","function":{"name":"ping","arguments":"{}"}}]}}]}`)
		}
	})
	c := &Client{Key: "sk-synthetic"}
	ids, err := c.Models(context.Background(), base)
	if err != nil || strings.Join(ids, ",") != "deepseek-flash,deepseek-pro" {
		t.Fatalf("Models = %v %v", ids, err)
	}
	b, err := c.Balance(context.Background(), base)
	if err != nil || b.Text() != "DeepSeek 余额 ¥110.00" || !b.Available {
		t.Fatalf("Balance = %+v %v", b, err)
	}
	res, err := c.Chat(context.Background(), base+"/chat/completions", ChatRequest{Model: "deepseek-flash", Provider: DeepSeek, Effort: "max",
		Messages: []Message{{Role: "user", Content: "hi", Images: []string{"data:image/png;base64,AAAA"}}}})
	if err != nil || res.Reasoning != "think" || len(res.ToolCalls) != 1 {
		t.Fatalf("Chat = %+v %v", res, err)
	}
	if body["reasoning_effort"] != "max" || body["thinking"].(map[string]any)["type"] != "enabled" {
		t.Errorf("thinking fields %v %v", body["reasoning_effort"], body["thinking"])
	}
	parts := body["messages"].([]any)[0].(map[string]any)["content"].([]any)
	if len(parts) != 2 || parts[1].(map[string]any)["type"] != "image_url" {
		t.Errorf("image parts %v", parts)
	}
	body = nil
	_, _ = c.Chat(context.Background(), base+"/chat/completions", ChatRequest{Model: "m", Provider: DeepSeek, Effort: "off"})
	if body["thinking"].(map[string]any)["type"] != "disabled" || body["reasoning_effort"] != nil {
		t.Errorf("effort off: %v %v", body["thinking"], body["reasoning_effort"])
	}
}

func TestProbe(t *testing.T) {
	tools := true
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		if _, ok := b["tools"]; ok && !tools {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":"tools not supported"}`)
			return
		}
		if strings.Contains(fmt.Sprint(b["messages"]), "image_url") {
			w.WriteHeader(400)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	})
	caps, err := (&Client{}).Probe(context.Background(), base+"/chat/completions", "m", true)
	if err != nil || !caps.Tools || caps.Images {
		t.Fatalf("Probe = %+v %v", caps, err)
	}
	tools = false
	caps, err = (&Client{}).Probe(context.Background(), base+"/chat/completions", "m", false)
	if err != nil || caps.Tools {
		t.Fatalf("Probe without tools = %+v %v", caps, err)
	}
}

// Remote addresses go through AgentRelay's proxy, this Mac's do not.
func TestProxy(t *testing.T) {
	var proxied atomic.Value
	proxyBase := serve(t, func(w http.ResponseWriter, r *http.Request) {
		proxied.Store(r.URL.String())
		io.WriteString(w, `{"object":"list","data":[{"id":"deepseek-flash"}]}`)
	})
	direct := false
	localBase := serve(t, func(w http.ResponseWriter, r *http.Request) {
		direct = true
		io.WriteString(w, `{"object":"list","data":[]}`)
	})
	addr := strings.TrimPrefix(proxyBase, "http://")
	hc := NewHTTPClient(func() netproxy.Settings { return netproxy.Settings{HTTP: addr, HTTPS: addr} })
	c := &Client{HTTP: hc}
	if _, err := c.Models(context.Background(), "http://api.example.invalid"); err != nil {
		t.Fatal(err)
	}
	if got, _ := proxied.Load().(string); got != "http://api.example.invalid/models" {
		t.Fatalf("the proxy saw %q", got)
	}
	proxied.Store("")
	if _, err := c.Models(context.Background(), localBase); err != nil || !direct || proxied.Load() != "" {
		t.Fatalf("a local address: %v direct %v proxied %v", err, direct, proxied.Load())
	}
}
