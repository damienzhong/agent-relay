package custommodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"agentrelay/internal/secret"
)

// Edge cases of the store, the names, the addresses, the request body and
// the monitor: data that must stay right, limits, errors and interruptions.

// localBase is Ollama's address.
const localBase = "http://localhost:11434/v1"

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	return NewStore(dir, secret.NewFile(filepath.Join(dir, "secrets"))), dir
}

func mustAdd(t *testing.T, s *Store, m Model) Model {
	t.Helper()
	out, err := s.Add(m)
	if err != nil {
		t.Fatalf("Add(%+v): %v", m, err)
	}
	return out
}

// Keys is read on every outgoing message while the console may add or
// rename a model: the two must never wait on each other for good.
func TestStoreKeysWhileChanging(t *testing.T) {
	s, _ := newTestStore(t)
	m := mustAdd(t, s, Model{Name: "DeepSeek", Provider: DeepSeek, BaseURL: DeepSeekBase, Model: "deepseek-flash"})
	if err := s.SetKey(m, "sk-synthetic-one"); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	stop := atomic.Bool{}
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				_ = s.Keys()
			}
		}()
	}
	go func() {
		for i := 0; i < 200; i++ {
			if _, err := s.Rename(m.ID, fmt.Sprintf("DeepSeek %d", i)); err != nil {
				t.Errorf("rename %d: %v", i, err)
				break
			}
		}
		stop.Store(true)
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("Keys and Rename are stuck waiting on each other (lock order)")
	}
	if got := s.Keys(); len(got) != 1 || got[0] != "sk-synthetic-one" {
		t.Fatalf("Keys after the changes = %v", got)
	}
}

// The configuration file is private, holds no key, and survives a
// reload exactly.
func TestStoreFileRoundTrip(t *testing.T) {
	s, dir := newTestStore(t)
	a := mustAdd(t, s, Model{Name: "DeepSeek 主力", Provider: DeepSeek, BaseURL: DeepSeekBase, Model: "deepseek-flash",
		Caps: CapsFor(DeepSeek, "deepseek-flash"), MaxOutput: 8192})
	b := mustAdd(t, s, Model{Name: "本机 Qwen", Provider: Local, BaseURL: localBase, Model: "qwen3:8b"})
	if err := s.SetKey(a, "  Bearer sk-synthetic-roundtrip  "); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTiers(a.ID, b.ID, b.ID, a.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", fi.Mode().Perm())
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "sk-synthetic") {
		t.Fatalf("the key is in %s:\n%s", FileName, raw)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("a temporary file is left behind: %v", err)
	}
	if got := s.Key(a); got != "sk-synthetic-roundtrip" {
		t.Errorf("Key = %q, want the cleaned key", got)
	}
	if got := s.Key(b); got != "" {
		t.Errorf("a local model has a key: %q", got)
	}
	// A new store on the same directory reads the same settings.
	again := NewStore(dir, secret.NewFile(filepath.Join(dir, "secrets")))
	st, err := again.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Default != a.ID || st.Helper != b.ID || st.Fast != b.ID || st.Balanced != a.ID || st.Max != a.ID {
		t.Errorf("tiers after reload = %+v", st)
	}
	got, ok := st.Model(a.ID)
	if !ok || got.Name != "DeepSeek 主力" || got.MaxOutput != 8192 || got.Effort != "high" || !got.Caps.Thinking {
		t.Errorf("model after reload = %+v", got)
	}
	if !again.Complete(got) {
		t.Error("the model with its key is not complete after reload")
	}
}

// A damaged configuration file is reported and never overwritten by a
// change, so nothing the owner set is lost.
func TestStoreDamagedFile(t *testing.T) {
	s, dir := newTestStore(t)
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte(`{"models": [`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); err == nil {
		t.Fatal("Load of a damaged file gave no error")
	}
	if _, err := s.Add(Model{Name: "x", Provider: Local, BaseURL: localBase, Model: "m"}); err == nil {
		t.Fatal("Add over a damaged file gave no error")
	}
	if b, _ := os.ReadFile(path); string(b) != `{"models": [` {
		t.Fatalf("the damaged file was overwritten: %q", b)
	}
	if s.Name("cm-x") != "" || s.Keys() != nil || s.AutoComplete() {
		t.Error("a damaged file must read as nothing usable")
	}
}

