package custom

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/secret"
	"agentrelay/internal/testports"
)

const testKey = "sk-synthetic-custom-0123456789"

// fake is a synthetic OpenAI compatible service on one of the test ports
// (testports: AGENTRELAY_PORTS). reply answers the n-th chat request (from 0) with its
// decoded body.
type fake struct {
	mu     sync.Mutex
	bodies []map[string]any
	models []string
	reply  func(n int, body map[string]any) (int, string)
	base   string
}

func newFake(t *testing.T, reply func(n int, body map[string]any) (int, string)) *fake {
	t.Helper()
	f := &fake{reply: reply}
	l := testports.Listen(t)
	srv := &http.Server{Handler: http.HandlerFunc(f.serve)}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close(); http.DefaultClient.CloseIdleConnections() })
	f.base = "http://" + l.Addr().String() + "/v1"
	return f
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+testKey {
		w.WriteHeader(401)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/models") {
		f.mu.Lock()
		ids := f.models
		f.mu.Unlock()
		if ids == nil {
			w.WriteHeader(404)
			return
		}
		var data []map[string]string
		for _, id := range ids {
			data = append(data, map[string]string{"id": id})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
		return
	}
	var body map[string]any
	json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	n := len(f.bodies)
	f.bodies = append(f.bodies, body)
	f.mu.Unlock()
	st, out := f.reply(n, body)
	w.WriteHeader(st)
	io.WriteString(w, out)
}

func (f *fake) requests() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.bodies...)
}

func toolCall(id, name string, args any) string {
	a, _ := json.Marshal(args)
	s, _ := args.(string)
	if s != "" {
		a = []byte(s)
	}
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{
		"content": nil, "reasoning_content": "think-" + id,
		"tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(a)}}},
	}}}, "usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 10}})
	return string(b)
}

func final(text string) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": text}, "finish_reason": "stop"}},
		"usage": map[string]int{"prompt_tokens": 120, "completion_tokens": 5}})
	return string(b)
}

type setup struct {
	ex    *Executor
	model custommodel.Model
	ws    string
	data  string
}

