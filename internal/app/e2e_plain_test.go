package app_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
	"agentrelay/internal/im"
	"agentrelay/internal/im/devchat"
	"agentrelay/internal/store"
)

// TestE2EPlain: a plain folder's put-back, the conflict choice and the
// undo, with buttons (Lark style) and with replies quoting the cards
// (DingTalk style).
func TestE2EPlain(t *testing.T) {
	for _, c := range []struct {
		name  string
		style im.ID
	}{{"lark", devchat.Lark}, {"ding", devchat.DingTalk}} {
		t.Run(c.name, func(t *testing.T) { plainFlow(newBackend(t, c.style, "codex")) })
	}
}

func (b *backend) file(path string) string {
	b.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

func plainFlow(b *backend) {
	report := filepath.Join(b.notes, "周报.md")
	var n int64
	b.step("put_back", func() {
		s := b.seq()
		b.send("/ws notes")
		b.waitText(s, "notes")
		b.send("写 周报.md 第二版")
		n = b.lastTask()
		c := b.taskCard(n, "done")
		if b.file(report) != "第一版\n" {
			b.t.Fatalf("the folder changed before the put-back")
		}
		if b.lark() {
			b.click(c.ID, "放回我的文件夹")
		} else {
			b.send("放回", sendOpts{quote: c.ID})
		}
		b.taskCard(n, "put")
		if got := b.file(report); got != "第二版\n" {
			b.t.Errorf("周报.md after the put-back %q", got)
		}
		if got := b.file(filepath.Join(b.notes, "keep.txt")); got != "keep\n" {
			b.t.Errorf("keep.txt %q", got)
		}
	})
	b.step("conflict", func() {
		b.send("写 周报.md 第三版")
		c := b.taskCard(n, "done")
		b.write(report, "我自己改的\n") // the owner edits the folder meanwhile
		if b.lark() {
			b.click(c.ID, "放回我的文件夹")
		} else {
			b.send("放回", sendOpts{quote: c.ID})
		}
		cc := b.waitCard(n, "conflict", "conflict")
		if got := b.file(report); got != "我自己改的\n" {
			b.t.Fatalf("a conflicting file was overwritten before the choice: %q", got)
		}
		if b.lark() {
			b.click(cc.ID, "都用 AI 改的")
		} else {
			b.send("都用 AI 的", sendOpts{quote: cc.ID})
		}
		b.eventually("the AI's version written", func() bool { return b.file(report) == "第三版\n" })
	})
	b.step("undo", func() {
		c := b.cardMsg(n, "task")
		s := b.seq()
		if b.lark() {
			b.send("撤回", sendOpts{quote: c.ID})
		} else {
			b.send("#" + itoa(n) + " 撤回")
		}
		b.waitText(s, "")
		b.eventually("the undo", func() bool { return b.file(report) == "我自己改的\n" })
	})
}

// TestE2EControl: control.sock's status shows the line and a running task,
// and stop stops the background (the run interrupted for the next start).
func TestE2EControl(t *testing.T) {
	b := newBackend(t, devchat.Lark, "kiro")
	b.send("等 c1")
	b.waitRound(1, "running")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := control.Call(ctx, app.ControlSocket(b.dir), control.Request{Op: control.OpStatus})
	if err != nil {
		t.Fatal(err)
	}
	st := r.Status
	if len(st.Lines) != 1 || st.Lines[0].Channel != "lark" || st.Lines[0].Executor != "kiro" || st.Lines[0].State != "active" ||
		st.Lines[0].Connection != "online" {
		t.Errorf("status lines %+v", st.Lines)
	}
	if len(st.Tasks) != 1 || st.Tasks[0].Number != 1 || st.Tasks[0].State != "running" || st.Tasks[0].Workspace != "repo" {
		t.Errorf("status tasks %+v", st.Tasks)
	}
	if st.DevChat == "" {
		t.Errorf("status does not say devchat is on")
	}
	// The intake switch is in the status (the walkthrough found status and
	// doctor saying 可以接单 with intake paused).
	if st.Intake != "open" {
		t.Errorf("status intake %q, want open", st.Intake)
	}
	b.send("/pause")
	if r, err := control.Call(ctx, app.ControlSocket(b.dir), control.Request{Op: control.OpStatus}); err != nil || r.Status.Intake != "paused" {
		t.Errorf("status intake after /pause: %+v %v", r.Status.Intake, err)
	}
	b.send("/resume")
	if _, err := control.Call(ctx, app.ControlSocket(b.dir), control.Request{Op: control.OpStop}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-b.done:
		if err != nil {
			t.Fatalf("background stopped with %v", err)
		}
	case <-time.After(40 * time.Second):
		t.Fatal("background did not stop")
	}
	b.cancel()
	b.cancel = nil
	if got := b.oneDB(`SELECT state FROM run ORDER BY id DESC LIMIT 1`); got != "interrupted" {
		t.Errorf("run after stop %s, want interrupted", got)
	}
	b.start()
	b.taskCard(1, "done")
}

// oneDB reads the database while the background is stopped.
func (b *backend) oneDB(q string) string {
	b.t.Helper()
	db, err := store.Open(app.DatabasePath(b.dir))
	if err != nil {
		b.t.Fatal(err)
	}
	defer db.Close()
	var v string
	if err := db.QueryRow(q).Scan(&v); err != nil {
		b.t.Fatal(err)
	}
	return v
}