// Delete moves the default, the helper and the tiers to the model that
// takes the place, and the key goes with the provider's last model.
func TestStoreDeleteReassigns(t *testing.T) {
	s, _ := newTestStore(t)
	a := mustAdd(t, s, Model{Name: "A", Provider: DeepSeek, BaseURL: DeepSeekBase, Model: "deepseek-flash"})
	b := mustAdd(t, s, Model{Name: "B", Provider: DeepSeek, BaseURL: DeepSeekBase, Model: "deepseek-v4-pro"})
	c := mustAdd(t, s, Model{Name: "C", Provider: Local, BaseURL: localBase, Model: "qwen"})
	if err := s.SetKey(a, "sk-synthetic-shared"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTiers(a.ID, b.ID, c.ID, b.ID, a.ID); err != nil {
		t.Fatal(err)
	}

	// The helper B goes: its places move to the default A; the helper,
	// now the same as the default, is cleared.
	next, err := s.Delete(b.ID)
	if err != nil || next != a.ID {
		t.Fatalf("Delete(B) = %q, %v; want A", next, err)
	}
	st, _ := s.Load()
	if st.Default != a.ID || st.Helper != "" || st.Fast != c.ID || st.Balanced != a.ID || st.Max != a.ID {
		t.Fatalf("after deleting B: %+v", st)
	}
	if s.Key(a) != "sk-synthetic-shared" {
		t.Fatal("the DeepSeek key went while A still uses it")
	}

	// The default A goes: the first model left (C) takes every place, and
	// the DeepSeek key goes with DeepSeek's last model.
	next, err = s.Delete(a.ID)
	if err != nil || next != c.ID {
		t.Fatalf("Delete(A) = %q, %v; want C", next, err)
	}
	st, _ = s.Load()
	if st.Default != c.ID || st.Fast != c.ID || st.Balanced != c.ID || st.Max != c.ID {
		t.Fatalf("after deleting A: %+v", st)
	}
	if k, err := secret.NewFile(filepath.Dir(s.path)+"/secrets").Get(KeyService, "deepseek"); err == nil && k != "" {
		t.Fatalf("the DeepSeek key is still kept after its last model went: %q", k)
	}
	for _, k := range s.Keys() {
		if k == "sk-synthetic-shared" {
			t.Fatal("Keys still screens a deleted key")
		}
	}

	// The last model goes: nothing is left to point at.
	next, err = s.Delete(c.ID)
	if err != nil || next != "" {
		t.Fatalf("Delete(C) = %q, %v", next, err)
	}
	st, _ = s.Load()
	if len(st.Models) != 0 || st.Default != "" || st.Fast != "" || st.Balanced != "" || st.Max != "" {
		t.Fatalf("after deleting every model: %+v", st)
	}
	if _, err := s.Delete(c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting twice: %v, want ErrNotFound", err)
	}
}

func TestStoreRenameEditTiersErrors(t *testing.T) {
	s, _ := newTestStore(t)
	a := mustAdd(t, s, Model{Name: "Alpha", Provider: Local, BaseURL: localBase, Model: "m1"})
	mustAdd(t, s, Model{Name: "Beta", Provider: Local, BaseURL: localBase, Model: "m2"})

	if _, err := s.Rename(a.ID, "  ALPHA  "); err != nil {
		t.Errorf("renaming to its own name in other case: %v", err)
	}
	for name, want := range map[string]error{
		"beta": ErrNameTaken, "kiro": ErrNameTaken, "openai codex": ErrNameTaken, AutoName: ErrNameTaken,
		"   ": ErrNameEmpty, strings.Repeat("深", MaxNameLen+1): ErrNameLong,
	} {
		if _, err := s.Rename(a.ID, name); !errors.Is(err, want) {
			t.Errorf("Rename(%q) = %v, want %v", name, err, want)
		}
	}
	if got, err := s.Rename(a.ID, strings.Repeat("深", MaxNameLen)); err != nil || utf8.RuneCountInString(got.Name) != MaxNameLen {
		t.Errorf("a name of exactly %d characters: %+v, %v", MaxNameLen, got, err)
	}
	if got, _ := s.Rename(a.ID, " DeepSeek \t  主力 "); got.Name != "DeepSeek 主力" || got.ID != a.ID {
		t.Errorf("rename keeps the ID and folds spaces: %+v", got)
	}
	if _, err := s.Rename("cm-gone", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Rename of a missing model: %v", err)
	}

	// Edit keeps the ID and the name whatever the edit carries.
	e := a
	e.Name, e.Model, e.MaxOutput = "Hijack", "m9", 4096
	if err := s.Edit(e); err != nil {
		t.Fatal(err)
	}
	st, _ := s.Load()
	got, _ := st.Model(a.ID)
	if got.Name != "DeepSeek 主力" || got.Model != "m9" || got.MaxOutput != 4096 {
		t.Errorf("after Edit: %+v", got)
	}
	if err := s.Edit(Model{ID: "cm-gone"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Edit of a missing model: %v", err)
	}

	// SetTiers with an unknown ID changes nothing.
	before, _ := s.Load()
	if err := s.SetTiers(a.ID, "", "cm-gone", a.ID, a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetTiers with a missing model: %v", err)
	}
	after, _ := s.Load()
	if after.Fast != before.Fast || after.Default != before.Default {
		t.Errorf("a refused SetTiers changed the tiers: %+v → %+v", before, after)
	}

	// A model without a model ID is refused and nothing is saved.
	if _, err := s.Add(Model{Name: "Empty", Provider: Local, BaseURL: localBase, Model: "  "}); err == nil {
		t.Error("Add without a model ID gave no error")
	}
	if st, _ := s.Load(); len(st.Models) != 2 {
		t.Errorf("a refused Add saved a model: %d models", len(st.Models))
	}
	if err := s.SetKey(Model{Provider: Custom, BaseURL: ""}, "k"); err == nil {
		t.Error("SetKey without an address gave no error")
	}
	if err := s.SetKey(a, "  Bearer   "); err == nil {
		t.Error("SetKey of an empty key gave no error")
	}
}

// Suggested names stay within the limit and unique, however many models
// share the start, and the suggestion always ends.
func TestSuggestNameLimits(t *testing.T) {
	long := strings.Repeat("q", 40)
	var models []Model
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 120; i++ {
			n := SuggestName(Custom, long, models)
			if utf8.RuneCountInString(n) > MaxNameLen {
				t.Errorf("suggestion %d is %d characters: %q", i, utf8.RuneCountInString(n), n)
				return
			}
			if err := CheckName(n, models, ""); err != nil {
				t.Errorf("suggestion %d %q is not usable: %v", i, n, err)
				return
			}
			models = append(models, Model{ID: fmt.Sprint(i), Name: n})
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("SuggestName never ends once the numbered names get too long")
	}
	if got := SuggestName(DeepSeek, "deepseek-flash", nil); got != "DeepSeek" {
		t.Errorf("first DeepSeek name = %q", got)
	}
	if got := SuggestName(Custom, "Kiro", nil); got != "Kiro 2" {
		t.Errorf("a model named like another assistant = %q, want Kiro 2", got)
	}
}

func TestCleanURLMore(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
		bad  bool
	}{
		{in: "HTTPS://API.Example.com/V1/", want: "https://API.Example.com/V1"},
		{in: "localhost:11434/v1", want: "http://localhost:11434/v1"},
		{in: "127.0.0.1:8080/v1/chat/completions?x=1#frag", want: "http://127.0.0.1:8080/v1"},
		{in: "[::1]:11434", want: "http://[::1]:11434"},
		{in: "api.example.com/v1/chat/completions/", want: "https://api.example.com/v1"},
		{in: "https://u:p@api.example.com", bad: true},
		{in: "ftp://api.example.com", bad: true},
		{in: "https://", bad: true},
		{in: " \t ", bad: true},
		{in: "http://exa mple.com", bad: true},
	} {
		got, err := CleanURL(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("CleanURL(%q) = %q, want an error", c.in, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("CleanURL(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	m := Model{BaseURL: "https://api.example.com/v1"}
	if m.Endpoint() != "https://api.example.com/v1/chat/completions" || m.Base() != "https://api.example.com/v1" {
		t.Errorf("Endpoint %q Base %q", m.Endpoint(), m.Base())
	}
}

// The provider is read from the address: one form for every model.
func TestProviderOf(t *testing.T) {
	for in, want := range map[string]Provider{
		"https://api.deepseek.com":     DeepSeek,
		"https://API.DeepSeek.com/v1":  DeepSeek,
		"http://localhost:11434/v1":    Local,
		"http://127.0.0.1:8000/v1":     Local,
		"https://api.example.com/v1":   Custom,
		"https://deepseek.example.com": Custom,
	} {
		if got := ProviderOf(in); got != want {
			t.Errorf("ProviderOf(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Where(Model{Provider: Custom, BaseURL: "https://dashscope.example.com/compatible-mode/v1"}); got != "dashscope.example.com" {
		t.Errorf("Where custom = %q", got)
	}
	if Where(Model{Provider: DeepSeek, BaseURL: DeepSeekBase}) != "DeepSeek" || Where(Model{Provider: Local, BaseURL: "http://localhost:11434/v1"}) != "本机" {
		t.Error("Where of DeepSeek or a local service")
	}
}

func TestKeyAccountAndNeedsKey(t *testing.T) {
	for _, c := range []struct {
		m     Model
		acct  string
		needs bool
	}{
		{Model{Provider: DeepSeek, BaseURL: "https://other.example"}, "deepseek", true},
		{Model{Provider: Custom, BaseURL: "https://API.Example.com:8443/v1"}, "custom:api.example.com:8443", true},
		{Model{Provider: Custom, BaseURL: "http://localhost:8000/v1"}, "custom:localhost:8000", false},
		{Model{Provider: Local, BaseURL: localBase}, "custom:localhost:11434", false},
		{Model{Provider: Custom, BaseURL: "::bad"}, "", true},
	} {
		if got := c.m.KeyAccount(); got != c.acct {
			t.Errorf("KeyAccount(%s) = %q, want %q", c.m.BaseURL, got, c.acct)
		}
		if got := c.m.NeedsKey(); got != c.needs {
			t.Errorf("NeedsKey(%s %s) = %v", c.m.Provider, c.m.BaseURL, got)
		}
	}
}

// DeepSeek's documented models (api-docs.deepseek.com, Models & Pricing):
// deepseek-flash takes images, deepseek-v4-pro does not; both think with
// the efforts low, high and max, and thinking can be turned off.
func TestDeepSeekCapsMatchTheDocs(t *testing.T) {
	flash := CapsFor(DeepSeek, "deepseek-flash")
	if !flash.Tools || !flash.Thinking || !flash.Images {
		t.Errorf("deepseek-flash caps = %+v", flash)
	}
	pro := CapsFor(DeepSeek, "deepseek-v4-pro")
	if !pro.Tools || !pro.Thinking {
		t.Errorf("deepseek-v4-pro caps = %+v", pro)
	}
	if pro.Images {
		t.Error("deepseek-v4-pro is marked as seeing images; DeepSeek's docs say Vision: Not supported, so pictures sent to it are refused")
	}
	if strings.Join(flash.Efforts, ",") != "off,low,high,max" {
		t.Errorf("efforts = %v", flash.Efforts)
	}
	if DefaultEffort(flash) != "high" {
		t.Errorf("default effort = %q, want high (DeepSeek's default)", DefaultEffort(flash))
	}
	if c := CapsFor(Custom, "deepseek-flash"); c.Tools || c.Images {
		t.Errorf("a custom address gets preset caps: %+v", c)
	}
}

// The request body is OpenAI's: reasoning_effort only ("none" turns
// thinking off, as DeepSeek's reference documents), never DeepSeek's own
// thinking object.
func TestChatBodyFields(t *testing.T) {
	body := func(r ChatRequest) map[string]any {
		t.Helper()
		b, err := r.body()
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	msgs := []Message{{Role: "user", Content: "hi"}}
	for _, c := range []struct {
		effort string
		want   string // "" none
	}{
		{"off", "none"}, {"low", "low"}, {"high", "high"}, {"max", "max"}, {"", ""},
	} {
		m := body(ChatRequest{Model: "deepseek-flash", Effort: c.effort, Messages: msgs})
		if got, _ := m["reasoning_effort"].(string); got != c.want {
			t.Errorf("effort %q: reasoning_effort = %v, want %q", c.effort, m["reasoning_effort"], c.want)
		}
		if _, ok := m["thinking"]; ok {
			t.Errorf("effort %q: a thinking object was sent", c.effort)
		}
		if m["stream"] != false {
			t.Errorf("stream = %v", m["stream"])
		}
		if _, ok := m["tools"]; ok {
			t.Error("tools sent without tools")
		}
		if _, ok := m["max_tokens"]; ok {
			t.Error("max_tokens sent as 0")
		}
	}
	// Messages: reasoning_content goes back as it came; an empty one is
	// left out; images make content parts.
	b, _ := json.Marshal([]Message{
		{Role: "assistant", Content: "", Reasoning: "why", ToolCalls: []ToolCall{{ID: "c1", Type: "function", Function: FunctionCall{Name: "f", Arguments: "{}"}}}},
		{Role: "tool", ToolCallID: "c1", Content: "ok"},
		{Role: "user", Content: "look", Images: []string{"data:image/png;base64,AA=="}},
	})
	var wire []map[string]any
	_ = json.Unmarshal(b, &wire)
	if wire[0]["reasoning_content"] != "why" || wire[0]["content"] != "" {
		t.Errorf("assistant message = %v", wire[0])
	}
	if _, ok := wire[1]["reasoning_content"]; ok || wire[1]["tool_call_id"] != "c1" {
		t.Errorf("tool message = %v", wire[1])
	}
	parts, _ := wire[2]["content"].([]any)
	if len(parts) != 2 {
		t.Fatalf("user content parts = %v", wire[2]["content"])
	}
	if p, _ := parts[1].(map[string]any); p["type"] != "image_url" {
		t.Errorf("image part = %v", parts[1])
	}
}

// Retries: a 5xx is tried Times+1 times; 4xx other than 429 never again;
// Retry-After is honoured; stopping during the wait returns at once.
func TestClientRetryLimitsAndStop(t *testing.T) {
	var hits atomic.Int32
	status := atomic.Int32{}
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if st := int(status.Load()); st == 429 {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(st)
			return
		} else {
			w.WriteHeader(st)
		}
		io.WriteString(w, `{"error":{"message":"echo sk-synthetic-secret-123"}}`)
	})
	c := &Client{Key: "sk-synthetic-secret-123", Retry: fast}
	for _, c2 := range []struct {
		st   int
		kind Kind
		hits int32
	}{
		{503, ErrServer, 4}, {500, ErrServer, 4}, {400, ErrRequest, 1}, {422, ErrRequest, 1},
		{401, ErrKey, 1}, {403, ErrKey, 1}, {402, ErrBalance, 1}, {404, ErrModel, 1},
	} {
		hits.Store(0)
		status.Store(int32(c2.st))
		_, err := c.Chat(context.Background(), base+"/chat/completions", ChatRequest{Model: "m"})
		var e *Error
		if !errors.As(err, &e) || e.Kind != c2.kind || e.Status != c2.st || !e.Sent {
			t.Errorf("HTTP %d: %v, want kind %s", c2.st, err, c2.kind)
			continue
		}
		if hits.Load() != c2.hits {
			t.Errorf("HTTP %d tried %d times, want %d", c2.st, hits.Load(), c2.hits)
		}
		if strings.Contains(e.Detail, "sk-synthetic-secret-123") || strings.Contains(e.Error(), "sk-synthetic-secret-123") {
			t.Errorf("HTTP %d: the key is in the error: %s", c2.st, e.Detail)
		}
	}

	// 429 with Retry-After: 30 → the wait is 30 s; stopping returns at once.
	status.Store(429)
	hits.Store(0)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for hits.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := c.Chat(ctx, base+"/chat/completions", ChatRequest{Model: "m"})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("stopped during the wait: %v, want context.Canceled", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("stopping during the Retry-After wait took %v", d)
	}
	if hits.Load() != 1 {
		t.Errorf("429 tried %d times before the stop, want 1", hits.Load())
	}
}

func TestRetryWait(t *testing.T) {
	r := Retry{}
	for _, c := range []struct {
		try   int
		after string
		want  time.Duration
	}{
		{0, "", time.Second}, {1, "", 2 * time.Second}, {2, "", 4 * time.Second},
		{0, "0", 0}, {0, "30", 30 * time.Second}, {0, "31", time.Second}, {0, "-1", time.Second},
		{1, "Wed, 21 Oct 2026 07:28:00 GMT", 2 * time.Second},
	} {
		if got := r.wait(c.try, c.after); got != c.want {
			t.Errorf("wait(%d, %q) = %v, want %v", c.try, c.after, got, c.want)
		}
	}
}

// Answers that are 200 but not a chat completion are 「返回格式不对」, and
// a null content is an empty reply, not a failure.
func TestChatOddAnswers(t *testing.T) {
	answer := atomic.Value{}
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, answer.Load().(string))
	})
	c := &Client{Retry: fast}
	for _, bad := range []string{`<html>login</html>`, `{"choices":[]}`, `{}`, `[1,2]`, ``} {
		answer.Store(bad)
		_, err := c.Chat(context.Background(), base+"/chat/completions", ChatRequest{Model: "m"})
		var e *Error
		if !errors.As(err, &e) || e.Kind != ErrIncompatible || !e.Local {
			t.Errorf("answer %q: %v, want incompatible (local)", bad, err)
		}
	}
	answer.Store(`{"choices":[{"message":{"content":null,"tool_calls":[{"id":"a","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":7,"completion_tokens":3}}`)
	res, err := c.Chat(context.Background(), base+"/chat/completions", ChatRequest{Model: "m"})
	if err != nil || res.Content != "" || len(res.ToolCalls) != 1 || res.Usage.Input != 7 || res.Usage.Output != 3 || res.FinishReason != "tool_calls" {
		t.Errorf("null content with a tool call: %+v, %v", res, err)
	}
	// A model list without data is incompatible; an empty one is not.
	answer.Store(`{"object":"list"}`)
	if _, err := c.Models(context.Background(), base); err == nil {
		t.Error("a model list without data gave no error")
	}
	answer.Store(`{"object":"list","data":[{"id":"b"},{"id":""},{"id":"a"}]}`)
	if ids, err := c.Models(context.Background(), base); err != nil || strings.Join(ids, ",") != "a,b" {
		t.Errorf("Models = %v, %v; want sorted, empty IDs dropped", ids, err)
	}
	answer.Store(`{"is_available":true,"balance_infos":[]}`)
	if _, err := c.Balance(context.Background(), base); err == nil {
		t.Error("a balance without infos gave no error")
	}
}

func TestBalanceAmount(t *testing.T) {
	for _, c := range []struct {
		b    Balance
		want string
	}{
		{Balance{Currency: "CNY", Total: "110.00"}, "¥110.00"},
		{Balance{Currency: "USD", Total: "0.50"}, "$0.50"},
		{Balance{Currency: "EUR", Total: "3"}, "EUR 3"},
	} {
		if got := c.b.Amount(); got != c.want {
			t.Errorf("Amount(%+v) = %q, want %q", c.b, got, c.want)
		}
	}
	for _, c := range []struct {
		s    State
		want string
	}{
		{State{Complete: false, Err: &Error{Kind: ErrKey}}, "没配完整：没填接口地址或 API key"},
		{State{Complete: true, Err: &Error{Kind: ErrUnreachable, Local: true}}, "连不上：本机的模型服务没开"},
		{State{Complete: true, Balance: &Balance{Available: false, Currency: "CNY", Total: "0.00"}}, "余额不足，充值后才能用"},
		{State{Complete: true, Balance: &Balance{Available: true, Currency: "CNY", Total: "1.00"}}, "余额 ¥1.00"},
		{State{Complete: true}, "能用"},
	} {
		if got := c.s.Text(); got != c.want {
			t.Errorf("State.Text(%+v) = %q, want %q", c.s, got, c.want)
		}
	}
}

// The monitor marks a model only after FailuresShown failed checks in a
// row, clears it on the first good one, reads the balance every
// BalanceEvery (at once when forced), and checks one account once.
func TestMonitorThresholdsAndPeriods(t *testing.T) {
	var fail atomic.Bool
	var lists, balances atomic.Int32
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/models"):
			lists.Add(1)
			if fail.Load() {
				w.WriteHeader(401)
				return
			}
			io.WriteString(w, `{"data":[{"id":"deepseek-flash"}]}`)
		case strings.HasSuffix(r.URL.Path, "/user/balance"):
			balances.Add(1)
			io.WriteString(w, `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"9.90"}]}`)
		}
	})
	s, _ := newTestStore(t)
	a := mustAdd(t, s, Model{Name: "A", Provider: DeepSeek, BaseURL: base, Model: "deepseek-flash"})
	mustAdd(t, s, Model{Name: "B", Provider: DeepSeek, BaseURL: base, Model: "deepseek-v4-pro"})
	mustAdd(t, s, Model{Name: "No key", Provider: Custom, BaseURL: "https://nokey.example/v1", Model: "x"})
	if err := s.SetKey(a, "sk-synthetic-monitor"); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	mo := &Monitor{Store: s, Now: func() time.Time { return now }}
	ctx := context.Background()

	mo.Check(ctx, false)
	if lists.Load() != 1 || balances.Load() != 1 {
		t.Fatalf("first check: %d lists, %d balances; want one each (A and B share an account, No key is skipped)", lists.Load(), balances.Load())
	}
	b, ok := mo.Balance()
	if !ok || b.Text() != "DeepSeek 余额 ¥9.90" {
		t.Fatalf("Balance = %+v, %v", b, ok)
	}
	now = now.Add(BalanceEvery - time.Second)
	mo.Check(ctx, false)
	if balances.Load() != 1 {
		t.Errorf("balance read again before %v", BalanceEvery)
	}
	now = now.Add(time.Second)
	mo.Check(ctx, false)
	if balances.Load() != 2 {
		t.Errorf("balance not read after %v", BalanceEvery)
	}
	mo.Check(ctx, true)
	if balances.Load() != 3 {
		t.Error("a forced check did not read the balance")
	}

	fail.Store(true)
	mo.Check(ctx, false)
	if st := mo.States(); st[0].Err != nil || st[0].Text() != "余额 ¥9.90" {
		t.Errorf("one failure is shown: %+v", st[0])
	}
	mo.Check(ctx, false)
	st := mo.States()
	if st[0].Err == nil || st[0].Err.Kind != ErrKey || st[1].Err == nil {
		t.Fatalf("two failures in a row are not shown: %+v", st)
	}
	if st[0].Text() != "API key 不对或已失效" {
		t.Errorf("state text = %q", st[0].Text())
	}
	if st[2].Complete || st[2].Text() != "没配完整：没填接口地址或 API key" {
		t.Errorf("the model without a key: %+v", st[2])
	}
	fail.Store(false)
	mo.Check(ctx, false)
	if st := mo.States(); st[0].Err != nil {
		t.Errorf("a good check did not clear the error: %+v", st[0])
	}
}

