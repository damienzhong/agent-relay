package control_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/control"
)

// clientEnv makes the test binary act as a control.sock client in a real
// process: it writes its PID to PID_FILE, waits for RELEASE when set, sends
// one request (OP, EVENT) to SOCK and writes the outcome to OUT.
const clientEnv = "AGENTRELAY_CONTROLTEST_CLIENT"

func TestMain(m *testing.M) {
	if os.Getenv(clientEnv) == "1" {
		os.Exit(clientMain())
	}
	os.Exit(m.Run())
}

type outcome struct {
	Reply control.Reply `json:"reply"`
	Err   string        `json:"err"`
}

func clientMain() int {
	if p := os.Getenv("PID_FILE"); p != "" {
		if err := os.WriteFile(p, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			return 3
		}
	}
	if r := os.Getenv("RELEASE"); r != "" {
		deadline := time.Now().Add(60 * time.Second)
		for {
			if _, err := os.Stat(r); err == nil {
				break
			}
			if time.Now().After(deadline) {
				return 4
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	req := control.Request{Op: os.Getenv("OP"), Event: []byte(os.Getenv("EVENT"))}
	if req.Op == control.OpWT {
		req.Event, req.WT = nil, json.RawMessage(os.Getenv("EVENT"))
	}
	reply, err := control.Call(context.Background(), os.Getenv("SOCK"), req)
	out := outcome{Reply: reply}
	if err != nil {
		out.Err = err.Error()
	}
	b, _ := json.Marshal(out)
	if err := os.WriteFile(os.Getenv("OUT"), b, 0o600); err != nil {
		return 5
	}
	return 0
}

// shortDir is a fresh directory with a short path: socket paths are
// limited to 104 bytes and t.TempDir() paths can be longer.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ctl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

type logBuf struct {
	mu    sync.Mutex
	lines []string
}

func (b *logBuf) add(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, line)
}

func (b *logBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.lines, "\n")
}

// recorder is a server whose handlers record what reached them.
type recorder struct {
	mu      sync.Mutex
	events  [][]byte
	stops   int
	tickets int
	wts     []string // "task <request>" or "owner <request>"
}

func (r *recorder) wt(_ context.Context, req json.RawMessage, peer control.Peer) (json.RawMessage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	who := "owner"
	if peer.Task {
		who = "task"
	}
	r.wts = append(r.wts, who+" "+string(req))
	return json.RawMessage(`{"code":0}`), nil
}

func (r *recorder) notify(_ context.Context, event []byte, _ bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, append([]byte(nil), event...))
	return nil
}

func (r *recorder) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stops++
}

func (r *recorder) ticket(context.Context) (control.Ticket, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tickets++
	return control.Ticket{Port: 40123, Value: "tkt_0123456789abcdef"}, nil
}

func (r *recorder) counts() (events, stops, tickets int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events), r.stops, r.tickets
}

// startServer serves control.sock in a short directory with opts; nil
// handlers are filled from rec.
func startServer(t *testing.T, opts control.Options, rec *recorder) (*control.Server, *logBuf) {
	t.Helper()
	logs := &logBuf{}
	if opts.Log == nil {
		opts.Log = logs.add
	}
	if rec != nil {
		if opts.IDENotify == nil {
			opts.IDENotify = rec.notify
		}
		if opts.Stop == nil {
			opts.Stop = rec.stop
		}
		if opts.Ticket == nil {
			opts.Ticket = rec.ticket
		}
	}
	s, err := control.Listen(filepath.Join(shortDir(t), "control.sock"), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, logs
}

func call(t *testing.T, path string, req control.Request) (control.Reply, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return control.Call(ctx, path, req)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