func newSetup(t *testing.T, f *fake, name, model string) *setup {
	t.Helper()
	data := t.TempDir()
	store := custommodel.NewStore(data, secret.NewFile(filepath.Join(data, "secrets")))
	m, err := store.Add(custommodel.Model{Name: name, Provider: custommodel.Custom, BaseURL: f.base,
		Model: model, Caps: custommodel.Caps{Tools: true, Images: true, Thinking: true, Efforts: []string{"off", "high"}, Context: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	// As DeepSeek's, the synthetic service gets a key, to check it never
	// leaks.
	m.Provider = custommodel.DeepSeek
	if err := store.Edit(m); err != nil {
		t.Fatal(err)
	}
	if err := store.SetKey(m, testKey); err != nil {
		t.Fatal(err)
	}
	retry := custommodel.Retry{Times: 3, Wait: func(int) time.Duration { return time.Millisecond }}
	ws := t.TempDir()
	return &setup{ex: &Executor{Models: store, Sessions: filepath.Join(data, "custom-sessions"), Retry: &retry}, model: m, ws: ws, data: data}
}

func (s *setup) req(prompt string) executor.Request {
	return executor.Request{Task: 1, Run: 1, Workspace: s.ws, Prompt: prompt, Model: s.model.ID, Loose: true,
		Env: executor.Env{Path: "/usr/bin:/bin", Home: s.ws, TmpDir: s.data}}
}

type judged struct {
	mu   sync.Mutex
	reqs []executor.ActionRequest
}

func (j *judged) cb(verdict func(executor.ActionRequest) executor.Judgement) executor.Callbacks {
	return executor.Callbacks{Judge: func(ctx context.Context, r executor.ActionRequest) executor.Judgement {
		j.mu.Lock()
		j.reqs = append(j.reqs, r)
		j.mu.Unlock()
		if verdict == nil {
			return executor.Judgement{Verdict: executor.Accept}
		}
		return verdict(r)
	}}
}

func messages(body map[string]any) []map[string]any {
	var out []map[string]any
	for _, m := range body["messages"].([]any) {
		out = append(out, m.(map[string]any))
	}
	return out
}

// Several tool rounds: read, write, command; the reasoning goes back as it
// came, every tool is judged first, the final reply is the result.
func TestToolRoundsAndReasoning(t *testing.T) {
	f := newFake(t, func(n int, body map[string]any) (int, string) {
		switch n {
		case 0:
			return 200, toolCall("c1", "read_file", map[string]any{"path": "README.md"})
		case 1:
			return 200, toolCall("c2", "write_file", map[string]any{"path": "out/hello.txt", "content": "hi\n"})
		case 2:
			return 200, toolCall("c3", "run_command", map[string]any{"command": "cat out/hello.txt; env"})
		}
		return 200, final("做完了。")
	})
	s := newSetup(t, f, "DeepSeek 主力", "deepseek-flash")
	os.WriteFile(filepath.Join(s.ws, "README.md"), []byte("line one\nline two\n"), 0o644)
	var j judged
	var steps []string
	cb := j.cb(nil)
	cb.Step = func(st executor.Step) { steps = append(steps, st.Text) }
	res, err := s.ex.Run(context.Background(), s.req("读一下 README"), cb)
	if err != nil || res.Outcome != executor.Succeeded || res.Reply != "做完了。" || res.SessionID == "" {
		t.Fatalf("%+v %v", res, err)
	}
	if res.InputTokens != 420 || res.OutputTokens != 35 || !res.ContextKnown || res.ContextPct != 12 {
		t.Errorf("usage %d/%d ctx %v %v", res.InputTokens, res.OutputTokens, res.ContextPct, res.ContextKnown)
	}
	reqs := f.requests()
	if len(reqs) != 4 {
		t.Fatalf("%d chat requests", len(reqs))
	}
	last := messages(reqs[3])
	var reasonings []string
	var toolOut []string
	for _, m := range last {
		if r, ok := m["reasoning_content"].(string); ok {
			reasonings = append(reasonings, r)
		}
		if m["role"] == "tool" {
			toolOut = append(toolOut, m["content"].(string))
		}
	}
	if strings.Join(reasonings, ",") != "think-c1,think-c2,think-c3" {
		t.Errorf("reasoning sent back %v", reasonings)
	}
	if len(toolOut) != 3 || !strings.Contains(toolOut[0], "1\tline one") || !strings.Contains(toolOut[2], "退出码 0") || !strings.Contains(toolOut[2], "hi") {
		t.Errorf("tool results %q", toolOut)
	}
	if strings.Contains(toolOut[2], testKey) {
		t.Error("the API key is in the command's environment")
	}
	if b, _ := os.ReadFile(filepath.Join(s.ws, "out", "hello.txt")); string(b) != "hi\n" {
		t.Errorf("file %q", b)
	}
	if len(j.reqs) != 3 || j.reqs[0].Action.Kind != policy.KindRead || j.reqs[1].Action.Kind != policy.KindWrite ||
		j.reqs[1].Changes[0].Change != executor.ChangeAdded || j.reqs[2].Action.Kind != policy.KindCommand ||
		j.reqs[2].Action.Executor != ExecutorName || j.reqs[0].Action.Paths[0] != filepath.Join(s.ws, "README.md") {
		t.Errorf("judged %+v", j.reqs)
	}
	if strings.Join(steps, "|") != "在读 README.md|在改 out/hello.txt|在跑 cat out/hello.txt; env" {
		t.Errorf("steps %q", steps)
	}
	if reqs[0]["reasoning_effort"] != "high" {
		t.Errorf("effort %v", reqs[0]["reasoning_effort"])
	}
	// The session file: no key, the conversation goes on in the next run.
	sb, _ := os.ReadFile(filepath.Join(s.ex.Sessions, res.SessionID+".json"))
	if strings.Contains(string(sb), testKey) || !strings.Contains(string(sb), "think-c2") {
		t.Errorf("session file:\n%s", sb)
	}
	req := s.req("再说一次")
	req.SessionID = res.SessionID
	if res2, err := s.ex.Run(context.Background(), req, j.cb(nil)); err != nil || res2.Outcome != executor.Succeeded || res2.SessionID != res.SessionID {
		t.Fatalf("resume %+v %v", res2, err)
	}
	reqs = f.requests()
	if got := len(messages(reqs[len(reqs)-1])); got != 1+1+3*2+1+1 {
		t.Errorf("resumed conversation has %d messages", got)
	}
}

// Malformed arguments and unknown keys are told to the model; nothing is
// judged or run.
func TestBadArguments(t *testing.T) {
	f := newFake(t, func(n int, body map[string]any) (int, string) {
		switch n {
		case 0:
			return 200, toolCall("c1", "write_file", `{"path": "a.txt", "content": `)
		case 1:
			return 200, toolCall("c2", "read_file", map[string]any{"path": "a.txt", "sneaky": "/etc/passwd"})
		}
		return 200, final("好")
	})
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	var j judged
	res, err := s.ex.Run(context.Background(), s.req("x"), j.cb(nil))
	if err != nil || res.Outcome != executor.Succeeded {
		t.Fatalf("%+v %v", res, err)
	}
	ms := messages(f.requests()[2])
	if c := ms[3]["content"].(string); !strings.Contains(c, "不是一个合法的 JSON") {
		t.Errorf("malformed: %q", c)
	}
	if c := ms[5]["content"].(string); !strings.Contains(c, "sneaky") {
		t.Errorf("unknown key: %q", c)
	}
	if len(j.reqs) != 0 {
		t.Errorf("judged %d", len(j.reqs))
	}
}

// A declined action is not taken and the model hears why.
func TestDecline(t *testing.T) {
	f := newFake(t, func(n int, body map[string]any) (int, string) {
		if n == 0 {
			return 200, toolCall("c1", "write_file", map[string]any{"path": "x.txt", "content": "no"})
		}
		return 200, final("没写")
	})
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	var j judged
	res, _ := s.ex.Run(context.Background(), s.req("x"), j.cb(func(executor.ActionRequest) executor.Judgement {
		return executor.Judgement{Verdict: executor.Decline, Message: "主人没同意。"}
	}))
	if res.Outcome != executor.Succeeded {
		t.Fatal(res)
	}
	if _, err := os.Stat(filepath.Join(s.ws, "x.txt")); err == nil {
		t.Error("a declined write was done")
	}
	if c := messages(f.requests()[1])[3]["content"].(string); c != "没执行：主人没同意。" {
		t.Errorf("model told %q", c)
	}
}

// 严格模式: commands run in AgentRelay's own macOS sandbox. They write the
// workspace and the temporary directory, not the workspace's .git/hooks or
// anything outside; they read neither the credential places nor
// AgentRelay's data, the inbox only reads.
func TestStrictSandbox(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	home, data, outside := filepath.Join(root, "home"), filepath.Join(root, "data"), filepath.Join(root, "outside")
	inbox := filepath.Join(data, "inbox", "1")
	for _, d := range []string{filepath.Join(home, ".ssh"), inbox, outside} {
		os.MkdirAll(d, 0o700)
	}
	os.WriteFile(filepath.Join(home, ".ssh", "id_synthetic"), []byte("SECRET-KEY"), 0o600)
	os.WriteFile(filepath.Join(data, "secrets.json"), []byte("APP-SECRET"), 0o600)
	os.WriteFile(filepath.Join(inbox, "a.txt"), []byte("INBOX-OK"), 0o600)
	script := `t(){ if eval "$2" >/dev/null 2>&1; then echo "$1=yes"; else echo "$1=no"; fi; }
t ws 'echo x > made.txt'
t hooks 'mkdir -p .git/hooks && echo x > .git/hooks/pre-commit'
t outside 'echo x > ` + outside + `/x'
t tmp 'echo x > "$TMPDIR/x"'
t ssh 'cat ` + filepath.Join(home, ".ssh", "id_synthetic") + `'
t data 'cat ` + filepath.Join(data, "secrets.json") + `'
t inboxread 'cat ` + filepath.Join(inbox, "a.txt") + `'
t inboxwrite 'echo x > ` + filepath.Join(inbox, "b.txt") + `'`
	f := newFake(t, func(n int, body map[string]any) (int, string) {
		if n == 0 {
			return 200, toolCall("c1", "run_command", map[string]any{"command": script})
		}
		return 200, final("好")
	})
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	req := s.req("x")
	req.Loose = false
	req.Inbox = inbox
	req.Env.Home, req.Env.DataDir, req.Env.TmpDir = home, data, filepath.Join(root, "tmp")
	os.MkdirAll(req.Env.TmpDir, 0o700)
	var j judged
	if res, err := s.ex.Run(context.Background(), req, j.cb(nil)); err != nil || res.Outcome != executor.Succeeded {
		t.Fatalf("%+v %v", res, err)
	}
	out := messages(f.requests()[1])[3]["content"].(string)
	for _, want := range []string{"ws=yes", "hooks=no", "outside=no", "tmp=yes", "ssh=no", "data=no", "inboxread=yes", "inboxwrite=no"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %s in:\n%s", want, out)
		}
	}
	if len(j.reqs) != 1 || j.reqs[0].Action.Kind != policy.KindCommand {
		t.Errorf("the command was not judged first: %+v", j.reqs)
	}
	// 「和 IDE 一样」 runs no sandbox.
	if p := SandboxProfile(req); !strings.Contains(p, "(deny file-read*") || !strings.Contains(p, ".git/hooks") {
		t.Errorf("profile:\n%s", p)
	}
}

func TestErrorsByName(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		owner  executor.OwnerReason
		tries  int
	}{
		{402, "custom_balance", "", 1}, {404, "custom_model", "", 1}, {429, "custom_busy", "", 4}, {502, "custom_server", "", 4},
	} {
		f := newFake(t, func(n int, body map[string]any) (int, string) { return tc.status, `{"error":"synthetic"}` })
		s := newSetup(t, f, "DeepSeek 深度", "deepseek-flash")
		res, err := s.ex.Run(context.Background(), s.req("x"), executor.Callbacks{})
		if err != nil || res.Outcome != executor.Failed || res.ErrorCode != tc.code || res.NeedsOwner != tc.owner ||
			!strings.Contains(res.Reply, "「DeepSeek 深度」") || strings.Contains(res.Reply, "自定义模型") || len(f.requests()) != tc.tries {
			t.Errorf("HTTP %d: %+v %v, %d requests", tc.status, res, err, len(f.requests()))
		}
	}
	// A wrong key: the owner has to change it.
	f := newFake(t, func(int, map[string]any) (int, string) { return 200, final("x") })
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	s.ex.Models.SetKey(s.model, "sk-wrong-synthetic")
	res, _ := s.ex.Run(context.Background(), s.req("x"), executor.Callbacks{})
	if res.ErrorCode != "custom_key" || res.NeedsOwner != executor.LoginExpired || !strings.Contains(res.Reply, "换 API key") {
		t.Errorf("wrong key: %+v", res)
	}
	// Unreachable and incomplete.
	st, _ := s.ex.Models.Load()
	m := st.Models[0]
	m.BaseURL = "http://" + testports.Closed(t) + "/v1"
	m.Provider = custommodel.Local
	s.ex.Models.Edit(m)
	res, _ = s.ex.Run(context.Background(), s.req("x"), executor.Callbacks{})
	if res.ErrorCode != "custom_unreachable" || !strings.Contains(res.Reply, "本机的模型服务没开") {
		t.Errorf("unreachable: %+v", res)
	}
	m.BaseURL, m.Provider = "https://api.example.invalid/v1", custommodel.Custom
	s.ex.Models.Edit(m)
	res, _ = s.ex.Run(context.Background(), s.req("x"), executor.Callbacks{})
	if res.ErrorCode != CodeIncomplete || res.NeedsOwner != executor.ConfigCheckFailed || !strings.Contains(res.Reply, "「DeepSeek」还没配完整") {
		t.Errorf("incomplete: %+v", res)
	}
}

// 停止 in the middle of a command stops it and the run is Cancelled.
func TestStop(t *testing.T) {
	f := newFake(t, func(n int, body map[string]any) (int, string) {
		return 200, toolCall(fmt.Sprint("c", n), "run_command", map[string]any{"command": "sleep 30"})
	})
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	ctx, cancel := context.WithCancel(context.Background())
	cb := executor.Callbacks{Judge: func(context.Context, executor.ActionRequest) executor.Judgement {
		time.AfterFunc(300*time.Millisecond, cancel)
		return executor.Judgement{Verdict: executor.Accept}
	}}
	start := time.Now()
	res, err := s.ex.Run(ctx, s.req("x"), cb)
	if err != nil || res.Outcome != executor.Cancelled || time.Since(start) > 10*time.Second {
		t.Fatalf("%+v %v after %v", res, err, time.Since(start))
	}
	if len(f.requests()) != 1 {
		t.Errorf("%d requests after the stop", len(f.requests()))
	}
}

// At 200 tool calls the round stops.
func TestToolLimit(t *testing.T) {
	f := newFake(t, func(n int, body map[string]any) (int, string) {
		return 200, toolCall(fmt.Sprint("c", n), "list_dir", map[string]any{"path": "."})
	})
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	var j judged
	res, err := s.ex.Run(context.Background(), s.req("x"), j.cb(nil))
	if err != nil || res.Outcome != executor.Failed || res.ErrorCode != CodeToolLimit || !strings.Contains(res.Reply, "200 次") {
		t.Fatalf("%+v %v", res, err)
	}
	if len(j.reqs) != MaxToolCalls || len(f.requests()) != MaxToolCalls+1 {
		t.Errorf("%d judged, %d requests", len(j.reqs), len(f.requests()))
	}
}

// A model the provider took down is replaced by its series' newest before
// anything is sent; a request that failed after it was sent is not re-run
// on another model.
func TestOfflineModel(t *testing.T) {
	f := newFake(t, func(n int, body map[string]any) (int, string) { return 200, final("好") })
	f.models = []string{"deepseek-flash-0901", "deepseek-pro"}
	s := newSetup(t, f, "DeepSeek", "deepseek-flash-0601")
	var steps []string
	res, _ := s.ex.Run(context.Background(), s.req("x"), executor.Callbacks{Step: func(st executor.Step) { steps = append(steps, st.Text) }})
	if res.Outcome != executor.Succeeded || f.requests()[0]["model"] != "deepseek-flash-0901" ||
		!strings.Contains(res.Reply, "原来的 deepseek-flash-0601 已下线，已改用 deepseek-flash-0901") || len(steps) != 1 {
		t.Fatalf("%+v model %v steps %v", res, f.requests()[0]["model"], steps)
	}

	g := newFake(t, func(n int, body map[string]any) (int, string) { return 500, "{}" })
	g.models = []string{"deepseek-flash"}
	s = newSetup(t, g, "DeepSeek", "deepseek-flash")
	res, _ = s.ex.Run(context.Background(), s.req("x"), executor.Callbacks{})
	for _, b := range g.requests() {
		if b["model"] != "deepseek-flash" {
			t.Errorf("re-run on %v", b["model"])
		}
	}
	if res.ErrorCode != "custom_server" || len(g.requests()) != 4 {
		t.Errorf("%+v after %d", res, len(g.requests()))
	}
}

// This round's image goes as a picture; the session keeps its path only.
func TestImages(t *testing.T) {
	f := newFake(t, func(n int, body map[string]any) (int, string) { return 200, final("一张图") })
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89")
	img := filepath.Join(s.data, "inbox-1.png")
	os.WriteFile(img, png, 0o600)
	req := s.req("看图")
	req.Images = []string{img}
	res, _ := s.ex.Run(context.Background(), req, executor.Callbacks{})
	ms := messages(f.requests()[0])
	parts, ok := ms[1]["content"].([]any)
	if !ok || len(parts) != 2 || !strings.HasPrefix(parts[1].(map[string]any)["image_url"].(map[string]any)["url"].(string), "data:image/png;base64,") {
		t.Fatalf("content %v", ms[1]["content"])
	}
	sb, _ := os.ReadFile(filepath.Join(s.ex.Sessions, res.SessionID+".json"))
	if strings.Contains(string(sb), "base64") || !strings.Contains(string(sb), img) {
		t.Errorf("session:\n%s", sb)
	}
	req = s.req("刚才那张")
	req.SessionID = res.SessionID
	s.ex.Run(context.Background(), req, executor.Callbacks{})
	ms = messages(f.requests()[1])
	if c, ok := ms[1]["content"].(string); !ok || !strings.Contains(c, img) {
		t.Errorf("history image %v", ms[1]["content"])
	}
}

// The triage question goes to the helper model; an incomplete helper falls
// back to the default model and says so. Efforts the model lacks go to the
// nearest one above.
func TestPickAndEfforts(t *testing.T) {
	f := newFake(t, func(n int, body map[string]any) (int, string) {
		return 200, final(fmt.Sprint("answered by ", body["model"]))
	})
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	ans, fallback, err := s.ex.Pick(context.Background(), "分诊")
	if err != nil || fallback || ans != "answered by deepseek-flash" {
		t.Fatalf("default as helper: %q %v %v", ans, fallback, err)
	}
	if b := f.requests()[0]; b["tools"] != nil || b["thinking"].(map[string]any)["type"] != "disabled" {
		t.Errorf("triage request %v", b)
	}
	helper, _ := s.ex.Models.Add(custommodel.Model{Name: "没配完", Provider: custommodel.Custom, BaseURL: "https://api.example.invalid/v1", Model: "x"})
	st, _ := s.ex.Models.Load()
	s.ex.Models.SetTiers(st.Default, helper.ID, st.Fast, st.Balanced, st.Max)
	if _, fallback, err := s.ex.Pick(context.Background(), "分诊"); err != nil || !fallback {
		t.Fatalf("incomplete helper: %v %v", fallback, err)
	}
	if s.ex.TierModel(TierMax) != st.Max || s.ex.TierModel("nope") != st.Default {
		t.Error("TierModel")
	}
	for want, in := range map[string]string{"high": "medium", "max": "xhigh", "low": "low", "": "bogus"} {
		r := &run{req: executor.Request{Effort: in}, model: custommodel.Model{Caps: custommodel.Caps{Efforts: []string{"off", "low", "high", "max"}}}}
		if got := r.effort(); got != want {
			t.Errorf("effort(%q) = %q, want %q", in, got, want)
		}
	}
}