// A check already under way is not started twice (「再查一次」 pressed
// while the minute's check runs), and a stopped check leaves no mark.
func TestMonitorOneCheckAtATime(t *testing.T) {
	release := make(chan struct{})
	var lists atomic.Int32
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		lists.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, `{"data":[{"id":"m"}]}`)
	})
	s, _ := newTestStore(t)
	mustAdd(t, s, Model{Name: "L", Provider: Local, BaseURL: base, Model: "m"})
	mo := &Monitor{Store: s}
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan struct{})
	go func() { mo.Check(ctx, true); close(first) }()
	for lists.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	mo.Check(context.Background(), true) // returns at once
	if lists.Load() != 1 {
		t.Errorf("a second check ran while the first was under way: %d requests", lists.Load())
	}
	cancel()
	<-first
	close(release)
	if st := mo.States(); len(st) != 1 || st[0].Err != nil {
		t.Errorf("a stopped check left a mark: %+v", st)
	}
	mo.Check(context.Background(), true)
	if lists.Load() != 2 {
		t.Errorf("the next check after a stopped one did not run: %d requests", lists.Load())
	}
}

func TestFamilyAndReplacementTable(t *testing.T) {
	for _, c := range []struct{ in, fam string }{
		{"deepseek-flash", "deepseek"}, {"deepseek-flash-0901", "deepseek-flash"}, {"deepseek-v4-pro", "deepseek"},
		{"qwen3:8b", "qwen3:8b"}, {"gpt-4o-mini", "gpt"}, {"", ""}, {"-x", "-x"},
	} {
		if got := Family(c.in); got != c.fam {
			t.Errorf("Family(%q) = %q, want %q", c.in, got, c.fam)
		}
	}
	if got := Replacement("deepseek-flash-0901", []string{"deepseek-flash-1214", "deepseek-flash-1001", "other"}); got != "deepseek-flash-1214" {
		t.Errorf("Replacement = %q, want the newest of the series", got)
	}
	if got := Replacement("qwen3:8b", []string{"llama3"}); got != "" {
		t.Errorf("Replacement across series = %q", got)
	}
}
