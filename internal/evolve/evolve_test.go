package evolve

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/store"
)

type fx struct {
	t       *testing.T
	db      *sql.DB
	data    string
	now     time.Time
	scripts []string
	told    []Event
}

func newFx(t *testing.T) *fx {
	f := &fx{t: t, data: t.TempDir(), now: time.Date(2026, 12, 25, 10, 0, 0, 0, time.Local)}
	db, err := store.Open(filepath.Join(f.data, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f.db = db
	return f
}

func (f *fx) svc(version string) *Service {
	return &Service{DB: f.db, DataDir: f.data, Version: version, Now: func() time.Time { return f.now },
		Run:    func(script, log string) error { f.scripts = append(f.scripts, script); return nil },
		Notify: func(_ context.Context, e Event) { f.told = append(f.told, e) }}
}

func (f *fx) keep(v string) {
	f.t.Helper()
	p := filepath.Join(f.data, "generations", v, "AgentRelay.app", "Contents", "MacOS")
	os.MkdirAll(p, 0o755)
	os.WriteFile(filepath.Join(p, "agentrelay"), []byte("#!/bin/sh\n"), 0o755)
}

func (f *fx) fail(at time.Time, n int) {
	f.db.Exec(`INSERT OR IGNORE INTO team_task(id,team_id,module_id,title,source,source_file,source_sha,version,version_kind,version_check,basis,round,flow,deliverables,dedupe,state,created_at,updated_at) VALUES(1,1,0,'t','需求','','','v','digest','pending','b',1,3,'[]','d1','closed',0,0)`)
	f.db.Exec(`INSERT OR IGNORE INTO team_step(id,task_id,kind,member_id,member,round,input_version,state) VALUES(1,1,'design',1,'{}',1,'in','reported')`)
	f.db.Exec(`INSERT OR IGNORE INTO team_attempt(id,step_id,n,mode,state,created_at) VALUES(1,1,1,'auto','reported',0)`)
	for i := 0; i < n; i++ {
		if _, err := f.db.Exec(`INSERT INTO team_run(task_id,attempt_id,member_id,tool,session_id,session_key,write_dir,auto,state,created_at,outcome) VALUES(1,1,1,'kiro','','k','/x',1,'ended',?,'failed')`, at.Add(time.Duration(i)*time.Minute).UnixMilli()); err != nil {
			f.t.Fatal(err)
		}
	}
}

// 记下这一代、留着的上一代；回到上一代交给后台脚本；新的一代起来时记成换好了并告诉手机。
func TestGenerationsAndBack(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	old := f.svc("aaaaaaa")
	if err := old.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if out, _ := old.Back(ctx, "console", "x", false); !strings.Contains(out, "没有留着的上一代") {
		t.Fatal(out)
	}
	f.now = f.now.Add(24 * time.Hour)
	f.keep("aaaaaaa")
	cur := f.svc("bbbbbbb")
	if err := cur.Start(ctx); err != nil {
		t.Fatal(err)
	}
	p, ok, _ := cur.Previous(ctx)
	if !ok || p.Version != "aaaaaaa" {
		t.Fatalf("previous %+v %v", p, ok)
	}
	out, err := cur.Back(ctx, "console", "你点的", false)
	if err != nil || !strings.Contains(out, "开始回到上一代 aaaaaaa") || len(f.scripts) != 1 {
		t.Fatalf("%s %v %d", out, err, len(f.scripts))
	}
	if !strings.Contains(f.scripts[0], "generations/aaaaaaa/AgentRelay.app") || !strings.Contains(f.scripts[0], "agentrelay stop") || !strings.Contains(f.scripts[0], "open '/Applications/AgentRelay.app'") {
		t.Fatalf("script %s", f.scripts[0])
	}
	if out, _ := cur.Back(ctx, "console", "x", false); !strings.Contains(out, "已经在升级或回到上一代") {
		t.Fatal(out)
	}
	if err := exec.Command("bash", "-n", "-c", f.scripts[0]).Run(); err != nil {
		t.Fatalf("script syntax: %v", err)
	}
	// The previous generation starts again: done, told.
	back := f.svc("aaaaaaa")
	if err := back.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.told) != 1 || f.told[0].State != "done" || f.told[0].To != "aaaaaaa" || f.told[0].Kind != "rollback" {
		t.Fatalf("told %+v", f.told)
	}
	if title, _ := EventText(f.told[0]); title != "回到了上一代" {
		t.Fatal(title)
	}
}

// 没换成：脚本留下失败原因，这一代起来时记成没成功。
func TestEventFailed(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	f.keep("aaaaaaa")
	f.svc("aaaaaaa").Start(ctx)
	f.now = f.now.Add(time.Hour)
	s := f.svc("bbbbbbb")
	s.Start(ctx)
	s.Back(ctx, "phone", "x", false)
	os.MkdirAll(filepath.Join(f.data, "evolve"), 0o700)
	os.WriteFile(s.resultOf(1), []byte("停后台的时候取消了，什么都没换\n"), 0o600)
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.told) != 1 || f.told[0].State != "failed" || !strings.Contains(f.told[0].Problem, "取消了") {
		t.Fatalf("told %+v", f.told)
	}
}

