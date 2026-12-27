package teamrun

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/executor/custom"
	"agentrelay/internal/secret"
	"agentrelay/internal/team"
	"agentrelay/internal/testports"
)

// A member on a custom model takes a collaboration task by itself and hands
// back its report (design 第 3–5 版: 一位自定义模型成员能完成一次协作任务并交回
// 报告): the real custom executor talks to a synthetic model, which runs a
// command (in the sandbox: a team runs 严格模式) and writes the report; the
// project itself stays read only for the reviewer.
func TestCustomModelMemberDoesATask(t *testing.T) {
	f := newFx(t, team.Member{})
	var id int64
	var mu sync.Mutex
	var cmdOut, projectWrite string
	l := testports.Listen(t)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			io.WriteString(w, `{"data":[{"id":"qwen3-coder"}]}`)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		var tools []string
		for _, m := range body["messages"].([]any) {
			if mm := m.(map[string]any); mm["role"] == "tool" {
				tools = append(tools, mm["content"].(string))
			}
		}
		call := func(name string, args map[string]any) {
			a, _ := json.Marshal(args)
			b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": nil,
				"tool_calls": []any{map[string]any{"id": "c" + name, "type": "function", "function": map[string]any{"name": name, "arguments": string(a)}}}}}},
				"usage": map[string]int{"prompt_tokens": 1000, "completion_tokens": 50}})
			w.Write(b)
		}
		wk := f.get(id)
		switch len(tools) {
		case 0:
			call("run_command", map[string]any{"command": "ls"})
		case 1:
			mu.Lock()
			cmdOut = tools[0]
			mu.Unlock()
			call("write_file", map[string]any{"path": filepath.Join(f.project, "main.go"), "content": "package main\n"})
		case 2:
			mu.Lock()
			projectWrite = tools[1]
			mu.Unlock()
			call("write_file", map[string]any{"path": wk.Report, "content": header(wk, "通过")})
		default:
			io.WriteString(w, `{"choices":[{"message":{"content":"已写好报告。"}}],"usage":{"prompt_tokens":1200,"completion_tokens":10}}`)
		}
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close(); http.DefaultClient.CloseIdleConnections() })

	models := custommodel.NewStore(f.root, secret.NewFile(filepath.Join(f.root, "model-secrets")))
	m, err := models.Add(custommodel.Model{Name: "本机 Qwen", Provider: custommodel.Local, BaseURL: "http://" + l.Addr().String() + "/v1", Model: "qwen3-coder",
		Caps: custommodel.Caps{Tools: true}})
	if err != nil {
		t.Fatal(err)
	}
	team.SetModelNames(models.Name)
	t.Cleanup(func() { team.SetModelNames(nil) })
	if err := f.r.cfg.Executors.Register(&custom.Executor{Models: models, Sessions: filepath.Join(f.root, "custom-sessions")}); err != nil {
		t.Fatal(err)
	}
	f.r.cfg.ModelReady = func(ref string) (string, bool) { return models.Name(ref), ref == m.ID }
	f.exec(`INSERT INTO executor_profile (executor, cli_path, cli_version, home_dir, model, login_state, updated_at) VALUES ('custom', ?, '', '', ?, 'passed', 0)`, "custom:"+m.ID, m.ID)
	res, _ := f.db.Exec(`INSERT INTO workspace (executor, name, real_path, detected_kind, kind, copy_root, added_at) VALUES ('custom', 'demo-app', '', 'plain', 'plain', '', 0)`)
	wsID, _ := res.LastInsertId()
	f.exec(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, login_path, added_at) VALUES (?, 0, ?, 'git', 'main', '/usr/bin:/bin', 0)`, wsID, f.project)
	f.exec(`UPDATE team_member SET tool='custom', model=?, session_id='' WHERE id=?`, m.ID, f.qa.ID)

	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	id = f.create(1)
	f.r.Wake()
	w := f.wait(id, "pending")
	last := w.Artifacts[len(w.Artifacts)-1]
	if last.Kind != "report" || last.Origin != "executed" || !strings.Contains(w.Reason, "通过") {
		t.Fatalf("report %+v reason %q", last, w.Reason)
	}
	if w.Run == nil || w.Run.State != "ended" || w.Run.Credits != 4360 {
		t.Fatalf("run %+v (tokens 3×1050 + 1210 = 4360)", w.Run)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(cmdOut, "退出码 0") {
		t.Errorf("the command did not run: %q", cmdOut)
	}
	if !strings.HasPrefix(projectWrite, "没执行") {
		t.Errorf("the reviewer wrote the project: %q", projectWrite)
	}
	if n := f.noticesText(); !strings.Contains(n, "本机 Qwen") || !strings.Contains(n, "已用 token") {
		t.Errorf("notices:\n%s", n)
	}
}
