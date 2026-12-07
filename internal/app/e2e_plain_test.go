package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
	"agentrelay/internal/im"
	"agentrelay/internal/im/devchat"
	"agentrelay/internal/store"
)

// TestE2EPlain: in a plain folder the AI's changes go straight into the
// folder; the done card offers nothing to put back, and the owner's own
// edit of another file stays. Lark style and DingTalk style.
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
	b.step("direct", func() {
		s := b.seq()
		b.send("/ws notes")
		b.waitText(s, "notes")
		b.send("写 周报.md 第二版")
		n = b.lastTask()
		c := b.taskCard(n, "done")
		if got := b.file(report); got != "第二版\n" {
			b.t.Errorf("周报.md after the round %q", got)
		}
		if strings.Contains(c.Card.Body, "放回") {
			b.t.Errorf("the done card offers a put-back:\n%s", c.Card.Body)
		}
		if got := b.file(filepath.Join(b.notes, "keep.txt")); got != "keep\n" {
			b.t.Errorf("keep.txt %q", got)
		}
	})
	b.step("owner_edits_meanwhile", func() {
		b.write(filepath.Join(b.notes, "keep.txt"), "我自己改的\n")
		b.send("写 周报.md 第三版")
		b.eventually("2 done rounds", func() bool {
			return b.n(`SELECT COUNT(*) FROM round r JOIN task t ON t.id=r.task_id WHERE t.number=? AND r.state='done'`, n) == 2
		})
		if got := b.file(report); got != "第三版\n" {
			b.t.Errorf("周报.md after the follow-up %q", got)
		}
		if got := b.file(filepath.Join(b.notes, "keep.txt")); got != "我自己改的\n" {
			b.t.Errorf("the owner's edit was lost: %q", got)
		}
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
