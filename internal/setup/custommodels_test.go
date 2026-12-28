package setup

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/secret"
	"agentrelay/internal/team"
	"agentrelay/internal/testports"
)

// fakeModels is a synthetic OpenAI compatible service on a test port
// (testports: AGENTRELAY_PORTS) that wants key.
func fakeModels(t *testing.T, key string, list ...string) (string, *atomic.Int32) {
	t.Helper()
	l := testports.Listen(t)
	var n atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if key != "" && r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":"synthetic: bad key"}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/user/balance") {
			io.WriteString(w, `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"110.00"}]}`)
			return
		}
		var data []map[string]string
		for _, id := range list {
			data = append(data, map[string]string{"id": id})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close(); http.DefaultClient.CloseIdleConnections() })
	return "http://" + l.Addr().String() + "/v1", &n
}

func withModels(t *testing.T) func(*fixture) {
	return func(f *fixture) {
		store := custommodel.NewStore(f.data, secret.NewFile(filepath.Join(f.root, "model-secrets")))
		f.cfg.Models = &Models{Store: store, HTTP: http.DefaultClient, Monitor: &custommodel.Monitor{Store: store}}
	}
}

// 「检查并添加」 runs in the background: the input is tidied, the list read,
// the model added by its name; a failure says why and keeps nothing.
// Rename, delete with the lines and members on it, and the line switch to
// a model by its name, tried first.
func TestCustomModelsConsole(t *testing.T) {
	f := newFixture(t, withModels(t))
	p := newPage(t, f)
	p.open()
	ctx := context.Background()
	post := func(body map[string]any, want int) ModelsView {
		t.Helper()
		res, b := p.do(http.MethodPost, modelsAPI, body)
		if res.StatusCode != want {
			t.Fatalf("%v: %d %s", body, res.StatusCode, b)
		}
		var v ModelsView
		if want == 200 {
			json.Unmarshal(b, &v)
		} else {
			var e struct {
				Error string     `json:"error"`
				View  ModelsView `json:"view"`
			}
			json.Unmarshal(b, &e)
			v = e.View
			if e.Error == "" {
				t.Fatalf("no error text: %s", b)
			}
		}
		return v
	}
	get := func() ModelsView {
		t.Helper()
		f.wait()
		res, b := p.do(http.MethodGet, modelsAPI, nil)
		if res.StatusCode != 200 {
			t.Fatalf("GET %d %s", res.StatusCode, b)
		}
		var v ModelsView
		json.Unmarshal(b, &v)
		return v
	}

	// A custom gateway that wants a key gets a wrong one: nothing is kept.
	gw, _ := fakeModels(t, "sk-synthetic-console-key", "qwen3:8b")
	gwAddr := strings.TrimPrefix(strings.TrimSuffix(gw, "/v1"), "http://")
	post(map[string]any{"op": "add", "url": gwAddr + "/v1/chat/completions", "key": "Bearer sk-wrong", "models": []string{"qwen3:8b"}}, 200)
	v := get()
	if v.Added == nil || v.Added.Passed() || v.Added.Items[0].Code != "custom_key" || v.Added.Items[0].Fix == nil || len(v.Models) != 0 {
		t.Fatalf("wrong key: %+v", v.Added)
	}
	if strings.Contains(v.Added.Items[0].Detail, "sk-wrong") {
		t.Fatalf("the key is in the detail: %q", v.Added.Items[0].Detail)
	}
	// A local service: no key; the address without a scheme gets http://.
	base, _ := fakeModels(t, "", "qwen3:8b", "qwen3:32b")
	addr := strings.TrimPrefix(strings.TrimSuffix(base, "/v1"), "http://")
	post(map[string]any{"op": "add", "url": addr + "/v1", "models": []string{"qwen3:8b"}, "name": "  本机   Qwen "}, 200)
	v = get()
	if v.Added == nil || !v.Added.Passed() || v.Added.Note != "已连上 本机，qwen3:8b 能用" || len(v.Models) != 1 {
		t.Fatalf("local add: %+v %+v", v.Added, v.Models)
	}
	qwen := v.Models[0]
	if qwen.Name != "本机 Qwen" || qwen.Model != "qwen3:8b" || qwen.BaseURL != "http://"+addr+"/v1" || !strings.HasPrefix(qwen.ID, "cm-") {
		t.Fatalf("model %+v", qwen)
	}
	if strings.Join(v.Offers, ",") != "qwen3:32b,qwen3:8b" || v.Default != qwen.ID || v.Max != qwen.ID {
		t.Fatalf("offers %v default %q", v.Offers, v.Default)
	}
	// A second one from the offers.
	post(map[string]any{"op": "add", "url": addr + "/v1", "models": []string{"qwen3:32b"}, "name": "本机 Qwen"}, 200)
	if v = get(); v.Added.Passed() || v.Added.Items[2].Fix == nil || !strings.Contains(v.Added.Items[2].Fix.Text, "已经有一个叫这个名字") {
		t.Fatalf("duplicate name: %+v", v.Added)
	}
	post(map[string]any{"op": "add", "url": addr + "/v1", "models": []string{"qwen3:32b"}, "name": "本机 Qwen 大"}, 200)
	v = get()
	if len(v.Models) != 2 {
		t.Fatalf("models %+v", v.Models)
	}
	big := v.Models[1]

	// Rename: the rules hold, the ID stays.
	post(map[string]any{"op": "rename", "id": qwen.ID, "name": strings.Repeat("长", 25)}, 400)
	v = post(map[string]any{"op": "rename", "id": qwen.ID, "name": "本机小 Qwen"}, 200)
	if v.Models[0].ID != qwen.ID || v.Models[0].Name != "本机小 Qwen" {
		t.Fatalf("rename %+v", v.Models[0])
	}
	post(map[string]any{"op": "frobnicate"}, 400)

	// A line and a member on qwen: the delete confirmation lists them and
	// what takes over.
	f.walkToWorkspace()
	f.finishWizard()
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	lines, _ := f.svc.Lines(ctx)
	b := lines[0].BindingID
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "switch", "id": itoa(b), "executor": "custom:" + qwen.ID}})
	f.wait()
	lines, _ = f.svc.Lines(ctx)
	if lines[0].Executor != Custom || lines[0].ModelRef != qwen.ID || lines[0].State != StateActive {
		t.Fatalf("after the switch %+v", lines[0])
	}
	reqs := f.ver.reqs
	if last := reqs[len(reqs)-1]; last.Executor != Custom || last.Model != qwen.ID {
		t.Fatalf("the switch was not tried on the model: %+v", last)
	}
	cv := f.settled().Configured
	if cv.Lines[0].ExecutorName != "本机小 Qwen" || len(cv.Lines[0].Customs) != 3 || cv.Lines[0].Customs[1].Name != "本机 Qwen 大" ||
		cv.Lines[0].Customs[2].Name != "按任务自动选" || cv.Lines[0].Customs[2].Executor != "custom:auto" {
		t.Fatalf("line view %+v", cv.Lines[0])
	}
	v = get()
	if strings.Join(v.Models[0].UsedBy, ",") != "线路 Lark" || v.Models[0].Then != "本机 Qwen 大" {
		t.Fatalf("used by %v then %q", v.Models[0].UsedBy, v.Models[0].Then)
	}
	// The pickers (团队「你加的模型」) get every name, ready or not, and
	// 按任务自动选 last.
	ms := cv.Models
	if len(ms) != 3 || ms[0].Name != "本机小 Qwen" || !ms[0].Ready || ms[0].State != "能用" || ms[2].ID != "auto" || ms[2].Name != "按任务自动选" {
		t.Fatalf("picker models %+v", ms)
	}
	// 按任务自动选 as a choice of its own: the line says which name each
	// tier uses.
	post(map[string]any{"op": "tiers", "default": qwen.ID, "fast": qwen.ID, "balanced": qwen.ID, "max": big.ID}, 200)
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "switch", "id": itoa(b), "executor": "custom:auto"}})
	f.wait()
	cv = f.settled().Configured
	if cv.Lines[0].ExecutorName != "按任务自动选" || cv.Lines[0].AutoTiers != "快速 本机小 Qwen · 均衡 本机小 Qwen · 极致 本机 Qwen 大" {
		t.Fatalf("auto line %q %q", cv.Lines[0].ExecutorName, cv.Lines[0].AutoTiers)
	}
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "switch", "id": itoa(b), "executor": "custom:" + qwen.ID}})
	f.wait()
	// Renamed while the line is on it: the line shows the new name.
	post(map[string]any{"op": "rename", "id": qwen.ID, "name": "Qwen"}, 200)
	if n := f.settled().Configured.Lines[0].ExecutorName; n != "Qwen" {
		t.Fatalf("line after rename %q", n)
	}
	// A member on qwen too, with its own effort.
	if _, err := team.Apply(ctx, f.db, team.Change{Action: "create", Name: "合成", ModuleName: "研发", Project: "/synthetic/demo",
		Members: []team.Member{{Name: "研发", Role: "dev", Deliverable: "实现", Prompt: "实现", Tool: "custom", Model: qwen.ID, Effort: "high"}}},
		func(context.Context, *sql.Tx, string, team.Member) error { return nil }); err != nil {
		t.Fatal(err)
	}
	v = get()
	if strings.Join(v.Models[0].UsedBy, ",") != "线路 Lark,成员 研发" {
		t.Fatalf("used by %v", v.Models[0].UsedBy)
	}
	// Deleted: the line and the member move to what takes its place, the
	// line is tried on it again.
	runs := len(f.ver.reqs)
	v = post(map[string]any{"op": "delete", "id": qwen.ID}, 200)
	if len(v.Models) != 1 || v.Default != big.ID {
		t.Fatalf("after delete %+v default %q", v.Models, v.Default)
	}
	f.wait()
	l := f.settled().Configured.Lines[0]
	if l.ExecutorName != "本机 Qwen 大" || l.ModelRef != big.ID {
		t.Fatalf("line after delete %q %q", l.ExecutorName, l.ModelRef)
	}
	if len(f.ver.reqs) == runs || f.ver.reqs[len(f.ver.reqs)-1].Model != big.ID {
		t.Fatalf("the moved line was not tried on the new model")
	}
	var mm, me string
	f.db.QueryRow(`SELECT model, effort FROM team_member WHERE name='研发'`).Scan(&mm, &me)
	if mm != big.ID || me != "" {
		t.Fatalf("member after delete %q %q", mm, me)
	}
	if strings.Join(get().Models[0].UsedBy, ",") != "线路 Lark,成员 研发" {
		t.Fatalf("not moved: %v", get().Models[0].UsedBy)
	}

	// An incomplete model cannot take a line.
	st, _ := f.cfg.Models.Store.Load()
	m := st.Models[0]
	m.Provider, m.BaseURL = custommodel.Custom, "https://api.example.invalid/v1"
	f.cfg.Models.Store.Edit(m)
	if err := f.svc.Do(ctx, ActionRequest{Action: "line", Args: map[string]string{"op": "switch", "id": itoa(b), "executor": "custom:" + m.ID}}); err == nil ||
		!strings.Contains(err.Error(), "还没配完整") {
		t.Fatalf("incomplete switch: %v", err)
	}
	// No key anywhere in the data directory's configuration.
	cfg, _ := os.ReadFile(filepath.Join(f.data, custommodel.FileName))
	if strings.Contains(string(cfg), "sk-") {
		t.Fatalf("configuration holds a key:\n%s", cfg)
	}
}

