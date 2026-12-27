package custom

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/executor"
)

// Edge cases of the executor: interrupted rounds and their sessions, the
// tool limit, the tools' arguments and limits, economy mode and efforts.

// pairingError is what an OpenAI compatible API refuses (DeepSeek: HTTP
// 400): an assistant message with tool_calls not followed by one tool
// message for each call.
func pairingError(msgs []map[string]any) string {
	for i, m := range msgs {
		calls, _ := m["tool_calls"].([]any)
		if m["role"] != "assistant" || len(calls) == 0 {
			continue
		}
		answered := map[string]bool{}
		for _, n := range msgs[i+1:] {
			if n["role"] != "tool" {
				break
			}
			id, _ := n["tool_call_id"].(string)
			answered[id] = true
		}
		for _, c := range calls {
			id, _ := c.(map[string]any)["id"].(string)
			if !answered[id] {
				return fmt.Sprintf("message %d: tool call %s has no tool message", i, id)
			}
		}
	}
	return ""
}

func refusesBadPairs(next func(n int, body map[string]any) (int, string)) func(int, map[string]any) (int, string) {
	return func(n int, body map[string]any) (int, string) {
		if e := pairingError(messages(body)); e != "" {
			return 400, `{"error":{"message":"` + e + `","type":"invalid_request_error"}}`
		}
		return next(n, body)
	}
}

func batch(calls ...[3]string) string {
	var tcs []any
	for _, c := range calls {
		tcs = append(tcs, map[string]any{"id": c[0], "type": "function", "function": map[string]any{"name": c[1], "arguments": c[2]}})
	}
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{
		"content": "", "reasoning_content": "r", "tool_calls": tcs}, "finish_reason": "tool_calls"}},
		"usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 1}})
	return string(b)
}

// AgentRelay stopped (quit, crash, restart) after the first of two tool
// calls was answered and saved: the next message in that session must
// still be accepted by the provider.
func TestResumeAfterStopInsideToolBatch(t *testing.T) {
	f := newFake(t, refusesBadPairs(func(n int, body map[string]any) (int, string) { return 200, final("接着做完了。") }))
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	id := strings.Repeat("ab", 16)
	sess := &session{ID: id, path: filepath.Join(s.ex.Sessions, id+".json"), Messages: []stored{
		{Role: "user", Content: "改两个文件"},
		{Role: "assistant", Reasoning: "think", ToolCalls: []custommodel.ToolCall{
			{ID: "c1", Type: "function", Function: custommodel.FunctionCall{Name: "list_dir", Arguments: `{"path":"."}`}},
			{ID: "c2", Type: "function", Function: custommodel.FunctionCall{Name: "list_dir", Arguments: `{"path":"."}`}},
		}},
		{Role: "tool", ToolCallID: "c1", Content: "（空文件夹）"},
	}}
	if err := sess.save(); err != nil {
		t.Fatal(err)
	}
	req := s.req("接着做")
	req.SessionID = id
	var j judged
	res, err := s.ex.Run(context.Background(), req, j.cb(nil))
	if err != nil || res.Outcome != executor.Succeeded || res.Reply != "接着做完了。" {
		t.Fatalf("the session after an interrupted tool batch: %+v %v", res, err)
	}
	if res.SessionID != id {
		t.Errorf("session %q, want the same %q", res.SessionID, id)
	}
}

