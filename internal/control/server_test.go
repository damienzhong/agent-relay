package control_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentrelay/internal/control"
)

func TestPingTicketStatusStop(t *testing.T) {
	rec := &recorder{}
	state := atomic.Value{}
	state.Store(control.StateRunning)
	s, _ := startServer(t, control.Options{
		Version: "v-test",
		State:   func() string { return state.Load().(string) },
		Status: func(context.Context) (control.Status, error) {
			return control.Status{State: control.StateRunning, Tasks: []control.Task{{Number: 7, State: "running"}}}, nil
		},
	}, rec)

	r, err := call(t, s.Path(), control.Request{Op: control.OpPing})
	if err != nil || r.PID != os.Getpid() || r.Version != "v-test" || r.State != control.StateRunning {
		t.Fatalf("ping = %+v, %v", r, err)
	}
	r, err = call(t, s.Path(), control.Request{Op: control.OpTicket})
	if err != nil || r.URL != "http://127.0.0.1:40123/setup#tkt_0123456789abcdef" {
		t.Fatalf("ticket = %+v, %v", r, err)
	}
	r, err = call(t, s.Path(), control.Request{Op: control.OpStatus})
	if err != nil || r.Status == nil || len(r.Status.Tasks) != 1 || r.Status.Tasks[0].Number != 7 {
		t.Fatalf("status = %+v, %v", r, err)
	}
	r, err = call(t, s.Path(), control.Request{Op: control.OpStop})
	if err != nil || r.PID != os.Getpid() || r.State != control.StateStopping {
		t.Fatalf("stop = %+v, %v", r, err)
	}
	if _, stops, _ := rec.counts(); stops != 1 {
		t.Fatalf("Stop called %d times", stops)
	}
	// While stopping no ticket is issued; ping and status still answer.
	state.Store(control.StateStopping)
	if _, err := call(t, s.Path(), control.Request{Op: control.OpTicket}); !isCode(err, control.CodeStopping) {
		t.Fatalf("ticket while stopping: %v", err)
	}
	if r, err := call(t, s.Path(), control.Request{Op: control.OpPing}); err != nil || r.State != control.StateStopping {
		t.Fatalf("ping while stopping = %+v, %v", r, err)
	}
	if _, _, tickets := rec.counts(); tickets != 1 {
		t.Fatalf("tickets issued: %d", tickets)
	}
}

func isCode(err error, code string) bool {
	var re *control.ReplyError
	return errors.As(err, &re) && re.Code == code
}

func TestMalformedTicketIsNotSent(t *testing.T) {
	for _, tk := range []control.Ticket{
		{Port: 0, Value: "tkt_0123456789abcdef"},
		{Port: 40123, Value: "short"},
		{Port: 40123, Value: "tkt_0123456789abcdef/../x?y#z"},
	} {
		s, _ := startServer(t, control.Options{Ticket: func(context.Context) (control.Ticket, error) { return tk, nil }}, nil)
		if r, err := call(t, s.Path(), control.Request{Op: control.OpTicket}); !isCode(err, control.CodeFailed) || r.URL != "" {
			t.Errorf("ticket %+v: %+v, %v; want failed", tk, r, err)
		}
	}
}

func TestBadRequests(t *testing.T) {
	s, _ := startServer(t, control.Options{}, nil)
	for _, op := range []string{control.OpStatus, control.OpTicket, control.OpStop, control.OpIDENotify, control.OpGUINext, control.OpGUIResult} {
		if _, err := call(t, s.Path(), control.Request{Op: op, ID: "x", Error: "cancelled"}); !isCode(err, control.CodeUnavailable) {
			t.Errorf("%s without a handler: %v; want unavailable", op, err)
		}
	}
	if _, err := call(t, s.Path(), control.Request{Op: "reboot"}); !isCode(err, control.CodeUnknownOp) {
		t.Errorf("unknown op: %v", err)
	}
	for name, line := range map[string]string{"not json": "hello\n", "too long": strings.Repeat("x", control.MaxRequest+10) + "\n"} {
		c, err := net.Dial("unix", s.Path())
		if err != nil {
			t.Fatal(err)
		}
		go c.Write([]byte(line))
		var r control.Reply
		if err := json.NewDecoder(c).Decode(&r); err != nil || r.Error != control.CodeBadRequest {
			t.Errorf("%s: %+v, %v; want bad_request", name, r, err)
		}
		c.Close()
	}
}

