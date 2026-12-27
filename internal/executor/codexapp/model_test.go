package codexapp

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"agentrelay/internal/executor"
)

// modelPages is model/list in two pages, as codex-cli 0.177.4 answers it.
var modelPages = map[string]string{
	"": `{"data":[
 {"id":"gpt-a","model":"gpt-a","displayName":"GPT-A","description":"Most capable","hidden":false,"isDefault":true,"defaultReasoningEffort":"low",
  "supportedReasoningEfforts":[{"reasoningEffort":"low","description":"Fast"},{"reasoningEffort":"high","description":"Deep"},{"reasoningEffort":"ultra","description":"Deepest"}]},
 {"id":"gpt-hidden","model":"gpt-hidden","displayName":"H","hidden":true,"isDefault":false,"defaultReasoningEffort":"low","supportedReasoningEfforts":[]},
 {"id":"--flag","model":"--flag","displayName":"bad","hidden":false}],"nextCursor":"2"}`,
	"2": `{"data":[{"id":"gpt-b","model":"gpt-b","displayName":"","hidden":false,"isDefault":false,"defaultReasoningEffort":"medium",
  "supportedReasoningEfforts":[{"reasoningEffort":"medium","description":"Balanced"},{"reasoningEffort":"--x","description":"bad"}]}],"nextCursor":null}`,
}

func pages(_ context.Context, method string, params any) (json.RawMessage, error) {
	if method != "model/list" {
		return nil, errors.New(method)
	}
	cursor, _ := params.(map[string]any)["cursor"].(string)
	return json.RawMessage(modelPages[cursor]), nil
}

func TestModels(t *testing.T) {
	list, err := Models(context.Background(), pages, "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []executor.Model{
		{ID: "gpt-a", Name: "GPT-A", Description: "Most capable", Default: true, DefaultEffort: "low",
			Efforts: []executor.Effort{{ID: "low", Description: "Fast"}, {ID: "high", Description: "Deep"}, {ID: "ultra", Description: "Deepest"}}},
		{ID: "gpt-b", Name: "gpt-b", DefaultEffort: "medium", Efforts: []executor.Effort{{ID: "medium", Description: "Balanced"}}},
	}
	if !reflect.DeepEqual(list, want) {
		t.Fatalf("%+v", list)
	}
	// The owner's configured model is the default, and the configured effort
	// goes for the models that take it.
	list, _ = Models(context.Background(), pages, "gpt-b", "high")
	if list[0].Default || !list[1].Default || list[0].DefaultEffort != "high" || list[1].DefaultEffort != "medium" {
		t.Fatalf("configured: %+v", list)
	}
}

// What turn/start says for a member (OwnModel) and for a conversation, in a
// new thread and in a resumed one: a thread keeps the model of its last
// turn, so a member without one gets the owner's default said in full.
func TestTurnModel(t *testing.T) {
	const thread = "00000000-0000-0000-0000-000000000001"
	for _, c := range []struct {
		name                 string
		own                  bool
		session              string
		model, effort        string
		confModel, confEffrt string
		list                 bool // model/list is asked
		wantModel, wantEffrt string
	}{
		{name: "a conversation keeps its thread's", session: thread, confModel: "gpt-b"},
		{name: "a new member without any", own: true, confModel: "gpt-b", confEffrt: "medium"},
		{name: "both set", own: true, session: thread, model: "gpt-a", effort: "ultra", wantModel: "gpt-a", wantEffrt: "ultra"},
		{name: "a new member's effort only", own: true, effort: "high", wantEffrt: "high"},
		{name: "back to the configured ones", own: true, session: thread, confModel: "gpt-b", confEffrt: "medium", wantModel: "gpt-b", wantEffrt: "medium"},
		{name: "back to Codex's own default", own: true, session: thread, list: true, wantModel: "gpt-a", wantEffrt: "low"},
		{name: "the effort back only", own: true, session: thread, model: "gpt-b", confModel: "gpt-a", confEffrt: "high", list: true, wantModel: "gpt-b", wantEffrt: "medium"},
		{name: "a model without the configured effort", own: true, model: "gpt-b", confEffrt: "ultra", list: true, wantModel: "gpt-b", wantEffrt: "medium"},
		{name: "a typed model", own: true, model: "gpt-new", list: true, wantModel: "gpt-new"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, executor.WorkspaceGit)
			req := h.env.request(c.session)
			req.Model, req.Effort, req.OwnModel = c.model, c.effort, c.own
			h.startReq(req)
			p := h.f.next()
			var conf map[string]any
			json.Unmarshal([]byte(h.configResult()), &conf)
			cfg := conf["config"].(map[string]any)
			cfg["model"], cfg["model_reasoning_effort"] = nil, nil
			if c.confModel != "" {
				cfg["model"] = c.confModel
			}
			if c.confEffrt != "" {
				cfg["model_reasoning_effort"] = c.confEffrt
			}
			h.opening(p, string(mustJSON(conf)))
			if c.session == "" {
				p.reply(p.expect("thread/start"), string(h.basic.result(t, "thread/start", 0)))
			} else {
				p.reply(p.expect("thread/resume"), string(loadFixture(t, "turn-resume", h.vars).result(t, "thread/resume", 0)))
			}
			if c.list {
				for _, cursor := range []string{"", "2"} {
					p.reply(p.expect("model/list"), oneLine(modelPages[cursor]))
				}
			}
			tu := p.expect("turn/start")
			p.reply(tu, string(h.basic.result(t, "turn/start", 0)))
			finish(t, h, p)
			var got struct{ Model, Effort *string }
			json.Unmarshal(tu.Params, &got)
			str := func(s *string) string {
				if s == nil {
					return ""
				}
				return *s
			}
			if str(got.Model) != c.wantModel || str(got.Effort) != c.wantEffrt {
				t.Errorf("turn/start model %q effort %q, want %q %q", str(got.Model), str(got.Effort), c.wantModel, c.wantEffrt)
			}
		})
	}
}

func oneLine(s string) string {
	var v any
	json.Unmarshal([]byte(s), &v)
	b, _ := json.Marshal(v)
	return string(b)
}
