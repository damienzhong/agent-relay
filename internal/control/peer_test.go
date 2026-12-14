package control_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agentrelay/internal/control"
	"agentrelay/internal/proc"
)

// peers starts client processes against one server and reads what they
// got.
type peers struct {
	t    *testing.T
	s    *control.Server
	logs *logBuf
	rec  *recorder
	bin  string
	dir  string
	n    int
}

func newPeers(t *testing.T) *peers {
	rec := &recorder{}
	s, logs := startServer(t, control.Options{WT: rec.wt}, rec)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return &peers{t: t, s: s, logs: logs, rec: rec, bin: bin, dir: t.TempDir()}
}

// files are the per-client paths: outcome, PID and release files.
type files struct{ out, pid, release string }

func (p *peers) files() files {
	p.n++
	base := filepath.Join(p.dir, strconv.Itoa(p.n))
	return files{out: base + ".out", pid: base + ".pid", release: base + ".release"}
}

func (p *peers) env(f files, op, event string, release bool, extra ...string) []string {
	env := []string{"PATH=/usr/bin:/bin", clientEnv + "=1", "BIN=" + p.bin, "SOCK=" + p.s.Path(),
		"OP=" + op, "EVENT=" + event, "OUT=" + f.out, "PID_FILE=" + f.pid}
	if release {
		env = append(env, "RELEASE="+f.release)
	}
	return append(env, extra...)
}

func (p *peers) readPID(f files) int {
	p.t.Helper()
	var pid int
	waitFor(p.t, "the client's PID", func() bool {
		b, err := os.ReadFile(f.pid)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(string(b))
		return err == nil
	})
	return pid
}

func (p *peers) outcome(f files) outcome {
	p.t.Helper()
	var o outcome
	waitFor(p.t, "the client's outcome", func() bool {
		b, err := os.ReadFile(f.out)
		return err == nil && json.Unmarshal(b, &o) == nil
	})
	return o
}

// refused checks that the client was refused for reason before any
// handler ran.
func (p *peers) refused(f files, o outcome, reason string) {
	p.t.Helper()
	if o.Reply.OK || o.Reply.Error != control.CodeRefused || o.Err == "" {
		p.t.Fatalf("outcome %+v; want refused", o)
	}
	if events, stops, tickets := p.rec.counts(); events != 1 || stops != 0 || tickets != 0 {
		p.t.Fatalf("handlers ran for a refused peer: %d notifications, %d stops, %d tickets", events, stops, tickets)
	}
	want := fmt.Sprintf("peer=%d reason=%s", p.readPID(f), reason)
	if !strings.Contains(p.logs.String(), want) {
		p.t.Fatalf("log %q lacks %q", p.logs.String(), want)
	}
}