func TestSocketFile(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "control.sock")
	// A stale socket left by a crashed background is replaced.
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	ln.Close()
	if _, err := control.Call(context.Background(), path, control.Request{Op: control.OpPing}); !errors.Is(err, control.ErrNotRunning) {
		t.Fatalf("call to a stale socket: %v; want ErrNotRunning", err)
	}
	s, err := control.Listen(path, control.Options{})
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket %v, %v; want a socket with 0600", fi.Mode(), err)
	}
	if _, err := control.Listen(path, control.Options{}); err == nil {
		t.Fatal("second Listen on a live socket succeeded")
	}
	s.Close()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket left after Close: %v", err)
	}
	if _, err := control.Call(context.Background(), path, control.Request{Op: control.OpPing}); !errors.Is(err, control.ErrNotRunning) {
		t.Fatalf("call to a missing socket: %v; want ErrNotRunning", err)
	}
	// A regular file is never replaced; long and relative paths are refused.
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := control.Listen(file, control.Options{}); err == nil {
		t.Fatal("Listen replaced a regular file")
	}
	if b, _ := os.ReadFile(file); string(b) != "keep" {
		t.Fatal("regular file changed")
	}
	if _, err := control.Listen(filepath.Join(dir, strings.Repeat("d", 104)), control.Options{}); err == nil {
		t.Fatal("Listen accepted a path over 103 bytes")
	}
	if _, err := control.Listen("control.sock", control.Options{}); err == nil {
		t.Fatal("Listen accepted a relative path")
	}
}

func TestGUIRoundTrip(t *testing.T) {
	var launches atomic.Int32
	q := control.NewGUIQueue(func() error { launches.Add(1); return nil })
	s, _ := startServer(t, control.Options{GUI: q}, nil)

	type res struct {
		raw json.RawMessage
		err error
	}
	done := make(chan res, 1)
	go func() {
		raw, err := q.Submit(context.Background(), control.GUIPickFolder, control.PickFolderParams{Prompt: "选择工作文件夹"})
		done <- res{raw, err}
	}()
	// Poll only after Submit has run: with no poller yet, it launches the GUI.
	waitFor(t, "the GUI launch", func() bool { return launches.Load() == 1 })
	r, err := call(t, s.Path(), control.Request{Op: control.OpGUINext, WaitMS: 10000})
	if err != nil || r.Request == nil || r.Request.Kind != control.GUIPickFolder {
		t.Fatalf("gui-next = %+v, %v", r, err)
	}
	var params control.PickFolderParams
	if err := json.Unmarshal(r.Request.Params, &params); err != nil || params.Prompt != "选择工作文件夹" {
		t.Fatalf("params %s, %v", r.Request.Params, err)
	}
	// Nobody had polled when the request came, so the GUI was launched.
	if n := launches.Load(); n != 1 {
		t.Fatalf("launches = %d; want 1", n)
	}
	if _, err := call(t, s.Path(), control.Request{Op: control.OpGUIResult, ID: r.Request.ID, Result: json.RawMessage(`{"path":"/Users/someone/proj"}`)}); err != nil {
		t.Fatal(err)
	}
	got := <-done
	var folder control.PickFolderResult
	if got.err != nil || json.Unmarshal(got.raw, &folder) != nil || folder.Path != "/Users/someone/proj" {
		t.Fatalf("Submit = %s, %v", got.raw, got.err)
	}
	// A second answer for the same request is not taken.
	if _, err := call(t, s.Path(), control.Request{Op: control.OpGUIResult, ID: r.Request.ID, Result: json.RawMessage(`{}`)}); !isCode(err, control.CodeUnknownRequest) {
		t.Fatalf("second gui-result: %v", err)
	}

	// With a GUI polling, a request is handed over without a launch, and
	// an error answer reaches Submit as a GUIError.
	polled := make(chan control.Reply, 1)
	go func() {
		r, _ := call(t, s.Path(), control.Request{Op: control.OpGUINext, WaitMS: 10000})
		polled <- r
	}()
	waitFor(t, "the GUI poller to wait", func() bool { return q.Pollers() > 0 })
	go func() {
		raw, err := q.Submit(context.Background(), control.GUIMoveApp, nil)
		done <- res{raw, err}
	}()
	r = <-polled
	if r.Request == nil || r.Request.Kind != control.GUIMoveApp {
		t.Fatalf("second gui-next = %+v", r)
	}
	if _, err := call(t, s.Path(), control.Request{Op: control.OpGUIResult, ID: r.Request.ID, Error: control.GUICancelled, Message: "用户取消"}); err != nil {
		t.Fatal(err)
	}
	got = <-done
	var ge *control.GUIError
	if !errors.As(got.err, &ge) || ge.Code != control.GUICancelled {
		t.Fatalf("Submit = %s, %v; want GUIError cancelled", got.raw, got.err)
	}
	if n := launches.Load(); n != 1 {
		t.Fatalf("launches = %d; want still 1", n)
	}
}

