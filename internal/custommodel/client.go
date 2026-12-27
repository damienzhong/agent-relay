package custommodel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	"agentrelay/internal/netproxy"
	"agentrelay/internal/redact"
)

// Message is one chat message. Images are this round's pictures as data
// URLs: sent as content parts, never stored (sessions keep paths).
type Message struct {
	Role    string
	Content string
	Images  []string
	// Reasoning is the model's reasoning_content, sent back as it came
	// in multi-turn tool calls (DeepSeek's thinking mode requires it).
	Reasoning  string
	ToolCalls  []ToolCall
	ToolCallID string
}

type wireMessage struct {
	Role       string     `json:"role"`
	Content    any        `json:"content"`
	Reasoning  string     `json:"reasoning_content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type part struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

// MarshalJSON writes the OpenAI form: content is a string, or parts when
// the message has images.
func (m Message) MarshalJSON() ([]byte, error) {
	w := wireMessage{Role: m.Role, Content: m.Content, Reasoning: m.Reasoning, ToolCalls: m.ToolCalls, ToolCallID: m.ToolCallID}
	if len(m.Images) > 0 {
		parts := []part{{Type: "text", Text: m.Content}}
		for _, u := range m.Images {
			parts = append(parts, part{Type: "image_url", ImageURL: &imageURL{URL: u}})
		}
		w.Content = parts
	}
	return json.Marshal(w)
}

// ToolCall is a function call the model asks for.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall is the function and its arguments as the model wrote them
// (a JSON object in a string, possibly malformed).
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Tool is a function the model may call.
type Tool struct {
	Type     string       `json:"type"`
	Function FunctionDecl `json:"function"`
}

// FunctionDecl declares a function with its JSON Schema parameters.
type FunctionDecl struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ChatRequest is one /chat/completions request (not streamed).
type ChatRequest struct {
	Model     string
	Messages  []Message
	Tools     []Tool
	Effort    string // "" model default, "off", or an effort of Caps.Efforts
	Provider  Provider
	MaxTokens int
}

func (r ChatRequest) body() ([]byte, error) {
	b := map[string]any{"model": r.Model, "messages": r.Messages, "stream": false}
	if len(r.Tools) > 0 {
		b["tools"] = r.Tools
	}
	if r.MaxTokens > 0 {
		b["max_tokens"] = r.MaxTokens
	}
	switch {
	case r.Effort == "off" && r.Provider == DeepSeek:
		b["thinking"] = map[string]string{"type": "disabled"}
	case r.Effort != "" && r.Effort != "off":
		if r.Provider == DeepSeek {
			b["thinking"] = map[string]string{"type": "enabled"}
		}
		b["reasoning_effort"] = r.Effort
	}
	return json.Marshal(b)
}

// Usage is a response's token count.
type Usage struct {
	Input  int64 `json:"prompt_tokens"`
	Output int64 `json:"completion_tokens"`
}

// ChatResponse is the first choice of a response.
type ChatResponse struct {
	Content      string
	Reasoning    string
	ToolCalls    []ToolCall
	FinishReason string
	Usage        Usage
}

// Kind is why a request failed.
type Kind string

const (
	ErrKey          Kind = "key"          // 401, 403
	ErrBalance      Kind = "balance"      // 402
	ErrModel        Kind = "model"        // 404
	ErrBusy         Kind = "busy"         // 429 after the retries
	ErrServer       Kind = "server"       // 5xx after the retries
	ErrUnreachable  Kind = "unreachable"  // no connection
	ErrIncompatible Kind = "incompatible" // the answer is not OpenAI compatible
	ErrRequest      Kind = "request"      // another 4xx: the request was refused
)

// Error is a failed request. Detail is the redacted raw error, for 详细说明
// and the log.
type Error struct {
	Kind   Kind
	Status int
	Local  bool // the address is on this Mac
	Detail string
	// Sent: the request reached the service (it answered). A model that
	// failed after that is never re-run on another one.
	Sent bool
}

func (e *Error) Error() string {
	return fmt.Sprintf("custommodel: %s (HTTP %d): %s", e.Kind, e.Status, e.Detail)
}

// Message says for the owner what went wrong with the model named name and
// what to do next (design 「出错提示」, 第 6 版: 按名字说).
func (e *Error) Message(name string) string {
	n := "「" + name + "」"
	switch e.Kind {
	case ErrKey:
		return n + "的 API key 不对或已失效。回到电脑前，在控制台「连接」里换 API key。"
	case ErrBalance:
		return n + "所在账号余额不足。充值后再发一次：" + DeepSeekTopUp
	case ErrModel:
		return n + "用的模型在供应商那里不存在。在控制台「连接」里给它换个模型。"
	case ErrBusy:
		return n + "那边太忙，重试了 3 次还是不行。过一会儿再发一次。"
	case ErrServer:
		return n + "那边出错了，重试了 3 次还是不行。过一会儿再发一次。"
	case ErrUnreachable:
		if e.Local {
			return n + "连不上：本机的模型服务没开。打开 Ollama（或你用的服务）后再发一次。"
		}
		return n + "连不上。检查网络，或在控制台「网络和代理」里看代理设置。"
	case ErrIncompatible:
		return n + "返回的内容不是 OpenAI 兼容的格式。在控制台检查它的接口地址和「自定义协议」开关。"
	}
	return n + "拒绝了这次请求。原始错误在「详细说明」里。"
}

// Retry says how often busy and failing services are retried.
type Retry struct {
	Times int                         // retries after the first try; design: 3
	Wait  func(try int) time.Duration // nil: 1s, 2s, 4s
}

// DefaultRetry is the design's: 3 retries.
var DefaultRetry = Retry{Times: 3}

func (r Retry) wait(try int, after string) time.Duration {
	if s, err := strconv.Atoi(after); err == nil && s >= 0 && s <= 30 {
		return time.Duration(s) * time.Second
	}
	if r.Wait != nil {
		return r.Wait(try)
	}
	return time.Second << try
}

// Client talks to one model's service.
type Client struct {
	HTTP  *http.Client
	Key   string // "" sends no Authorization
	Retry Retry
}

// NewHTTPClient returns an HTTP client that goes through AgentRelay's proxy
// settings (read on every request) for remote addresses, and connects
// directly to this Mac's (design 「网络」). Nil proxy: always direct.
func NewHTTPClient(proxy func() netproxy.Settings) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = func(r *http.Request) (*url.URL, error) {
		if proxy == nil || IsLocalURL(r.URL.String()) {
			return nil, nil
		}
		s := proxy()
		addr := s.For(r.URL.Hostname())
		if r.URL.Scheme == "http" {
			addr = s.HTTP
		}
		if addr == "" {
			return nil, nil
		}
		return &url.URL{Scheme: "http", Host: addr}, nil
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Minute}
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// do sends one request with the retries and returns the 2xx body.
func (c *Client) do(ctx context.Context, method, endpoint string, body []byte) ([]byte, error) {
	local := IsLocalURL(endpoint)
	for try := 0; ; try++ {
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, endpoint, rd)
		if err != nil {
			return nil, &Error{Kind: ErrRequest, Local: local, Detail: redact.Redact(err.Error())}
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Accept", "application/json")
		if c.Key != "" {
			req.Header.Set("Authorization", "Bearer "+c.Key)
		}
		resp, err := c.http().Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, &Error{Kind: ErrUnreachable, Local: local, Detail: c.screen(err.Error())}
		}
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if rerr != nil {
			return nil, &Error{Kind: ErrUnreachable, Local: local, Sent: true, Detail: c.screen(rerr.Error())}
		}
		st := resp.StatusCode
		if st >= 200 && st < 300 {
			return b, nil
		}
		e := &Error{Status: st, Local: local, Sent: true, Detail: c.screen(fmt.Sprintf("HTTP %d: %s", st, redact.Truncate(string(b), 500)))}
		retry := false
		switch {
		case st == 401 || st == 403:
			e.Kind = ErrKey
		case st == 402:
			e.Kind = ErrBalance
		case st == 404:
			e.Kind = ErrModel
		case st == 429:
			e.Kind, retry = ErrBusy, true
		case st >= 500:
			e.Kind, retry = ErrServer, true
		default:
			e.Kind = ErrRequest
		}
		if !retry || try >= c.Retry.Times {
			return nil, e
		}
		t := time.NewTimer(c.Retry.wait(try, resp.Header.Get("Retry-After")))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}

func (c *Client) screen(s string) string { return redact.Screen(redact.Redact(s), c.Key) }

// Chat sends one chat request to endpoint.
func (c *Client) Chat(ctx context.Context, endpoint string, r ChatRequest) (ChatResponse, error) {
	body, err := r.body()
	if err != nil {
		return ChatResponse{}, err
	}
	b, err := c.do(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return ChatResponse{}, err
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content   *string    `json:"content"`
				Reasoning string     `json:"reasoning_content"`
				ToolCalls []ToolCall `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage Usage `json:"usage"`
	}
	if err := json.Unmarshal(b, &out); err != nil || len(out.Choices) == 0 {
		return ChatResponse{}, &Error{Kind: ErrIncompatible, Status: 200, Local: IsLocalURL(endpoint), Sent: true,
			Detail: c.screen("no choices: " + redact.Truncate(string(b), 300))}
	}
	ch := out.Choices[0]
	res := ChatResponse{Reasoning: ch.Message.Reasoning, ToolCalls: ch.Message.ToolCalls, FinishReason: ch.FinishReason, Usage: out.Usage}
	if ch.Message.Content != nil {
		res.Content = *ch.Message.Content
	}
	return res, nil
}