// 经济模式 is on by default and turned off and on from the console.
func TestCustomModelsEconomy(t *testing.T) {
	f := newFixture(t, withModels(t))
	p := newPage(t, f)
	p.open()
	view := func(body any) ModelsView {
		t.Helper()
		method := http.MethodGet
		if body != nil {
			method = http.MethodPost
		}
		res, b := p.do(method, modelsAPI, body)
		if res.StatusCode != 200 {
			t.Fatalf("%v: %d %s", body, res.StatusCode, b)
		}
		var v ModelsView
		json.Unmarshal(b, &v)
		return v
	}
	if !view(nil).Economy {
		t.Fatal("economy is off by default")
	}
	if view(map[string]any{"op": "economy", "economy": false}).Economy {
		t.Fatal("economy still on")
	}
	if st, _ := f.cfg.Models.Store.Load(); !st.NoEconomy {
		t.Fatal("not saved")
	}
	if !view(map[string]any{"op": "economy", "economy": true}).Economy {
		t.Fatal("economy still off")
	}
	if res, _ := p.do(http.MethodPost, modelsAPI, map[string]any{"op": "economy"}); res.StatusCode != 400 {
		t.Fatalf("economy without a value: %d", res.StatusCode)
	}
}

// The setup page with only a custom model (第 6 版 04): no CLI is needed.
// Before any model the first screen offers 「添加自定义模型」 only; the one
// added with 「检查并保存」 is selected by its name, renamed in place, and
// the wizard goes on without 安装 and 登录, the real run on the model.
func TestWizardCustomModel(t *testing.T) {
	f := newFixture(t, withModels(t))
	v := f.settled()
	env := func(v View) EnvView {
		for _, g := range v.Stages {
			for _, s := range g.Steps {
				if s.Key == stepEnv {
					b, _ := json.Marshal(s.Data)
					var e EnvView
					json.Unmarshal(b, &e)
					return e
				}
			}
		}
		t.Fatal("no env step")
		return EnvView{}
	}
	if e := env(v); len(e.Models) != 0 {
		t.Fatalf("models before any was added: %+v", e.Models)
	}
	base, _ := fakeModels(t, "", "qwen3-coder")
	f.do(ActionRequest{Action: "models", Args: map[string]string{"op": "add", "url": base, "models": "qwen3-coder", "select": "1"}})
	v = f.settled()
	e := env(v)
	if len(e.Models) != 2 || e.Models[0].Name != "qwen3-coder" || !e.Models[0].Ready || e.Executor != "custom:"+e.Models[0].ID || e.Added == nil || !e.Added.Passed() {
		t.Fatalf("after add: executor %q models %+v added %+v", e.Executor, e.Models, e.Added)
	}
	id := e.Models[0].ID
	f.do(ActionRequest{Action: "models", Args: map[string]string{"op": "rename", "id": id, "name": "本机 Qwen"}})
	if e := env(f.settled()); e.Models[0].Name != "本机 Qwen" {
		t.Fatalf("rename in place: %+v", e.Models[0])
	}
	if err := f.svc.Do(context.Background(), ActionRequest{Action: "models", Args: map[string]string{"op": "rename", "id": id, "name": ""}}); err == nil || !strings.Contains(err.Error(), "名字不能空着") {
		t.Fatalf("empty name: %v", err)
	}
	f.confirmEnv("lark", "custom:"+id, f.plainFolder("work"))
	if err := f.svc.Credentials(context.Background(), "lark/cred", map[string]string{"app_id": "app_synthetic", "app_secret": "sk-synthetic-SECRET-9f3a"}); err != nil {
		t.Fatal(err)
	}
	f.do(ActionRequest{Action: "check", Step: "lark/code"})
	f.ch.sendCode()
	f.do(ActionRequest{Action: "check", Step: "lark/code"})
	f.do(ActionRequest{Action: "act", Step: "lark/code", Value: "yes"})
	v = f.settled()
	for _, g := range v.Stages {
		for _, s := range g.Steps {
			if s.Key == stepInstall || s.Key == stepLogin {
				t.Fatalf("a custom model got the %s step", s.Key)
			}
		}
	}
	draft := f.finishWizard()
	if st, eff := f.lineState(draft); st != StateActive || eff != 1 {
		t.Fatalf("line after the real run: %s effective=%d", st, eff)
	}
	last := f.ver.reqs[len(f.ver.reqs)-1]
	if last.Executor != Custom || last.Model != id {
		t.Fatalf("the real run was not on the model: %+v", last)
	}
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	l := f.settled().Configured.Lines[0]
	if l.Executor != Custom || l.ExecutorName != "本机 Qwen" {
		t.Fatalf("line %+v", l)
	}
}