// The guard test of design「数据模型」: processes of a managed executor tree,
// including a sandboxed child and a grandchild that left the process group
// and was adopted by launchd, are refused whatever they ask; a process
// outside it, standing in for the IDE hook, gets an ide-notify through.
func TestPeerChecks(t *testing.T) {
	p := newPeers(t)

	t.Run("unmanaged process sends ide-notify", func(t *testing.T) {
		p.t = t
		f := p.files()
		event := `{"hook_event_name":"Stop","session_id":"sess_synthetic"}`
		cmd := exec.Command(p.bin)
		cmd.Env = p.env(f, control.OpIDENotify, event, false)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("client: %v: %s", err, out)
		}
		if o := p.outcome(f); !o.Reply.OK || o.Err != "" {
			t.Fatalf("outcome %+v; want ok", o)
		}
		p.rec.mu.Lock()
		got := p.rec.events
		p.rec.mu.Unlock()
		if len(got) != 1 || string(got[0]) != event {
			t.Fatalf("notifications %q; want one %q", got, event)
		}
	})

	t.Run("executor process", func(t *testing.T) {
		p.t = t
		f := p.files()
		cmd := exec.Command(p.bin)
		cmd.Env = p.env(f, control.OpStop, "", false)
		g, err := proc.Start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		o := p.outcome(f)
		if exit := g.Wait(); !exit.Clean() {
			t.Fatalf("survivors %v", exit.Survivors)
		}
		p.refused(f, o, "managed")
	})

	t.Run("executor's child", func(t *testing.T) {
		p.t = t
		f := p.files()
		// "; exit $?" keeps the shell as the parent instead of exec'ing.
		cmd := exec.Command("/bin/sh", "-c", `"$BIN"; exit $?`)
		cmd.Env = p.env(f, control.OpTicket, "", false)
		g, err := proc.Start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		o := p.outcome(f)
		g.Wait()
		p.refused(f, o, "managed")
	})

	t.Run("executor's sandboxed child", func(t *testing.T) {
		p.t = t
		f := p.files()
		cmd := exec.Command("/bin/sh", "-c", `/usr/bin/sandbox-exec -p '(version 1)(allow default)' "$BIN"; exit $?`)
		cmd.Env = p.env(f, control.OpIDENotify, "forged", false)
		g, err := proc.Start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		o := p.outcome(f)
		g.Wait()
		p.refused(f, o, "managed")
	})

	t.Run("grandchild that left the process group", func(t *testing.T) {
		p.t = t
		f := p.files()
		releaseParent := f.release + "-parent"
		script := `/usr/bin/perl -e 'if (fork() == 0) { setpgrp(0, 0); exec { $ENV{BIN} } $ENV{BIN}; exit 1 }
until (-e $ENV{RELEASE_PARENT}) { select(undef, undef, undef, 0.05) }'
while :; do sleep 0.1; done`
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.Env = p.env(f, control.OpIDENotify, "forged", true, "RELEASE_PARENT="+releaseParent)
		g, err := proc.Start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		defer g.Stop(proc.Grace)
		grandchild := p.readPID(f)
		// Let the tracker (300 ms scans) record it while its parent lives.
		waitFor(t, "the tracker to record the grandchild", func() bool { return g.Recorded(grandchild) })
		if err := os.WriteFile(releaseParent, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "launchd to adopt the grandchild", func() bool {
			chain, err := proc.ParentChain(grandchild)
			return err == nil && chain[0].PPID == 1
		})
		// Precondition: only the tracker's record links it to the executor.
		if chain, _ := proc.ParentChain(grandchild); chain[0].PGID == g.Pid() {
			t.Fatalf("grandchild still in the executor's group: %+v", chain[0])
		}
		if m, err := proc.Managed(grandchild); err != nil || !m {
			t.Fatalf("precondition: proc.Managed(grandchild) = %v, %v", m, err)
		}
		if err := os.WriteFile(f.release, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		p.refused(f, p.outcome(f), "managed")
	})

	t.Run("executor process runs agentrelay wt", func(t *testing.T) {
		p.t = t
		f := p.files()
		cmd := exec.Command(p.bin)
		cmd.Env = p.env(f, control.OpWT, `{"cmd":"sites"}`, false)
		g, err := proc.Start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		o := p.outcome(f)
		g.Wait()
		p.rec.mu.Lock()
		got := append([]string(nil), p.rec.wts...)
		p.rec.mu.Unlock()
		if !o.Reply.OK || string(o.Reply.WT) != `{"code":0}` || len(got) != 1 || got[0] != `task {"cmd":"sites"}` {
			t.Fatalf("outcome %+v, wt calls %q", o, got)
		}
	})

	t.Run("sandboxed process outside executors", func(t *testing.T) {
		p.t = t
		f := p.files()
		cmd := exec.Command("/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)", p.bin)
		cmd.Env = p.env(f, control.OpTicket, "", false)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("client: %v: %s", err, out)
		}
		p.refused(f, p.outcome(f), "sandboxed")
	})
}