// 升级后 2 小时里故障比上一代平均多 3 次以上才自动回去，每一代只回一次；过了 2 小时不管。
func TestAutoBack(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	start := f.now
	f.svc("aaaaaaa").Start(ctx)
	f.fail(start, 2) // 2 in 20 hours: 0.2 per 2 hours
	f.now = start.Add(20 * time.Hour)
	f.keep("aaaaaaa")
	s := f.svc("bbbbbbb")
	s.Start(ctx)
	f.fail(f.now, 3)
	f.now = f.now.Add(30 * time.Minute)
	if err := s.Check(ctx); err != nil || len(f.scripts) != 0 {
		t.Fatalf("went back with 3 (< 0.2+3): %v %d", err, len(f.scripts))
	}
	f.fail(f.now, 1)
	f.now = f.now.Add(time.Minute)
	if err := s.Check(ctx); err != nil || len(f.scripts) != 1 {
		t.Fatalf("did not go back: %v %d", err, len(f.scripts))
	}
	evs, _ := s.Events(ctx)
	if len(evs) != 1 || evs[0].Kind != "auto_rollback" || !strings.Contains(evs[0].Why, "故障 4 次") {
		t.Fatalf("event %+v", evs)
	}
	// Once only.
	s.DB.Exec("UPDATE evo_event SET state='failed'")
	s.Check(ctx)
	if len(f.scripts) != 1 {
		t.Fatal("went back twice")
	}
	// Past the watch: nothing.
	f2 := newFx(t)
	f2.svc("aaaaaaa").Start(ctx)
	f2.now = f2.now.Add(20 * time.Hour)
	f2.keep("aaaaaaa")
	s2 := f2.svc("bbbbbbb")
	s2.Start(ctx)
	f2.now = f2.now.Add(3 * time.Hour)
	f2.fail(f2.now.Add(-time.Hour), 9)
	s2.Check(ctx)
	if len(f2.scripts) != 0 {
		t.Fatal("went back after the watch")
	}
}

// 升级：main 没有新提交就不升；有新提交才交给脚本：在 main 的副本里跑格式、vet、测试（失败的包重跑一次），再打包安装。
func TestUpgrade(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "agent-relay")
	run := func(dir string, args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@x")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	os.MkdirAll(repo, 0o755)
	run(repo, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(repo, "a"), []byte("1"), 0o644)
	run(repo, "add", ".")
	run(repo, "commit", "-qm", "1")
	v1 := run(repo, "rev-parse", "--short=7", "HEAD")
	run(repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	s := f.svc(v1)
	s.Repo = func(context.Context) string { return repo }
	s.Start(ctx)
	if out, err := s.Upgrade(ctx, "console", false); err != nil || !strings.Contains(out, "不用升级") {
		t.Fatalf("%s %v", out, err)
	}
	os.WriteFile(filepath.Join(repo, "a"), []byte("2"), 0o644)
	run(repo, "commit", "-qam", "2")
	run(repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	out, err := s.Upgrade(ctx, "phone", false)
	if err != nil || !strings.Contains(out, "开始升级到") || len(f.scripts) != 1 {
		t.Fatalf("%s %v", out, err)
	}
	sc := f.scripts[0]
	for _, want := range []string{"git worktree add --quiet --detach", "go vet ./...", "go test ./... -count=1", "go test $again -count=1", "scripts/build-app.sh --install", "git worktree remove --force"} {
		if !strings.Contains(sc, want) {
			t.Fatalf("script lacks %q:\n%s", want, sc)
		}
	}
	if err := exec.Command("bash", "-n", "-c", sc).Run(); err != nil {
		t.Fatalf("script syntax: %v", err)
	}
}
