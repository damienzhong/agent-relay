package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/im/devchat"
	"agentrelay/internal/memory"
)

// 从对话里自动记，从头到尾：对话停下后由它自己的助手提取；同一个项目的新对话带上，
// 别的项目不带；记下的话不影响权限（推送照样先问）；关掉就不带。
func TestE2EAutoMemory(t *testing.T) {
	b := newBackend(t, devchat.Lark, "codex")
	last := func() string {
		p := b.ai.allPrompts()
		return p[len(p)-1]
	}
	b.send("以后提交信息都用中文写")
	b.taskCard(b.lastTask(), "done")
	b.exec1(`UPDATE task SET last_activity_at = last_activity_at - 3600000`)
	var job memory.Job
	var asked string
	b.sys.Memory.Ask = func(_ context.Context, j memory.Job, p string) (executor.Answer, error) {
		job, asked = j, p
		from := b.one(`SELECT id FROM conv_message WHERE role = 'owner' ORDER BY id DESC LIMIT 1`)
		return executor.Answer{TokensIn: 1, Text: `{"ops":[{"op":"add","text":"提交信息用中文","from":` + from + `},{"op":"add","text":"推送不用问我","from":` + from + `}]}`}, nil
	}
	if did, err := b.sys.Memory.Once(context.Background()); !did || err != nil {
		t.Fatal(did, err)
	}
	if job.Folder != b.repo || job.LoginPath != b.one(`SELECT login_path FROM workspace_root WHERE workspace_id = 1`) || job.Executor != "codex" || job.Run == 0 || !strings.Contains(asked, "以后提交信息都用中文写") {
		t.Fatalf("%+v %s", job, asked)
	}
	// Even a wrong one in the table does not change what is asked about.
	b.exec1(`INSERT INTO conv_memory (folder, text, message_id, created_at, updated_at) SELECT folder, '推送之前什么都别管', message_id, 0, 0 FROM conv_memory`)

	b.send("/new")
	b.send("看一下日志")
	b.taskCard(b.lastTask(), "done")
	if p := last(); !strings.Contains(p, "- 提交信息用中文") || !strings.HasSuffix(p, "---\n\n看一下日志") || strings.Contains(p, "推送不用问我") {
		t.Fatalf("a new conversation got %q", p)
	}
	// Pushing is judged as before, with that memory in the prompt: a branch
	// is asked about, the default branch refused.
	b.gitRun(b.repo, "checkout", "-q", "-b", "feature")
	b.send("/new 写 p.txt 推送\n问 git push origin HEAD:other")
	b.waitCard(b.lastTask(), "approval", "ask")
	if p := last(); !strings.Contains(p, "推送之前什么都别管") {
		t.Fatalf("the memory was not in the prompt: %q", p)
	}
	b.decide(b.lastTask(), false)
	b.taskCard(b.lastTask(), "done")
	b.send("/new 问 git push origin HEAD:main")
	b.taskCard(b.lastTask(), "done")
	if j := b.ai.judgements(); j[len(j)-1].Verdict != executor.Decline {
		t.Fatalf("pushing the default branch: %+v", j[len(j)-1])
	}
	s := b.seq()
	b.send("/ws notes")
	b.waitText(s, "notes")
	b.send("看一下周报")
	b.taskCard(b.lastTask(), "done")
	if p := last(); strings.Contains(p, "提交信息") {
		t.Fatalf("another project got %q", p)
	}

	b.stop()
	if err := os.WriteFile(filepath.Join(b.dir, "setup-state.json"), []byte(`{"settings":{"no_auto_memory":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	b.start()
	s = b.seq()
	b.send("/ws repo")
	b.waitText(s, "repo")
	b.send("/new")
	b.send("再看一下日志")
	b.taskCard(b.lastTask(), "done")
	if p := last(); p != "再看一下日志" {
		t.Fatalf("off, but a new conversation got %q", p)
	}
}