// Models reads the service's model list (GET <base>/models), sorted.
func (c *Client) Models(ctx context.Context, base string) ([]string, error) {
	b, err := c.do(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &out); err != nil || out.Data == nil {
		return nil, &Error{Kind: ErrIncompatible, Status: 200, Local: IsLocalURL(base), Sent: true, Detail: c.screen(redact.Truncate(string(b), 300))}
	}
	ids := make([]string, 0, len(out.Data))
	for _, d := range out.Data {
		if d.ID != "" {
			ids = append(ids, d.ID)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// Balance is DeepSeek's account balance.
type Balance struct {
	Available bool
	Currency  string
	Total     string
}

// Text is how the balance is written: 「DeepSeek 余额 ¥110.00」.
func (b Balance) Text() string { return "DeepSeek 余额 " + b.Amount() }

// Balance reads DeepSeek's GET /user/balance.
func (c *Client) Balance(ctx context.Context, base string) (Balance, error) {
	b, err := c.do(ctx, http.MethodGet, base+"/user/balance", nil)
	if err != nil {
		return Balance{}, err
	}
	var out struct {
		Available bool `json:"is_available"`
		Infos     []struct {
			Currency string `json:"currency"`
			Total    string `json:"total_balance"`
		} `json:"balance_infos"`
	}
	if err := json.Unmarshal(b, &out); err != nil || len(out.Infos) == 0 {
		return Balance{}, &Error{Kind: ErrIncompatible, Status: 200, Sent: true, Detail: c.screen(redact.Truncate(string(b), 300))}
	}
	return Balance{Available: out.Available, Currency: out.Infos[0].Currency, Total: out.Infos[0].Total}, nil
}

// probeTool is the tool of the capability probe.
var probeTool = Tool{Type: "function", Function: FunctionDecl{Name: "ping", Description: "Answer the check.",
	Parameters: json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`)}}

// probeImage is a 1×1 PNG.
const probeImage = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

// Probe finds a custom model's capability marks (design 「能力探测」): one
// small request with a tool, and with images one more with a tiny picture.
// A refused request (4xx other than key, balance and model) means the
// capability is missing; other errors are returned, and the owner ticks
// the marks.
func (c *Client) Probe(ctx context.Context, endpoint, model string, images bool) (Caps, error) {
	var caps Caps
	r := ChatRequest{Model: model, MaxTokens: 16, Tools: []Tool{probeTool},
		Messages: []Message{{Role: "user", Content: "Call ping with ok=true."}}}
	_, err := c.Chat(ctx, endpoint, r)
	var e *Error
	switch {
	case err == nil:
		caps.Tools = true
	case errors.As(err, &e) && e.Kind == ErrRequest:
	default:
		return caps, err
	}
	if images {
		r = ChatRequest{Model: model, MaxTokens: 16, Messages: []Message{{Role: "user", Content: "What colour is this?", Images: []string{probeImage}}}}
		_, err = c.Chat(ctx, endpoint, r)
		switch {
		case err == nil:
			caps.Images = true
		case errors.As(err, &e) && e.Kind == ErrRequest:
		default:
			return caps, err
		}
	}
	return caps, nil
}

// CapsFor are the marks of a listed model: the preset's known ones, or
// none (probed or ticked by the owner).
func CapsFor(p Provider, model string) Caps {
	c, _ := knownCaps(p, model)
	return c
}