func TestAnswerDangling(t *testing.T) {
	call := func(id string) custommodel.ToolCall {
		return custommodel.ToolCall{ID: id, Type: "function", Function: custommodel.FunctionCall{Name: "list_dir"}}
	}
	s := &session{Messages: []stored{
		{Role: "user", Content: "1"},
		{Role: "assistant", ToolCalls: []custommodel.ToolCall{call("c1"), call("c2")}},
		{Role: "tool", ToolCallID: "c2", Content: "done"},
		{Role: "user", Content: "2"},
		{Role: "assistant", Content: "plain"},
		{Role: "assistant", ToolCalls: []custommodel.ToolCall{call("c3")}},
	}}
	s.answerDangling()
	var got []string
	for _, m := range s.Messages {
		got = append(got, m.Role+":"+m.ToolCallID+":"+m.Content)
	}
	want := []string{"user::1", "assistant::", "tool:c2:done", "tool:c1:" + interrupted, "user::2", "assistant::plain", "assistant::", "tool:c3:" + interrupted}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("after answerDangling:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	before := len(s.Messages)
	s.answerDangling()
	if len(s.Messages) != before {
		t.Error("answerDangling is not idempotent")
	}
}

// Stopping the task while a command runs stops the command and what it
// started, answers every call of the batch, and the session goes on.
func TestStopDuringCommandEndsItsChildren(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newFake(t, refusesBadPairs(func(n int, body map[string]any) (int, string) {
		if n == 0 {
			return 200, batch([3]string{"c1", "run_command", `{"command":"sleep 60 & echo $! > child.pid; wait"}`},
				[3]string{"c2", "list_dir", `{"path":"."}`})
		}
		return 200, final("好的。")
	}))
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	pidFile := filepath.Join(s.ws, "child.pid")
	go func() {
		for i := 0; i < 500; i++ {
			if b, err := os.ReadFile(pidFile); err == nil && len(strings.TrimSpace(string(b))) > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	var j judged
	start := time.Now()
	res, err := s.ex.Run(ctx, s.req("跑一下"), j.cb(nil))
	if err != nil || res.Outcome != executor.Cancelled {
		t.Fatalf("%+v %v", res, err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("the stop took %v", d)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	gone := false
	for i := 0; i < 100 && !gone; i++ {
		gone = syscall.Kill(pid, 0) == syscall.ESRCH
		time.Sleep(50 * time.Millisecond)
	}
	if !gone {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("the command's child %d still runs after the stop", pid)
	}
	if len(j.reqs) != 1 {
		t.Errorf("%d calls judged after the stop, want only the command", len(j.reqs))
	}
	// The next message in the same session is accepted.
	req := s.req("继续")
	req.SessionID = res.SessionID
	res2, err := s.ex.Run(context.Background(), req, j.cb(nil))
	if err != nil || res2.Outcome != executor.Succeeded {
		t.Fatalf("the message after the stop: %+v %v", res2, err)
	}
}

// The limit counts calls, not requests: exactly the limit is allowed, the
// next one is answered without running, and the session stays valid.
func TestToolLimitBoundary(t *testing.T) {
	for _, c := range []struct {
		name    string
		batches [][]string // tool call IDs per answer
		limit   int
		want    executor.Outcome
		judged  int
	}{
		{"exactly the limit", [][]string{{"a", "b"}, {"c"}}, 3, executor.Succeeded, 3},
		{"one over inside a batch", [][]string{{"a", "b"}, {"c", "d"}}, 3, executor.Failed, 3},
		{"one over in the next batch", [][]string{{"a", "b", "c"}, {"d"}}, 3, executor.Failed, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t, refusesBadPairs(func(n int, body map[string]any) (int, string) {
				if n < len(c.batches) {
					var calls [][3]string
					for _, id := range c.batches[n] {
						calls = append(calls, [3]string{id, "list_dir", `{"path":"."}`})
					}
					return 200, batch(calls...)
				}
				return 200, final("完成")
			}))
			s := newSetup(t, f, "DeepSeek", "deepseek-flash")
			s.ex.MaxToolCalls = c.limit
			var j judged
			res, err := s.ex.Run(context.Background(), s.req("x"), j.cb(nil))
			if err != nil || res.Outcome != c.want {
				t.Fatalf("%+v %v", res, err)
			}
			if len(j.reqs) != c.judged {
				t.Errorf("%d calls judged, want %d", len(j.reqs), c.judged)
			}
			if c.want == executor.Failed && (res.ErrorCode != CodeToolLimit || !strings.Contains(res.Reply, "3 次")) {
				t.Errorf("limit reply %+v", res)
			}
			req := s.req("接着做")
			req.SessionID = res.SessionID
			s.ex.MaxToolCalls = 100
			if res2, err := s.ex.Run(context.Background(), req, j.cb(nil)); err != nil || res2.Outcome != executor.Succeeded {
				t.Fatalf("the session after the limit is refused: %+v %v", res2, err)
			}
		})
	}
}

func TestRunRefusals(t *testing.T) {
	f := newFake(t, func(int, map[string]any) (int, string) { return 200, final("x") })
	s := newSetup(t, f, "DeepSeek", "deepseek-flash")
	var j judged

	req := s.req("x")
	req.Model = "cm-deleted"
	if res, err := s.ex.Run(context.Background(), req, j.cb(nil)); err != nil || res.ErrorCode != CodeNoModel {
		t.Errorf("a deleted model: %+v %v", res, err)
	}
	for _, bad := range []string{"../../etc/passwd", strings.Repeat("A", 32), strings.Repeat("ab", 16)} {
		req := s.req("x")
		req.SessionID = bad
		res, err := s.ex.Run(context.Background(), req, j.cb(nil))
		if err != nil || res.Outcome != executor.Failed || res.ErrorCode != CodeSession {
			t.Errorf("session %q: %+v %v", bad, res, err)
		}
	}
	if len(f.requests()) != 0 {
		t.Errorf("%d requests sent for refused runs", len(f.requests()))
	}
	// A damaged session file is refused, not overwritten.
	id := strings.Repeat("cd", 16)
	path := filepath.Join(s.ex.Sessions, id+".json")
	os.MkdirAll(s.ex.Sessions, 0o700)
	os.WriteFile(path, []byte(`{"messages":[`), 0o600)
	req = s.req("x")
	req.SessionID = id
	if res, _ := s.ex.Run(context.Background(), req, j.cb(nil)); res.ErrorCode != CodeSession {
		t.Errorf("a damaged session: %+v", res)
	}
	if b, _ := os.ReadFile(path); string(b) != `{"messages":[` {
		t.Error("the damaged session file was overwritten")
	}

	// The key removed: incomplete, the owner has to fix it.
	if err := s.ex.Models.SetKey(s.model, "x"); err != nil {
		t.Fatal(err)
	}
	st, _ := s.ex.Models.Load()
	m, _ := st.Model(s.model.ID)
	m.BaseURL = ""
	s.ex.Models.Edit(m)
	res, err := s.ex.Run(context.Background(), s.req("x"), j.cb(nil))
	if err != nil || res.ErrorCode != CodeIncomplete || res.NeedsOwner != executor.ConfigCheckFailed || !strings.Contains(res.Reply, "「DeepSeek」") {
		t.Errorf("an incomplete model: %+v %v", res, err)
	}
}

func TestParseArgsTable(t *testing.T) {
	for _, c := range []struct {
		name, raw, want string // want: "" ok, else part of the error
	}{
		{"read_file", `{"path":"a"}`, ""},
		{"read_file", `{"path":"a","offset":3,"limit":5}`, ""},
		{"read_file", ``, `缺参数 "path"`},
		{"read_file", `null`, `缺参数 "path"`},
		{"read_file", `{"path":"a","mode":"x"}`, `"mode" 这个工具不认`},
		{"read_file", `{"path":"a","offset":"3"}`, "参数类型不对"},
		{"read_file", `{"path":`, "不是一个合法的 JSON 对象"},
		{"read_file", `["a"]`, "不是一个合法的 JSON 对象"},
		{"write_file", `{"path":"a"}`, `缺参数 "content"`},
		{"write_file", `{"path":"a","content":""}`, ""},
		{"replace", `{"path":"a","old":"x"}`, `缺参数 "new"`},
		{"run_command", `{"command":"ls","timeout_seconds":5}`, ""},
		{"run_command", `{"command":"ls","cwd":"/"}`, `"cwd" 这个工具不认`},
		{"delete_file", `{"path":"a"}`, "没有叫"},
		{"fetch_url", `{"url":"https://example.com"}`, ""},
	} {
		_, err := parseArgs(c.name, c.raw)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s %s: %v", c.name, c.raw, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s %s: %v, want %q", c.name, c.raw, err, c.want)
		}
	}
}

func TestReadFileWindows(t *testing.T) {
	ws := t.TempDir()
	r := &run{req: executor.Request{Workspace: ws}}
	var b strings.Builder
	for i := 1; i <= readLines+5; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	os.WriteFile(filepath.Join(ws, "long.txt"), []byte(b.String()), 0o644)
	os.WriteFile(filepath.Join(ws, "three.txt"), []byte("a\nb\nc"), 0o644)
	os.WriteFile(filepath.Join(ws, "empty.txt"), nil, 0o644)
	os.WriteFile(filepath.Join(ws, "bin.dat"), []byte{'a', 0, 'b'}, 0o644)
	os.Mkdir(filepath.Join(ws, "dir"), 0o755)

	read := func(path string, off, lim int) string {
		return r.readFile(toolArgs{Path: path, Offset: off, Limit: lim})
	}
	if got := read("three.txt", 0, 0); got != "1\ta\n2\tb\n3\tc\n" {
		t.Errorf("whole short file = %q", got)
	}
	if got := read("three.txt", -5, 1); got != "1\ta\n\n…（后面还有，从第 2 行接着读：offset=2）" {
		t.Errorf("offset below 1, one line = %q", got)
	}
	if got := read("three.txt", 3, 1); got != "3\tc\n" {
		t.Errorf("the last line = %q", got)
	}
	if got := read("three.txt", 4, 0); got != "（文件只有 3 行）" {
		t.Errorf("offset past the end = %q", got)
	}
	if got := read("empty.txt", 0, 0); got != "（文件只有 0 行）" {
		t.Errorf("empty file = %q", got)
	}
	got := read("long.txt", 0, readLines+100)
	if n := strings.Count(got, "\n"); n != readLines+1 || !strings.HasSuffix(got, fmt.Sprintf("offset=%d）", readLines+1)) {
		t.Errorf("a limit over %d lines: %d lines, ends %q", readLines, n, got[len(got)-40:])
	}
	if got := read("long.txt", readLines+1, 0); !strings.HasPrefix(got, fmt.Sprintf("%d\tline %d\n", readLines+1, readLines+1)) || strings.Count(got, "\n") != 5 {
		t.Errorf("reading on from the note = %q", got)
	}
	if got := read("bin.dat", 0, 0); !strings.Contains(got, "二进制文件") {
		t.Errorf("binary = %q", got)
	}
	if got := read("dir", 0, 0); !strings.Contains(got, "文件夹") {
		t.Errorf("directory = %q", got)
	}
	if got := read("missing.txt", 0, 0); !strings.HasPrefix(got, "读不了：") {
		t.Errorf("missing = %q", got)
	}
}

func TestWriteAndReplace(t *testing.T) {
	ws := t.TempDir()
	p := filepath.Join(ws, "a", "b", "c.sh")
	if got := writeFile(p, "echo 你好\n"); !strings.Contains(got, "（12 字节）") {
		t.Errorf("write into new folders = %q", got)
	}
	os.Chmod(p, 0o755)
	writeFile(p, "echo hi\n")
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o755 {
		t.Errorf("overwrite lost the mode: %v", fi.Mode().Perm())
	}
	os.WriteFile(p, []byte("x=1\ny=1\nx=1\n"), 0o755)
	for _, c := range []struct{ old, new, want string }{
		{"", "z", "old 不能是空的"},
		{"q", "z", "找不到"},
		{"x=1", "x=2", "出现了 2 次"},
		{"y=1", "y=2", "已替换"},
	} {
		if got := replaceText(p, c.old, c.new); !strings.Contains(got, c.want) {
			t.Errorf("replace %q: %q, want %q", c.old, got, c.want)
		}
	}
	if b, _ := os.ReadFile(p); string(b) != "x=1\ny=2\nx=1\n" {
		t.Errorf("after the replaces: %q", b)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o755 {
		t.Errorf("replace lost the mode: %v", fi.Mode().Perm())
	}
	if got := replaceText(filepath.Join(ws, "none"), "a", "b"); !strings.HasPrefix(got, "读不了") {
		t.Errorf("replace in a missing file = %q", got)
	}
}

// Economy mode cuts tool results of the rounds before the last two when
// they are longer than earlyResult bytes, never inside a character, and
// never in the session file.
func TestEconomyBoundaries(t *testing.T) {
	exact := strings.Repeat("a", earlyResult)
	over := strings.Repeat("a", earlyHead-1) + "你" + strings.Repeat("b", earlyResult)
	s := &session{Messages: []stored{
		{Role: "user", Content: "1"},
		{Role: "tool", ToolCallID: "t1", Content: exact},
		{Role: "tool", ToolCallID: "t2", Content: over},
		{Role: "user", Content: "2"},
		{Role: "tool", ToolCallID: "t3", Content: over},
		{Role: "user", Content: "3"},
		{Role: "tool", ToolCallID: "t4", Content: over},
	}}
	w := s.wire(false, true)
	if w[1].Content != exact {
		t.Error("a result of exactly the limit was cut")
	}
	if !strings.Contains(w[2].Content, fmt.Sprintf("原文 %d 字节已省略", len(over))) || !utf8.ValidString(w[2].Content) {
		t.Errorf("an early long result: %q", w[2].Content)
	}
	if strings.Contains(w[2].Content, "你") || !strings.HasPrefix(w[2].Content, strings.Repeat("a", earlyHead-1)+"\n") {
		t.Errorf("the cut does not stop before the split character: %q", w[2].Content[:earlyHead+2])
	}
	if w[4].Content != over || w[6].Content != over {
		t.Error("a result of the last two rounds was cut")
	}
	if s.Messages[2].Content != over {
		t.Error("economy mode changed the session")
	}
	for i, m := range s.wire(false, false) {
		if m.Content != s.Messages[i].Content {
			t.Errorf("economy off cut message %d", i)
		}
	}
	// Two rounds or fewer: nothing is early.
	short := &session{Messages: []stored{{Role: "user", Content: "1"}, {Role: "tool", Content: over}, {Role: "user", Content: "2"}}}
	if short.wire(false, true)[1].Content != over {
		t.Error("a result was cut with only two rounds")
	}
}

// Only the last user message's pictures go as pictures, only to a model
// that sees them; older ones and unreadable ones go as paths.
func TestWireImages(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "a.png")
	data, _ := hexPNG()
	os.WriteFile(png, data, 0o644)
	missing := filepath.Join(dir, "gone.png")
	s := &session{tmp: dir, Messages: []stored{
		{Role: "user", Content: "old", ImagePaths: []string{png}},
		{Role: "assistant", Content: "ok"},
		{Role: "user", Content: "new", ImagePaths: []string{png, missing}},
	}}
	w := s.wire(true, false)
	if len(w[0].Images) != 0 || !strings.Contains(w[0].Content, png) {
		t.Errorf("an older message's picture: %+v", w[0])
	}
	if len(w[2].Images) != 1 || !strings.HasPrefix(w[2].Images[0], "data:image/png;base64,") || !strings.Contains(w[2].Content, missing) {
		t.Errorf("the last message: images %d, content %q", len(w[2].Images), w[2].Content)
	}
	if w := s.wire(false, false); len(w[2].Images) != 0 || !strings.Contains(w[2].Content, png) {
		t.Errorf("a model without images got pictures: %+v", w[2])
	}
}

func hexPNG() ([]byte, error) {
	const b64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	return base64.StdEncoding.DecodeString(b64)
}

func TestEffortMapping(t *testing.T) {
	ds := []string{"off", "low", "high", "max"}
	for _, c := range []struct {
		efforts      []string
		model, asked string
		want         string
	}{
		{ds, "high", "", "high"},
		{ds, "", "", ""},
		{ds, "high", "off", "off"},
		{ds, "high", "medium", "high"},
		{ds, "high", "xhigh", "max"},
		{ds, "low", "max", "max"},
		{[]string{"low", "medium", "high"}, "", "max", "high"},
		{[]string{"low", "medium", "high"}, "", "low", "low"},
		{[]string{"high"}, "", "low", ""},
		{nil, "high", "high", ""},
		{ds, "high", "bogus", ""},
	} {
		r := &run{req: executor.Request{Effort: c.asked}, model: custommodel.Model{Effort: c.model, Caps: custommodel.Caps{Efforts: c.efforts}}}
		if got := r.effort(); got != c.want {
			t.Errorf("efforts %v, model %q, asked %q: %q, want %q", c.efforts, c.model, c.asked, got, c.want)
		}
	}
}

func TestUsageAndContext(t *testing.T) {
	r := &run{model: custommodel.Model{Caps: custommodel.Caps{Context: 1000}}}
	r.usage(custommodel.Usage{Input: 600, Output: 10})
	if !r.ctxOK || r.ctxPct != 60 {
		t.Errorf("60%%: %v %v", r.ctxPct, r.ctxOK)
	}
	r.usage(custommodel.Usage{Input: 5000, Output: 10})
	if r.ctxPct != 100 || r.in != 5600 || r.out != 20 {
		t.Errorf("over the window: pct %v, tokens %d/%d", r.ctxPct, r.in, r.out)
	}
	r = &run{}
	r.usage(custommodel.Usage{Input: 100})
	if r.ctxOK {
		t.Error("context known without a window")
	}
}

func TestCommandTimeout(t *testing.T) {
	r := &run{e: &Executor{}}
	if d := r.commandTimeout(toolArgs{}); d != 10*time.Minute {
		t.Errorf("default %v", d)
	}
	if d := r.commandTimeout(toolArgs{Timeout: 5}); d != 5*time.Second {
		t.Errorf("asked 5 s: %v", d)
	}
	if d := r.commandTimeout(toolArgs{Timeout: 3600}); d != 10*time.Minute {
		t.Errorf("asked an hour: %v, want the 10 minute cap", d)
	}
	if d := r.commandTimeout(toolArgs{Timeout: -1}); d != 10*time.Minute {
		t.Errorf("negative: %v", d)
	}
}
