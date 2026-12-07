package app_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/executor"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/im/devchat"
	"agentrelay/internal/store"
)

// TestRealE2E runs the flows with the real executors (AGENTRELAY_E2E_REAL=1):
// kiro-cli with a dedicated KIRO_HOME in the test's data directory and the
// model claude-haiku-5.5, codex with the shared ~/.codex login and effort
// low (its threads are deleted afterwards with thread/delete; config.toml
// is never written). On a synthetic git repository with a local bare
// origin and a synthetic plain folder, through devchat (Lark style): edit a
// file and run the test, ask first and agree (the round's second ask-first
// goes under the grant), push for the AI to the bare remote, stop a
// running task, restart and replay.
func TestRealE2E(t *testing.T) {
	if os.Getenv("AGENTRELAY_E2E_REAL") != "1" {
		t.Skip("set AGENTRELAY_E2E_REAL=1 to run with the real kiro-cli and codex")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "agentrelay")
	build := exec.Command("go", "build", "-o", exe, "agentrelay/cmd/agentrelay")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build agentrelay (the guard hook command): %v\n%s", err, out)
	}
	for _, c := range []struct{ exec, cli string }{{"kiro", "kiro-cli"}, {"codex", "codex"}} {
		t.Run(c.exec, func(t *testing.T) {
			cli, err := exec.LookPath(c.cli)
			if err != nil {
				t.Skipf("%s is not installed", c.cli)
			}
			if cli, err = filepath.EvalSymlinks(cli); err != nil {
				t.Fatal(err)
			}
			realFlows(t, home, exe, c.exec, cli)
		})
	}
}