func TestGUIQueueEdges(t *testing.T) {
	t.Run("no GUI: Submit gives up with its context, the request is withdrawn", func(t *testing.T) {
		q := control.NewGUIQueue(nil)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if _, err := q.Submit(ctx, control.GUINotify, control.NotifyParams{Title: "t", Body: "b"}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Submit = %v", err)
		}
		next, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel2()
		if r, err := q.Next(next); r != nil || err != nil {
			t.Fatalf("Next = %+v, %v; want nothing", r, err)
		}
	})
	t.Run("GUI cannot be launched", func(t *testing.T) {
		q := control.NewGUIQueue(func() error { return errors.New("not inside AgentRelay.app") })
		_, err := q.Submit(context.Background(), control.GUIPickFolder, nil)
		var ge *control.GUIError
		if !errors.As(err, &ge) || ge.Code != control.GUIUnavailable {
			t.Fatalf("Submit = %v; want gui_unavailable", err)
		}
	})
	t.Run("a request that could not be handed over is offered again", func(t *testing.T) {
		q := control.NewGUIQueue(nil)
		go q.Submit(context.Background(), control.GUINotify, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		r, err := q.Next(ctx)
		if err != nil || r == nil {
			t.Fatalf("Next = %+v, %v", r, err)
		}
		q.Return(r.ID)
		again, err := q.Next(ctx)
		if err != nil || again == nil || again.ID != r.ID {
			t.Fatalf("Next after Return = %+v, %v; want %s", again, err, r.ID)
		}
	})
	t.Run("Close fails waiting requests and ends polls", func(t *testing.T) {
		q := control.NewGUIQueue(nil)
		s, _ := startServer(t, control.Options{GUI: q}, nil)
		errc := make(chan error, 1)
		go func() { _, err := q.Submit(context.Background(), control.GUINotify, nil); errc <- err }()
		time.Sleep(50 * time.Millisecond)
		q.Close()
		if err := <-errc; !errors.Is(err, control.ErrClosed) {
			t.Fatalf("Submit after Close = %v", err)
		}
		if _, err := call(t, s.Path(), control.Request{Op: control.OpGUINext, WaitMS: 5000}); !isCode(err, control.CodeStopping) {
			t.Fatalf("gui-next after Close: %v", err)
		}
		if _, err := q.Submit(context.Background(), control.GUINotify, nil); !errors.Is(err, control.ErrClosed) {
			t.Fatalf("Submit on a closed queue = %v", err)
		}
	})
	t.Run("server Close ends a long poll", func(t *testing.T) {
		q := control.NewGUIQueue(nil)
		s, err := control.Listen(filepath.Join(shortDir(t), "control.sock"), control.Options{GUI: q})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := control.Call(context.Background(), s.Path(), control.Request{Op: control.OpGUINext, WaitMS: 50000})
			done <- err
		}()
		time.Sleep(200 * time.Millisecond)
		start := time.Now()
		s.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("long poll still open after Close")
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("Close took %s", d)
		}
	})
}
