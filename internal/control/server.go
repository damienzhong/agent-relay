package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"agentrelay/internal/guard"
	"agentrelay/internal/proc"
)

// Options configure a Server. A nil handler answers CodeUnavailable.
type Options struct {
	// Version is what ping reports.
	Version string
	// State reports the background's state (State… constants); nil means
	// StateRunning. While it is StateStopping, ticket is refused.
	State func() string
	// Status builds the status reply.
	Status func(ctx context.Context) (Status, error)
	// Ticket issues a one-time setup page ticket (the setup service).
	Ticket func(ctx context.Context) (Ticket, error)
	// Stop starts shutting the background down. It is called after the
	// reply went out and must not block: Close waits for the connection
	// that called it.
	Stop func()
	// IDENotify takes the hook input of an IDE notification.
	IDENotify func(ctx context.Context, event []byte, truncated bool) error
	// GUI is the queue of requests for the GUI process.
	GUI *GUIQueue
	// WT runs `agentrelay wt` for peer (internal/wt asks about a write in
	// the task's chat for a phone task, on this Mac otherwise).
	WT func(ctx context.Context, req json.RawMessage, peer Peer) (json.RawMessage, error)
	// Log receives one redacted line per refused or failed call: the peer
	// PID and a reason code, never request contents. Nil discards them.
	Log func(line string)
}

// Server is the control.sock service.
type Server struct {
	path string
	opts Options
	ln   *net.UnixListener

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	sem    chan struct{}

	mu     sync.Mutex
	closed bool
}

const (
	// maxConns bounds the connections handled at once (a gui-next holds
	// one for up to MaxGUIWait); more are closed unanswered.
	maxConns = 64
	// requestTimeout bounds reading the request and writing the reply.
	requestTimeout = 10 * time.Second
	// handlerTimeout bounds status, ticket and ide-notify handlers.
	handlerTimeout = 10 * time.Second
)

// Listen creates the socket at path, readable and writable only by the
// current user, and starts serving. A stale socket file at path (nobody
// accepts on it) is replaced; a live one or anything else there is an
// error. The caller holds the single-instance lock and has made the
// directory private (0700).
func Listen(path string, opts Options) (*Server, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("control: socket path %q is not absolute", path)
	}
	if len(path) > maxPath {
		return nil, fmt.Errorf("control: socket path is %d bytes, longer than %d", len(path), maxPath)
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("control: %s exists and is not a socket", path)
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, fmt.Errorf("control: another server listens on %s", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("control: remove stale socket: %w", err)
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("control: listen: %w", err)
	}
	ln.SetUnlinkOnClose(true)
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, fmt.Errorf("control: socket permissions: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{path: path, opts: opts, ln: ln, ctx: ctx, cancel: cancel, sem: make(chan struct{}, maxConns)}
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

// Path is the socket path.
func (s *Server) Path() string { return s.path }

// Close stops accepting, ends the long polls, waits for the connections
// being answered and removes the socket file.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	err := s.ln.Close()
	s.cancel()
	s.wg.Wait()
	return err
}

func (s *Server) serve() {
	defer s.wg.Done()
	for {
		c, err := s.ln.AcceptUnix()
		if err != nil {
			if s.ctx.Err() != nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		select {
		case s.sem <- struct{}{}:
		default:
			c.Close()
			s.logf("control: refused reason=busy")
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { <-s.sem }()
			s.handle(c)
		}()
	}
}

func (s *Server) logf(format string, args ...any) {
	if s.opts.Log != nil {
		s.opts.Log(fmt.Sprintf(format, args...))
	}
}

func (s *Server) state() string {
	if s.opts.State == nil {
		return StateRunning
	}
	return s.opts.State()
}

// checkPeer returns "" when pid may use the socket, otherwise a reason
// code. Errors refuse: a peer that cannot be placed is not answered.
func checkPeer(pid int) string {
	managed, err := proc.Managed(pid)
	if err != nil {
		return "managed_unknown"
	}
	if managed {
		return "managed"
	}
	// Everything the AI runs is inside the executor's sandbox, including
	// a descendant the tracker never saw (it left the process group and
	// lost its parent between two scans, see proc.Managed). No legitimate
	// client runs sandboxed.
	boxed, err := guard.Sandboxed(pid)
	if err != nil {
		return "sandbox_unknown"
	}
	if boxed {
		return "sandboxed"
	}
	return ""
}

var refusals = map[string]string{
	"managed":   "AgentRelay 任务里的进程不能使用 control.sock",
	"sandboxed": "沙箱里的进程不能使用 control.sock",
}

func refusedReply(reason string) Reply {
	msg, ok := refusals[reason]
	if !ok {
		msg = "认不出连接的进程，已拒绝"
	}
	return Reply{Error: CodeRefused, Message: msg}
}

func (s *Server) handle(c *net.UnixConn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(requestTimeout))
	pid, err := peerPID(c)
	if err != nil {
		s.logf("control: refused reason=no_peer_pid")
		s.send(c, refusedReply("no_peer_pid"))
		return
	}
	reason := checkPeer(pid)
	if reason != "" && reason != "managed" {
		s.logf("control: refused peer=%d reason=%s", pid, reason)
		s.send(c, refusedReply(reason))
		return
	}
	var req Request
	line, err := readLine(bufio.NewReader(c), MaxRequest)
	if err == nil {
		err = json.Unmarshal(line, &req)
	}
	switch {
	case reason == "managed" && (err != nil || req.Op != OpWT):
		// A phone task's process may run `agentrelay wt`, nothing else.
		s.logf("control: refused peer=%d reason=%s", pid, reason)
		s.send(c, refusedReply(reason))
		return
	case err != nil:
		s.logf("control: peer=%d reason=bad_request", pid)
		s.send(c, Reply{Error: CodeBadRequest, Message: "请求格式不对"})
		return
	}
	if req.Op == OpWT {
		s.wt(c, Peer{PID: pid, Task: reason == "managed"}, req)
		return
	}
	s.dispatch(c, pid, req)
}

// Peer is the process on the other end of an `agentrelay wt` call: PID
// (LOCAL_PEERPID) and whether it is in a phone task's process tree.
type Peer struct {
	PID  int
	Task bool
}

// wt runs one `agentrelay wt` command, with time for the owner's answer
// to a write and the page loads.
func (s *Server) wt(c *net.UnixConn, peer Peer, req Request) {
	if s.opts.WT == nil {
		s.send(c, unavailable())
		return
	}
	_ = c.SetDeadline(time.Now().Add(MaxWTWait + requestTimeout))
	ctx, cancel := context.WithTimeout(s.ctx, MaxWTWait)
	defer cancel()
	out, err := s.opts.WT(ctx, req.WT, peer)
	if err != nil {
		s.logf("control: peer=%d op=wt reason=failed", peer.PID)
		s.send(c, failed(err))
		return
	}
	s.send(c, Reply{OK: true, WT: out})
}

func (s *Server) handlerCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(s.ctx, handlerTimeout)
}

