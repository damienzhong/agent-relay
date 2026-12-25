package setup

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/evolve"
)

// 进化页的回放评测：列出考题（补存的写明）和下一代的评测；有退步时「升级」不装，
// 「仍然升级」装评测过的那一份；没有进化团队时「交给研发修」写明为什么交不了。
func TestConsoleReplay(t *testing.T) {
	var scripts []string
	f := newFixture(t, func(f *fixture) {
		f.cfg.Evolve = &evolve.Service{DB: f.db, DataDir: f.data, Version: "aaaaaaa", Now: f.clock.Now,
			Run: func(script, log string) error { scripts = append(scripts, script); return nil }}
	})
	app := filepath.Join(f.data, "evolve", "candidate-1", "AgentRelay.app")
	os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755)
	os.WriteFile(filepath.Join(app, "Contents", "MacOS", "agentrelay"), []byte("#!/bin/sh\n"), 0o755)
	gates := `[{"task":7,"step":9,"code":"T-7","title":"测试修复","kind":"product","round":1,"decision":"revise","said":"截图打不开","at":1,"verdict":"down","why":"多问了一次","local":false,"cur":"a","next":"b"}]`
	for _, q := range []string{
		`INSERT INTO team_task(id,team_id,module_id,title,source,source_file,source_sha,version,version_kind,version_check,basis,round,flow,deliverables,dedupe,state,created_at,updated_at,source_kind) VALUES(7,1,0,'测试修复','需求','','','v','digest','pending','b',1,3,'[]','d7','cancelled',0,0,'need')`,
		`INSERT INTO team_exam(task_id,team_id,goal,owner,outcome,origin,at) VALUES(7,1,'g','[]','已取消','backfill',1)`,
		`INSERT INTO evo_candidate(from_ver,version,state,app,gates,down,started_at,ended_at) VALUES('aaaaaaa','bbbbbbb','regressed','` + app + `','` + gates + `',1,1,2)`,
	} {
		if _, err := f.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	p := newPage(t, f)
	p.open()
	resp, b := p.do(http.MethodGet, evolveAPI, nil)
	var v struct {
		Exams     []map[string]any `json:"exams"`
		Total     int              `json:"exams_total"`
		Candidate *evolve.Candidate
		Note      string `json:"note"`
		Error     string `json:"error"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &v) != nil || v.Total != 1 || v.Exams[0]["origin"] != "backfill" || v.Candidate == nil || v.Candidate.State != "regressed" || !v.Candidate.AppKept || len(v.Candidate.Gates) != 1 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	if strings.Contains(string(b), app) {
		t.Fatal("the page is given the App's path")
	}
	resp, b = p.do(http.MethodPost, evolveAPI, map[string]any{"action": "upgrade"})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), "仍然升级") || len(scripts) != 0 {
		t.Fatalf("upgrade with a regression: %d %s", resp.StatusCode, b)
	}
	resp, b = p.do(http.MethodPost, evolveAPI, map[string]any{"action": "fix", "id": 1})
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &v) != nil || !strings.Contains(v.Note, "没有研发 AgentRelay 自己的团队") {
		t.Fatalf("fix: %d %s", resp.StatusCode, b)
	}
	resp, b = p.do(http.MethodPost, evolveAPI, map[string]any{"action": "force"})
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &v) != nil || !strings.Contains(v.Note, "评测过的这一份") || len(scripts) != 1 || !strings.Contains(scripts[0], "candidate-1/AgentRelay.app") {
		t.Fatalf("force: %d %s", resp.StatusCode, b)
	}
	if v.Candidate == nil || v.Candidate.Decided != "force" {
		t.Fatalf("decided %+v", v.Candidate)
	}
}
