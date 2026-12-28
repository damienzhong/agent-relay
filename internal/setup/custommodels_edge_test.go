package setup

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/testports"
)

// fakeChat is a synthetic OpenAI compatible gateway that wants key and
// answers chat requests (the capability probe of a custom address).
func fakeChat(t *testing.T, key string) string {
	t.Helper()
	l := testports.Listen(t)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":"synthetic: bad key"}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close(); http.DefaultClient.CloseIdleConnections() })
	return "http://" + l.Addr().String() + "/v1"
}

// Edge cases of the console's model changes: refused input keeps what was
// there, a failed check keeps no key, a second check waits for the first.

func modelErr(t *testing.T, err error, want string) {
	t.Helper()
	var ew ErrWorkspace
	if !errors.As(err, &ew) || !strings.Contains(ew.Reason, want) {
		t.Errorf("error %v, want one saying %q", err, want)
	}
}

func TestCustomModelEditRules(t *testing.T) {
	f := newFixture(t, withModels(t))
	ctx := context.Background()
	store := f.cfg.Models.Store
	base, _ := fakeModels(t, "", "qwen3:8b")
	m, err := store.Add(custommodel.Model{Name: "本机 Qwen", Provider: custommodel.Local, BaseURL: base, Model: "qwen3:8b",
		Caps: custommodel.Caps{Tools: true, Thinking: true, Efforts: []string{"low", "high"}}})
	if err != nil {
		t.Fatal(err)
	}
	load := func() custommodel.Model {
		t.Helper()
		st, _ := store.Load()
		got, _ := st.Model(m.ID)
		return got
	}
	before := load()

	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "edit", ID: m.ID, Effort: "max"}), "不支持这档思考强度")
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "edit", ID: m.ID, MaxOutput: -1}), "正整数")
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "edit", ID: m.ID, URL: "ftp://x"}), "接口地址不对")
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "edit", ID: "cm-gone", Effort: "low"}), "已经删掉了")
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "economy"}), "不认识的操作")
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: ""}), "不认识的操作")
	if got := load(); got.Effort != before.Effort || got.BaseURL != before.BaseURL || got.MaxOutput != before.MaxOutput {
		t.Fatalf("a refused edit changed the model: %+v → %+v", before, got)
	}

	if err := f.svc.ChangeModel(ctx, ModelChange{Op: "edit", ID: m.ID, Effort: "low", MaxOutput: 2048, Context: 32768}); err != nil {
		t.Fatal(err)
	}
	if got := load(); got.Effort != "low" || got.MaxOutput != 2048 || got.Caps.Context != 32768 || got.Name != "本机 Qwen" {
		t.Errorf("after the edit: %+v", got)
	}
	// 「沿用模型的默认」 clears the effort; 0 leaves the output limit.
	if err := f.svc.ChangeModel(ctx, ModelChange{Op: "edit", ID: m.ID, Effort: "default"}); err != nil {
		t.Fatal(err)
	}
	if got := load(); got.Effort != "" || got.MaxOutput != 2048 {
		t.Errorf("after effort default: %+v", got)
	}
	// Tiers naming a missing model are refused and keep the old ones.
	st0, _ := store.Load()
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "tiers", Default: m.ID, Fast: "cm-gone"}), "已经删掉了")
	if st, _ := store.Load(); st.Fast != st0.Fast || st.Default != st0.Default {
		t.Errorf("refused tiers changed them: %+v", st)
	}
	// Rename and delete of a model that is gone.
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "rename", ID: "cm-gone", Name: "x"}), "已经删掉了")
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "delete", ID: "cm-gone"}), "已经删掉了")
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "rename", ID: m.ID, Name: "Kiro"}), "已经有一个叫这个名字")
}

func TestCustomModelAddGuards(t *testing.T) {
	f := newFixture(t, withModels(t))
	ctx := context.Background()
	store := f.cfg.Models.Store

	// One form for every model: the address is required, a key unless the
	// service is on this Mac, and a model name.
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "add", Key: "k", Pick: []string{"m"}}), "接口地址不对")
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "add", URL: "api.deepseek.com", Key: "  Bearer  ", Pick: []string{"deepseek-flash"}}), "先填 API key")
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "add", URL: "https://api.example.invalid/v1", Key: "k"}), "先填模型 ID")
	modelErr(t, f.svc.ChangeModel(ctx, ModelChange{Op: "add", URL: "  ", Key: "k", Pick: []string{"m"}}), "接口地址不对")
	if err := f.svc.ChangeModel(ctx, ModelChange{Op: "add", URL: "localhost:1/v1", Pick: []string{"m"}}); err != nil {
		t.Errorf("a service on this Mac asks for a key: %v", err)
	}
	f.wait()

	// A wrong key: the check fails and keeps neither the model nor the key.
	gw := fakeChat(t, "sk-synthetic-right")
	if err := f.svc.ChangeModel(ctx, ModelChange{Op: "add", URL: gw, Key: "sk-synthetic-wrong", Pick: []string{"gw-model"}}); err != nil {
		t.Fatal(err)
	}
	f.wait()
	probe := custommodel.Model{Provider: custommodel.Custom, BaseURL: gw}
	if k := store.Key(probe); k != "" {
		t.Errorf("a key that failed the check is kept: %q", k)
	}
	if st, _ := store.Load(); len(st.Models) != 0 {
		t.Errorf("a failed check added %d models", len(st.Models))
	}

	// The right key: added once; the same model again adds nothing.
	for i := 0; i < 2; i++ {
		if err := f.svc.ChangeModel(ctx, ModelChange{Op: "add", URL: gw, Key: "sk-synthetic-right", Pick: []string{"gw-model"}}); err != nil {
			t.Fatal(err)
		}
		f.wait()
	}
	st, _ := store.Load()
	if len(st.Models) != 1 || store.Key(st.Models[0]) != "sk-synthetic-right" {
		t.Fatalf("after adding twice: %d models, key %q", len(st.Models), store.Key(st.Models[0]))
	}
	// With the key kept, the next model of the same address needs none.
	if err := f.svc.ChangeModel(ctx, ModelChange{Op: "add", URL: gw + "/chat/completions", Pick: []string{"gw-model-2"}}); err != nil {
		t.Errorf("a second model of a known address asks for the key again: %v", err)
	}
	f.wait()
	v, err := f.svc.ModelsView(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, mv := range v.Models {
		if strings.Contains(mv.BaseURL, "sk-") || strings.Contains(mv.State, "sk-") {
			t.Errorf("the view carries a key: %+v", mv)
		}
	}
	if v.Added != nil {
		for _, it := range v.Added.Items {
			if strings.Contains(it.Detail, "sk-synthetic") {
				t.Errorf("the check result carries the key: %+v", it)
			}
		}
	}
}

func TestModelChangeOf(t *testing.T) {
	c := modelChangeOf(map[string]string{"op": "add", "models": " a, ,b ,", "images": "0",
		"max_output": "x", "context": "-5", "economy": "0", "select": "1"})
	if c.Op != "add" || strings.Join(c.Pick, "|") != "a|b" || c.Images || c.MaxOutput != 0 || c.Context != 0 || !c.Select {
		t.Errorf("parsed %+v", c)
	}
	if c.Economy == nil || *c.Economy {
		t.Errorf("economy %v, want off", c.Economy)
	}
	if c := modelChangeOf(map[string]string{"op": "edit", "max_output": "4096", "context": "128000"}); c.MaxOutput != 4096 || c.Context != 128000 || c.Economy != nil || c.Pick != nil {
		t.Errorf("parsed %+v", c)
	}
}