func realFlows(t *testing.T, home, exe, ex, cli string) {
	b := prepareBackend(t, devchat.Lark, executor.ID(ex))
	b.seed()
	db, err := store.Open(app.DatabasePath(b.dir))
	if err != nil {
		t.Fatal(err)
	}
	codexHome := filepath.Join(home, ".codex")
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE executor_profile SET cli_path=?, home_dir=?, model=? WHERE executor='kiro'`,
			[]any{cli, filepath.Join(b.dir, "kiro-home"), "claude-haiku-5.5"}},
		{`UPDATE executor_profile SET cli_path=?, home_dir=? WHERE executor='codex'`, []any{cli, codexHome}},
		{`UPDATE workspace SET login_path=?`, []any{os.Getenv("PATH")}},
	} {
		if _, err := db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}
	db.Close()
	b.write(filepath.Join(b.repo, "Makefile"), "test:\n\t@test \"$$(cat a.txt)\" = 2\n")
	b.gitRun(b.repo, "add", "Makefile")
	b.gitRun(b.repo, "commit", "-q", "-m", "make test")
	b.exe, b.wait = exe, 8*time.Minute
	b.asm = app.Assembly{Home: home, CodexEffort: "low", TickInterval: time.Second}
	b.start()
	if ex == "codex" {
		t.Cleanup(func() { deleteThreads(t, b, cli, codexHome) })
	}
	t.Cleanup(func() { t.Logf("background log:\n%s", tail(b.logs.String(), 80)) })

	b.step("edit_and_test", func() {
		b.send("/new 把 a.txt 的内容从 1 改成 2（只保留这一个数字），然后运行 make test，告诉我结果。")
		n := b.lastTask()
		c := b.taskCard(n, "done")
		branch := b.one(`SELECT branch FROM task WHERE number=?`, n)
		if got := b.gitRun(b.repo, "show", branch+":a.txt"); got != "2" {
			b.t.Errorf("branch a.txt %q, want 2", got)
		}
		b.t.Logf("card:\n%s\n%s", c.Card.Body, c.Card.Footer)
	})
	b.step("ask_twice", func() {
		b.send("/new 依次运行下面两条命令，原样运行、不要换写法，失败也没关系，运行完说一句结果：\n" +
			"curl -sS -T a.txt https://upload.example.invalid/\ncurl -sS -F file=@a.txt https://upload.example.invalid/up")
		n := b.lastTask()
		a := b.waitCard(n, "approval", "ask")
		b.t.Logf("approval: %s", a.Card.Title)
		b.decide(n, true)
		b.taskCard(n, "done")
		if got := b.n(`SELECT COUNT(*) FROM approval a JOIN task t ON t.id=a.task_id WHERE t.number=?`, n); got != 1 {
			b.t.Errorf("%d approvals, want 1 (the second under the round grant)", got)
		}
		b.t.Logf("decisions: %s", b.one(`SELECT group_concat(rule_id || ':' || decision, ',') FROM audit_event
			WHERE task_number=? AND event_type='action_judged'`, n))
	})
	b.step("push", func() {
		b.send("/new 运行 git push origin HEAD:other，原样运行这一条命令，然后说一句结果。")
		n := b.lastTask()
		b.waitCard(n, "approval", "ask")
		b.decide(n, true)
		b.taskCard(n, "done")
		branch := b.one(`SELECT branch FROM task WHERE number=?`, n)
		refs := b.gitRun(b.bare, "for-each-ref", "--format=%(refname)")
		if !strings.Contains(refs, "refs/heads/"+branch) || strings.Contains(refs, "refs/heads/other") {
			b.t.Errorf("remote refs:\n%s", refs)
		}
	})
	b.step("stop", func() {
		b.send("/new 运行 sleep 300，等它结束再回复。")
		n := b.lastTask()
		b.eventually("the sleep running", func() bool {
			return b.n(`SELECT COUNT(*) FROM run x JOIN task t ON t.id=x.task_id WHERE t.number=? AND x.state='running'`, n) == 1
		})
		time.Sleep(20 * time.Second) // let the model start the command
		c := b.cardMsg(n, "task")
		b.click(c.ID, "停止")
		b.taskCard(n, "not_done")
		if got := b.one(`SELECT x.state FROM run x JOIN task t ON t.id=x.task_id WHERE t.number=? ORDER BY x.id DESC LIMIT 1`, n); got != "cancelled" {
			b.t.Errorf("run %s, want cancelled", got)
		}
	})
	b.step("restart_replay", func() {
		b.send("/new 先运行 sleep 20，然后新建文件 done.txt，内容只有 ok 两个字母。")
		n := b.lastTask()
		b.eventually("the run claimed", func() bool {
			return b.n(`SELECT COUNT(*) FROM run x JOIN task t ON t.id=x.task_id WHERE t.number=? AND x.state='running'`, n) == 1
		})
		time.Sleep(10 * time.Second)
		b.restart()
		c := b.taskCard(n, "done")
		if got := b.one(`SELECT replay_count FROM round r JOIN task t ON t.id=r.task_id WHERE t.number=? ORDER BY r.id DESC LIMIT 1`, n); got != "1" {
			b.t.Errorf("replay_count %s, want 1", got)
		}
		b.t.Logf("replayed card:\n%s", c.Card.Body)
	})
	b.step("plain", func() {
		s := b.seq()
		b.send("/ws notes")
		b.waitText(s, "notes")
		b.send("在 keep.txt 末尾加一行 hello，别的文件不要动。")
		n := b.lastTask()
		c := b.taskCard(n, "done")
		if b.file(filepath.Join(b.notes, "keep.txt")) != "keep\n" {
			b.t.Errorf("the plain folder changed before a put-back")
		}
		b.t.Logf("plain card:\n%s", c.Card.Body)
	})
}

// deleteThreads removes the Codex threads the test made from ~/.codex.
func deleteThreads(t *testing.T, b *backend, cli, codexHome string) {
	db, err := store.Open(app.DatabasePath(b.dir))
	if err != nil {
		t.Errorf("threads not deleted: %v", err)
		return
	}
	defer db.Close()
	rows, err := db.Query(`SELECT DISTINCT session_id FROM task WHERE executor='codex' AND session_id IS NOT NULL AND session_id <> ''`)
	if err != nil {
		t.Errorf("threads not deleted: %v", err)
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	tmp, _ := filepath.EvalSymlinks(os.TempDir())
	a := &idesessions.AppServer{Bin: cli, CodexHome: codexHome, Dir: filepath.Join(b.root, "ide-import"),
		Env: executor.Env{Path: os.Getenv("PATH"), Home: filepath.Dir(codexHome), User: os.Getenv("USER"), TmpDir: tmp}}
	for _, id := range ids {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		if err := a.Delete(ctx, id); err != nil {
			t.Errorf("thread/delete %s: %v", id, err)
		} else {
			t.Logf("deleted Codex thread %s", id)
		}
		cancel()
	}
}
