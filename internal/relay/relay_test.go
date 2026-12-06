package relay

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/im/dingtalk"
)

type fakeExec struct {
	mu      sync.Mutex
	files   []string
	started chan struct{}
	block   bool
}

func (f *fakeExec) ID() executor.ID { return "fake" }
func (f *fakeExec) Run(ctx context.Context, req executor.Request, _ func(executor.Progress)) (executor.Result, error) {
	entries, _ := os.ReadDir(req.Workdir)
	f.mu.Lock()
	for _, e := range entries {
		f.files = append(f.files, e.Name())
	}
	f.mu.Unlock()
	if f.started != nil {
		f.started <- struct{}{}
	}
	if f.block {
		<-ctx.Done()
		return executor.Result{Outcome: executor.Cancelled}, nil
	}
	return executor.Result{Outcome: executor.Succeeded, Summary: "ok token=abcdef123456"}, nil
}

type replies struct {
	mu  sync.Mutex
	got []string
	ch  chan string
}

func (r *replies) fn() dingtalk.Reply {
	return func(_ context.Context, s string) error {
		r.mu.Lock()
		r.got = append(r.got, s)
		r.mu.Unlock()
		r.ch <- s
		return nil
	}
}

func (r *replies) next(t *testing.T) string {
	t.Helper()
	select {
	case s := <-r.ch:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("no reply")
		return ""
	}
}

func setup(t *testing.T, ex executor.Executor) (*Relay, *replies, dingtalk.Message) {
	t.Helper()
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main"), 0o600)
	os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("x"), 0o600)
	ch, _ := dingtalk.NewChallenge(time.Minute)
	r := &Relay{Exec: ex, Workspace: ws, ViewRoot: t.TempDir(), Challenge: ch,
		SaveOwner: func(dingtalk.Owner) error { return nil }, Log: log.New(io.Discard, "", 0)}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go r.Run(ctx)
	base := dingtalk.Message{ConversationType: "1", ChatbotCorpID: "c", ChatbotUserID: "b", SenderCorpID: "c", SenderStaffID: "me"}
	return r, &replies{ch: make(chan string, 16)}, base
}

func msg(base dingtalk.Message, id, text string) dingtalk.Message {
	base.MsgID, base.Text = id, text
	return base
}

func TestBindThenRun(t *testing.T) {
	ex := &fakeExec{}
	r, rep, base := setup(t, ex)

	r.Handle(msg(base, "1", "读一下"), rep.fn()) // unbound: ignored silently
	r.Handle(msg(base, "2", "绑定 "+r.Challenge.Code), rep.fn())
	if s := rep.next(t); !strings.Contains(s, "绑定成功") {
		t.Fatalf("bind reply = %q", s)
	}
	stranger := base
	stranger.SenderStaffID = "other"
	r.Handle(msg(stranger, "3", "读一下"), rep.fn())
	r.Handle(msg(base, "4", "读一下"), rep.fn())
	r.Handle(msg(base, "4", "读一下"), rep.fn()) // duplicate delivery
	if s := rep.next(t); !strings.Contains(s, "已接单") {
		t.Fatalf("accept reply = %q", s)
	}
	final := rep.next(t)
	if !strings.Contains(final, "完成") || strings.Contains(final, "abcdef123456") {
		t.Fatalf("final reply = %q", final)
	}
	select {
	case s := <-rep.ch:
		t.Fatalf("unexpected extra reply %q", s)
	case <-time.After(300 * time.Millisecond):
	}
	if len(ex.files) != 1 || ex.files[0] != "main.go" {
		t.Errorf("executor saw %v, want only main.go", ex.files)
	}
	views, _ := os.ReadDir(r.ViewRoot)
	if len(views) != 0 {
		t.Errorf("snapshot left behind: %v", views)
	}
}

func TestStopCancelsCurrent(t *testing.T) {
	ex := &fakeExec{block: true, started: make(chan struct{}, 1)}
	r, rep, base := setup(t, ex)
	r.Handle(msg(base, "1", "绑定 "+r.Challenge.Code), rep.fn())
	rep.next(t)
	r.Handle(msg(base, "2", "长任务"), rep.fn())
	rep.next(t)
	<-ex.started
	r.Handle(msg(base, "3", "停止"), rep.fn())
	// The ack and the final result race; both must arrive.
	got := rep.next(t) + "\n" + rep.next(t)
	if !strings.Contains(got, "正在停止") || !strings.Contains(got, "已停止") {
		t.Fatalf("replies = %q", got)
	}
}

func TestRedactAndTruncate(t *testing.T) {
	in := "a eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.abc sk-abcdefghijklmnopqrstu password: hunter22 b"
	out := Redact(in)
	for _, bad := range []string{"eyJhbGci", "sk-abcdef", "hunter22"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q not redacted: %s", bad, out)
		}
	}
	if got := Truncate("一二三四", 2); got != "一二…（已截断）" {
		t.Errorf("Truncate = %q", got)
	}
}
