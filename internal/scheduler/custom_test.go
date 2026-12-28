package scheduler

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/executor/custom"
	"agentrelay/internal/secret"
	"agentrelay/internal/task"
	"agentrelay/internal/testports"
)

// A message on a line on a custom model: AgentRelay talks to the
// (synthetic) model itself, the model reads a file in the workspace, the
// round ends done with the reply, the tokens are kept, and /status names
// the model.
func TestCustomModelRound(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	var n atomic.Int32
	l := testports.Listen(t)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			io.WriteString(w, `{"data":[{"id":"qwen3:8b"}]}`)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if n.Add(1) == 1 {
			io.WriteString(w, `{"choices":[{"message":{"content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]}}],"usage":{"prompt_tokens":1200,"completion_tokens":30}}`)
			return
		}
		msgs := body["messages"].([]any)
		last := msgs[len(msgs)-1].(map[string]any)["content"].(string)
		reply, _ := json.Marshal("a.txt 有 3 行：" + strings.ReplaceAll(strings.TrimSpace(last), "\n", " "))
		io.WriteString(w, `{"choices":[{"message":{"content":`+string(reply)+`}}],"usage":{"prompt_tokens":1500,"completion_tokens":40}}`)
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close(); http.DefaultClient.CloseIdleConnections() })

	models := custommodel.NewStore(f.app, secret.NewFile(filepath.Join(f.root, "model-secrets")))
	m, err := models.Add(custommodel.Model{Name: "本机 Qwen", Provider: custommodel.Local, BaseURL: "http://" + l.Addr().String() + "/v1", Model: "qwen3:8b"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.reg.Register(&custom.Executor{Models: models, Sessions: filepath.Join(f.app, "custom-sessions")}); err != nil {
		t.Fatal(err)
	}
	f.s.cfg.ModelName = models.Name
	f.sql(`UPDATE executor_profile SET executor='custom', model=? WHERE id=1`, m.ID)
	f.sql(`UPDATE workspace SET executor='custom' WHERE id IN (1, 2)`)

	f.send(f.text(chatA, "读一下 a.txt"))
	round := f.lastRound(chatA)
	f.waitRound(round, "done")
	tk := f.taskOf(round)
	if tk.Executor != task.Custom || tk.ModelRef != m.ID {
		t.Fatalf("task %+v", tk)
	}
	if got := f.str(`SELECT input_tokens || '/' || output_tokens FROM run WHERE round_id=?`, round); got != "2700/70" {
		t.Errorf("tokens %s", got)
	}
	var card TaskCard
	f.eventually("the done card", func() bool {
		cs := f.rec.taskCards(round)
		if len(cs) == 0 || cs[len(cs)-1].State != "done" {
			return false
		}
		card = cs[len(cs)-1]
		return true
	})
	if !strings.Contains(card.Reply, "1\t1 2\t2 3\t3") || card.InputTokens != 2700 || card.OutputTokens != 70 || card.Model != m.ID {
		t.Fatalf("card %+v", card)
	}
	// Renamed: /status shows the new name for the line and nothing else.
	models.Rename(m.ID, "Qwen 小")
	f.send(f.text(chatA, "/status"))
	var st *task.Status
	f.eventually("the status reply", func() bool {
		for _, r := range f.rec.replies() {
			if r.Kind == ReplyStatus {
				st = r.Status
			}
		}
		return st != nil
	})
	for _, line := range st.Lines {
		if line.Channel == "lark" && (line.Executor != task.Custom || line.Name != "Qwen 小") {
			t.Errorf("line %+v", line)
		}
	}

}

// 按任务自动选 on custom models: /opus names 极致; the helper's choice
// never lowers a task's tier; a choice that cannot be read runs 极致; the
// card names the tier's model and why.
func TestCustomModelAutoTiers(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	var triage atomic.Value // the helper's answer
	triage.Store(`{"tier":"haiku","effort":"low","reason":"简单查询"}`)
	l := testports.Listen(t)
	var models atomic.Value
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			io.WriteString(w, `{"data":[{"id":"fast-1"},{"id":"max-1"}]}`)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if _, tools := body["tools"]; !tools { // the triage question
			b, _ := json.Marshal(triage.Load().(string))
			io.WriteString(w, `{"choices":[{"message":{"content":`+string(b)+`}}]}`)
			return
		}
		models.Store(fmt.Sprint(body["model"], "/", body["reasoning_effort"]))
		io.WriteString(w, `{"choices":[{"message":{"content":"好了"}}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close(); http.DefaultClient.CloseIdleConnections() })
	store := custommodel.NewStore(f.app, secret.NewFile(filepath.Join(f.root, "model-secrets")))
	caps := custommodel.Caps{Tools: true, Thinking: true, Efforts: []string{"off", "low", "high", "max"}}
	base := "http://" + l.Addr().String() + "/v1"
	fast, _ := store.Add(custommodel.Model{Name: "快的", Provider: custommodel.Local, BaseURL: base, Model: "fast-1", Caps: caps})
	strong, _ := store.Add(custommodel.Model{Name: "DeepSeek 深度", Provider: custommodel.Local, BaseURL: base, Model: "max-1", Caps: caps})
	store.SetTiers(fast.ID, "", fast.ID, fast.ID, strong.ID)
	f.reg.Register(&custom.Executor{Models: store, Sessions: filepath.Join(f.app, "custom-sessions")})
	f.s.cfg.ModelName = store.Name
	f.sql(`UPDATE executor_profile SET executor='custom', model='auto' WHERE id=1`)
	f.sql(`UPDATE workspace SET executor='custom' WHERE id IN (1, 2)`)

	card := func(round int64) TaskCard {
		t.Helper()
		var c TaskCard
		f.eventually("the done card", func() bool {
			cs := f.rec.taskCards(round)
			if len(cs) == 0 || cs[len(cs)-1].State != "done" {
				return false
			}
			c = cs[len(cs)-1]
			return true
		})
		return c
	}
	f.send(f.text(chatA, "/opus 把 store 包的迁移整理一下"))
	r1 := f.lastRound(chatA)
	f.waitRound(r1, "done")
	if c := card(r1); c.Model != strong.ID || c.Route != "你指定的极致档" || c.Effort != "" {
		t.Fatalf("/opus: model %q route %q effort %q", c.Model, c.Route, c.Effort)
	}
	if got := models.Load(); got != "max-1/high" { // the model's own effort
		t.Fatalf("/opus request %v", got)
	}
	// The helper says 快速 for the follow-up: the task stays on 极致.
	f.send(f.quoting(chatA, card(r1).CardID, "再看一下"))
	r2 := f.lastRound(chatA)
	f.waitRound(r2, "done")
	if c := card(r2); c.Model != strong.ID || c.Route != "" {
		t.Fatalf("follow-up: model %q route %q", c.Model, c.Route)
	}
	// A new task: the helper's 快速 holds, with its effort.
	f.send(f.text(chatA, "/new 现在几点"))
	r3 := f.lastRound(chatA)
	f.waitRound(r3, "done")
	if c := card(r3); c.Model != fast.ID || c.Route != "自动选的快速档" || c.Effort != "low" {
		t.Fatalf("new task: model %q route %q effort %q", c.Model, c.Route, c.Effort)
	}
	if got := models.Load(); got != "fast-1/low" {
		t.Fatalf("fast request %v", got)
	}
	// An unreadable answer: 极致.
	triage.Store("我觉得挺简单的")
	f.send(f.text(chatA, "/new 看看日志"))
	r4 := f.lastRound(chatA)
	f.waitRound(r4, "done")
	if c := card(r4); c.Model != strong.ID || c.Route != "没判断出来，用极致档" {
		t.Fatalf("failed choice: model %q route %q", c.Model, c.Route)
	}
	if tk := f.taskOf(r4); tk.ModelRef != custommodel.Auto {
		t.Fatalf("task model_ref %q", tk.ModelRef)
	}
}

// A custom model session past 60% context: the old session writes
// handoff notes, the round goes on in a new session that starts with them;
// /keep stays. The notes' tokens count with the round's.
func TestCustomModelHandoff(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	l := testports.Listen(t)
	var bodies atomic.Value
	bodies.Store([]map[string]any{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			io.WriteString(w, `{"data":[{"id":"m-1"}]}`)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		bodies.Store(append(bodies.Load().([]map[string]any), body))
		msgs := body["messages"].([]any)
		last := msgs[len(msgs)-1].(map[string]any)["content"].(string)
		reply := "好了"
		if strings.Contains(last, "[AgentRelay · 会话交接]") {
			reply = "## 交接\n在整理迁移，下一步合并 0035。"
		}
		b, _ := json.Marshal(reply)
		// 700 of a 1000-token window: 70%.
		io.WriteString(w, `{"choices":[{"message":{"content":`+string(b)+`}}],"usage":{"prompt_tokens":700,"completion_tokens":5}}`)
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close(); http.DefaultClient.CloseIdleConnections() })
	store := custommodel.NewStore(f.app, secret.NewFile(filepath.Join(f.root, "model-secrets")))
	m, _ := store.Add(custommodel.Model{Name: "本机 Qwen", Provider: custommodel.Local, BaseURL: "http://" + l.Addr().String() + "/v1", Model: "m-1",
		Caps: custommodel.Caps{Tools: true, Context: 1000}})
	f.reg.Register(&custom.Executor{Models: store, Sessions: filepath.Join(f.app, "custom-sessions")})
	f.sql(`UPDATE executor_profile SET executor='custom', model=? WHERE id=1`, m.ID)
	f.sql(`UPDATE workspace SET executor='custom' WHERE id IN (1, 2)`)

	f.send(f.text(chatA, "整理一下迁移"))
	r1 := f.lastRound(chatA)
	f.waitRound(r1, "done")
	first := f.taskOf(r1)
	var c1 TaskCard
	f.eventually("the first card", func() bool {
		cs := f.rec.taskCards(r1)
		if len(cs) > 0 && cs[len(cs)-1].State == "done" {
			c1 = cs[len(cs)-1]
			return true
		}
		return false
	})
	if !c1.ContextKnown || c1.ContextPct != 70 {
		t.Fatalf("context %v %v", c1.ContextPct, c1.ContextKnown)
	}
	f.send(f.quoting(chatA, c1.CardID, "接着合并"))
	r2 := f.lastRound(chatA)
	f.waitRound(r2, "done")
	second := f.taskOf(r2)
	if second.ID != first.ID || second.SessionID == first.SessionID || second.SessionID == "" {
		t.Fatalf("no new session: %q → %q", first.SessionID, second.SessionID)
	}
	bs := bodies.Load().([]map[string]any)
	if len(bs) != 3 {
		t.Fatalf("%d chat requests, want 3 (round, handoff notes, new session)", len(bs))
	}
	newSession := bs[2]["messages"].([]any)
	if len(newSession) != 2 || !strings.Contains(newSession[1].(map[string]any)["content"].(string), "下一步合并 0035") {
		t.Fatalf("the new session does not start with the notes: %v", newSession)
	}
	if got := f.str(`SELECT input_tokens || '/' || output_tokens FROM run WHERE round_id=?`, r2); got != "1400/10" {
		t.Errorf("round 2 tokens %s, want the notes' and the round's", got)
	}
	// /keep: no handoff.
	var c2 TaskCard
	f.eventually("the second card", func() bool {
		cs := f.rec.taskCards(r2)
		if len(cs) > 0 && cs[len(cs)-1].State == "done" {
			c2 = cs[len(cs)-1]
			return true
		}
		return false
	})
	f.send(f.quoting(chatA, c2.CardID, "/keep 再看一眼"))
	r3 := f.lastRound(chatA)
	f.waitRound(r3, "done")
	if third := f.taskOf(r3); third.SessionID != second.SessionID || len(bodies.Load().([]map[string]any)) != 4 {
		t.Fatalf("/keep handed off: %q → %q, %d requests", second.SessionID, third.SessionID, len(bodies.Load().([]map[string]any)))
	}
}
