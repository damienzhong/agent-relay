package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"agentrelay/internal/control"
)

// The empty components the background runs with until the real ones are
// assembled (tasks 11, 15–19).

type idleScheduler struct{}

func (idleScheduler) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}
func (idleScheduler) StopIntake()                                   {}
func (idleScheduler) Shutdown(context.Context) error                { return nil }
func (idleScheduler) Tasks(context.Context) ([]control.Task, error) { return nil, nil }

type idleChannels struct{}

func (idleChannels) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}
func (idleChannels) Lines(context.Context) ([]control.Line, error) { return nil, nil }

type idleOps struct{}

func (idleOps) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

func logIDENotify(l *log.Logger) func(context.Context, []byte, bool) error {
	return func(_ context.Context, event []byte, truncated bool) error {
		l.Printf("ide-notify: %d bytes (truncated %v), no handler yet", len(event), truncated)
		return nil
	}
}

// placeholderSetup stands in for the setup page (task 15): it listens on
// 127.0.0.1 with a port the system picks, answers every request with 503
// and a line saying the page is not built yet, and issues random tickets
// that nothing checks, so `agentrelay setup` and the GUI have an address
// to open.
type placeholderSetup struct {
	mu    sync.Mutex
	port  int
	ready chan struct{}
	once  sync.Once
}

func newPlaceholderSetup() *placeholderSetup {
	return &placeholderSetup{ready: make(chan struct{})}
}

func (p *placeholderSetup) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, "AgentRelay 的引导页还没有完成。\n")
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	p.mu.Lock()
	p.port = ln.Addr().(*net.TCPAddr).Port
	p.mu.Unlock()
	p.once.Do(func() { close(p.ready) })
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	defer stop()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (p *placeholderSetup) Ticket(ctx context.Context) (control.Ticket, error) {
	select {
	case <-p.ready:
	case <-ctx.Done():
		return control.Ticket{}, errors.New("引导页还没有启动")
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return control.Ticket{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return control.Ticket{Port: p.port, Value: base64.RawURLEncoding.EncodeToString(b)}, nil
}
