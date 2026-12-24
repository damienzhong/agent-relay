package setup

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/confchange"
)

func cwGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@x")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// 写回项目文件：项目文件打开看到的是 main 上的；改了点「写进项目」提交到新分支等你批；团队规矩没写进项目时有提示，点了也一样；批了推分支、开 PR、合并。
func TestConfigWriteBack(t *testing.T) {
	f := newFixture(t)
	root := t.TempDir()
	proj := filepath.Join(f.home, "workspace", "huiying")
	bare := filepath.Join(root, "origin.git")
	os.MkdirAll(filepath.Join(proj, ".kiro/steering"), 0o755)
	cwGit(t, root, "init", "-q", "--bare", bare)
	cwGit(t, root, "init", "-q", "-b", "main", proj)
	os.WriteFile(filepath.Join(proj, ".kiro/steering/ohos.md"), []byte("# 打鸿蒙包\n"), 0o644)
	cwGit(t, proj, "add", ".")
	cwGit(t, proj, "commit", "-qm", "init")
	cwGit(t, proj, "config", "remote.origin.url", "git@github.com:me/huiying.git")
	cwGit(t, proj, "config", "remote.origin.pushurl", bare)
	cwGit(t, proj, "config", "user.name", "T")
	cwGit(t, proj, "config", "user.email", "t@x")
	// The working tree has the owner's own edit: the page shows main's.
	os.WriteFile(filepath.Join(proj, ".kiro/steering/ohos.md"), []byte("# 没提交的\n"), 0o644)
	gh := filepath.Join(root, "gh")
	os.WriteFile(gh, []byte("#!/bin/sh\ncase \"$2\" in create) echo https://github.com/me/huiying/pull/7;; view) echo m1;; esac\n"), 0o755)
	if _, err := f.db.Exec(`INSERT INTO ai_team (id, name, project, gate_release) VALUES (1, '骑牛记账本', ?, 1)`, proj); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO memory (team_id, kind, text, norm, origin, state, source, created_at, updated_at) VALUES (1, 'rule', '金额保留两位小数', 'a', 'owner', 'active', '你在记忆页写的', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	conf := &confchange.Service{DB: f.db, Git: "git", GH: gh, NoFetch: true}
	f.svc.cfg.Conf = conf
	p := newPage(t, f)
	p.open()
	call := func(method, path string, body any, want int, out any) {
		t.Helper()
		res, b := p.do(method, path, body)
		if res.StatusCode != want {
			t.Fatalf("%s %v: %d %s", path, body, res.StatusCode, b)
		}
		if out != nil && json.Unmarshal(b, out) != nil {
			t.Fatalf("body %s", b)
		}
	}
	var v ConfigView
	call(http.MethodGet, configAPI, nil, 200, &v)
	if !v.Write || len(v.Pending) != 1 || v.Pending[0].Missing != 1 || v.Pending[0].Path != "huiying/.kiro/steering/agentrelay-rules.md" {
		t.Fatalf("pending %+v", v.Pending)
	}
	var id string
	for _, it := range v.Items {
		if it.Rel == ".kiro/steering/ohos.md" {
			id = it.ID
			if !it.Edit {
				t.Fatalf("project file not editable %+v", it)
			}
		}
	}
	var c ProjectContent
	call(http.MethodGet, configAPI+"?id="+url.QueryEscape(id), nil, 200, &c)
	if c.Text != "# 打鸿蒙包\n" || c.Main != "main" || !c.Exists {
		t.Fatalf("content %+v", c)
	}
	call(http.MethodPost, configAPI, map[string]any{"action": "propose", "id": id, "text": "# 打鸿蒙包\n- 先拷签名\n", "hash": c.Hash, "request": "r-propose-1"}, 200, &v)
	if len(v.Changes) != 1 || v.Changes[0].State != confchange.Waiting || !strings.Contains(v.Note, "等你批准") {
		t.Fatalf("after propose %+v %q", v.Changes, v.Note)
	}
	if b, _ := os.ReadFile(filepath.Join(proj, ".kiro/steering/ohos.md")); string(b) != "# 没提交的\n" {
		t.Fatalf("working tree written: %q", b)
	}
	call(http.MethodPost, configAPI, map[string]any{"action": "rules", "team": 1, "hash": v.Pending[0].Hash, "request": "r-rules-1"}, 200, &v)
	if len(v.Changes) != 2 || len(v.Pending) != 0 || v.Changes[0].Diff[len(v.Changes[0].Diff)-1].Text != "- 金额保留两位小数（你在记忆页写的）" {
		t.Fatalf("after rules %+v %+v", v.Changes, v.Pending)
	}
	call(http.MethodPost, configAPI, map[string]any{"action": "approve", "change": v.Changes[1].ID}, 200, &v)
	conf.Wait()
	call(http.MethodGet, configAPI, nil, 200, &v)
	if v.Changes[1].State != confchange.Merged || v.Changes[1].PRNumber != 7 {
		t.Fatalf("merged %+v", v.Changes[1])
	}
	// A path the scan did not find, or a global file, never goes through propose.
	call(http.MethodPost, configAPI, map[string]any{"action": "propose", "id": "steering:" + filepath.Join(proj, "app/x.md"), "text": "x", "request": "r-bad-1"}, 400, nil)
}