func unavailable() Reply {
	return Reply{Error: CodeUnavailable, Message: "后台现在不提供这项操作"}
}

func failed(err error) Reply {
	return Reply{Error: CodeFailed, Message: err.Error()}
}

func (s *Server) dispatch(c *net.UnixConn, pid int, req Request) {
	switch req.Op {
	case OpPing:
		s.send(c, Reply{OK: true, PID: os.Getpid(), Version: s.opts.Version, State: s.state()})

	case OpStatus:
		if s.opts.Status == nil {
			s.send(c, unavailable())
			return
		}
		ctx, cancel := s.handlerCtx()
		defer cancel()
		st, err := s.opts.Status(ctx)
		if err != nil {
			s.logf("control: peer=%d op=status reason=failed", pid)
			s.send(c, failed(err))
			return
		}
		s.send(c, Reply{OK: true, Status: &st})

	case OpTicket:
		switch {
		case s.state() == StateStopping:
			s.send(c, Reply{Error: CodeStopping, Message: "后台正在停止"})
			return
		case s.opts.Ticket == nil:
			s.send(c, unavailable())
			return
		}
		ctx, cancel := s.handlerCtx()
		defer cancel()
		t, err := s.opts.Ticket(ctx)
		var url string
		if err == nil {
			url, err = t.URL()
		}
		if err != nil {
			s.logf("control: peer=%d op=ticket reason=failed", pid)
			s.send(c, failed(err))
			return
		}
		s.send(c, Reply{OK: true, URL: url})

	case OpStop:
		if s.opts.Stop == nil {
			s.send(c, unavailable())
			return
		}
		s.logf("control: stop requested by peer=%d", pid)
		s.send(c, Reply{OK: true, PID: os.Getpid(), State: StateStopping})
		s.opts.Stop()

	case OpIDENotify:
		if s.opts.IDENotify == nil {
			s.send(c, unavailable())
			return
		}
		ctx, cancel := s.handlerCtx()
		defer cancel()
		if err := s.opts.IDENotify(ctx, req.Event, req.Truncated); err != nil {
			s.logf("control: peer=%d op=ide-notify reason=failed", pid)
			s.send(c, failed(err))
			return
		}
		s.send(c, Reply{OK: true})

	case OpGUINext:
		if s.opts.GUI == nil {
			s.send(c, unavailable())
			return
		}
		wait := min(max(time.Duration(req.WaitMS)*time.Millisecond, 0), MaxGUIWait)
		_ = c.SetDeadline(time.Now().Add(wait + requestTimeout))
		ctx, cancel := context.WithTimeout(s.ctx, wait)
		r, err := s.opts.GUI.Next(ctx)
		cancel()
		if err != nil {
			s.send(c, Reply{Error: CodeStopping, Message: "后台正在停止"})
			return
		}
		if !s.send(c, Reply{OK: true, Request: r}) && r != nil {
			s.opts.GUI.Return(r.ID)
		}

	case OpGUIResult:
		switch {
		case s.opts.GUI == nil:
			s.send(c, unavailable())
			return
		case req.ID == "" || (req.Error == "" && len(req.Result) == 0):
			s.send(c, Reply{Error: CodeBadRequest, Message: "gui-result 要有 id，以及 result 或 error"})
			return
		}
		if err := s.opts.GUI.Complete(req.ID, req.Result, req.Error, req.Message); err != nil {
			s.send(c, Reply{Error: CodeUnknownRequest, Message: "这个请求已经结束或不存在"})
			return
		}
		s.send(c, Reply{OK: true})

	default:
		s.logf("control: peer=%d reason=unknown_op", pid)
		s.send(c, Reply{Error: CodeUnknownOp, Message: "不认识的操作"})
	}
}

func (s *Server) send(c *net.UnixConn, r Reply) bool {
	b, err := json.Marshal(r)
	if err != nil {
		return false
	}
	_, err = c.Write(append(b, '\n'))
	return err == nil
}

var errTooLong = errors.New("control: line too long")

// readLine reads one line of at most max bytes; a last line without a
// newline counts.
func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > max+1 {
			return nil, errTooLong
		}
		switch {
		case err == nil:
			return bytes.TrimSuffix(buf, []byte("\n")), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(buf) > 0:
			return buf, nil
		default:
			return nil, err
		}
	}
}