// A custom model member's card says how many tokens it used today.
func TestMemberTodayTokens(t *testing.T) {
	f, p, project := teamFixture(t)
	handoff := filepath.Join(f.root, "handoff")
	mustDir(t, handoff)
	p.post(t, teamAPI, team.Change{Action: "create", Name: "合成", ModuleName: "研发", Project: project, Handoff: handoff,
		Members: []team.Member{{Name: "研发", Role: "dev", Deliverable: "实现", Prompt: "实现", Tool: "custom", Model: "cm-0123456789ab"}}}, 200)
	ts, _ := team.List(context.Background(), f.db)
	id := ts[0].Modules[0].Members[0].ID
	conn, _ := f.db.Conn(context.Background())
	conn.ExecContext(context.Background(), `PRAGMA foreign_keys=OFF`)
	for _, q := range []string{
		`INSERT INTO team_run (task_id, attempt_id, member_id, tool, session_key, write_dir, state, created_at, credits) VALUES (1, 1, ?, 'custom', 'k1', 'w', 'ended', ?, 1500)`,
		`INSERT INTO team_run (task_id, attempt_id, member_id, tool, session_key, write_dir, state, created_at, credits) VALUES (1, 1, ?, 'custom', 'k2', 'w', 'ended', ?, 700)`,
	} {
		if _, err := conn.ExecContext(context.Background(), q, id, f.clock.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	conn.ExecContext(context.Background(), `INSERT INTO team_run (task_id, attempt_id, member_id, tool, session_key, write_dir, state, created_at, credits) VALUES (1, 1, ?, 'custom', 'k3', 'w', 'ended', ?, 9999)`, id, f.clock.Now().Add(-48*time.Hour).UnixMilli())
	conn.Close()
	_, b := p.do(http.MethodGet, teamAPI, nil)
	var got []team.Team
	json.Unmarshal(b, &got)
	if m := got[0].Modules[0].Members[0]; m.Today != 2200 {
		t.Fatalf("today %d", m.Today)
	}
}

// Deleting a model moves only the tasks with a round still to do; a
// finished task keeps the model it ran on.
func TestDeleteMovesOnlyUnfinishedTasks(t *testing.T) {
	f := newFixture(t, withModels(t))
	ctx := context.Background()
	conn, _ := f.db.Conn(ctx)
	defer conn.Close()
	conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`)
	for _, q := range []string{
		`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source, last_activity_at, created_at, model_ref)
			VALUES (1, 1, 'lark', 1, 1, 'custom', 1, 1, 'message', 0, 0, 'cm-old'), (2, 2, 'lark', 1, 1, 'custom', 1, 1, 'message', 0, 0, 'cm-old'),
			       (3, 3, 'lark', 1, 1, 'custom', 1, 1, 'message', 0, 0, 'cm-old')`,
		`INSERT INTO round (task_id, kind, prompt, state, created_at) VALUES (1, 'initial', 'x', 'done', 0), (2, 'initial', 'x', 'done', 0), (2, 'follow_up', 'y', 'queued', 0), (3, 'initial', 'x', 'running', 0)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.svc.moveUsers(ctx, "cm-old", "cm-new"); err != nil {
		t.Fatal(err)
	}
	got := map[int]string{}
	rows, _ := conn.QueryContext(ctx, `SELECT id, model_ref FROM task ORDER BY id`)
	for rows.Next() {
		var id int
		var ref string
		rows.Scan(&id, &ref)
		got[id] = ref
	}
	rows.Close()
	if got[1] != "cm-old" || got[2] != "cm-new" || got[3] != "cm-new" {
		t.Fatalf("tasks %v: the finished one must keep cm-old, the queued and running ones move", got)
	}
}
