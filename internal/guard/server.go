package guard

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/proc"
)

// Process identifies the kiro-cli process of a run: its PID and the start
// time ps reports (proc.Group.StartedAt), so a reused PID never matches.
type Process struct {
	PID   int
	Start time.Time
}

// Run is a run whose hook calls the service answers.
type Run struct {
	Task int64
	// Key is the run's AGENTRELAY_RUN value.
	Key string
	// Process is the run's kiro-cli. A peer is only answered when it is
	// among the peer's ancestors.
	Process Process
	// Judge decides each hook call (the run's Callbacks.Judge, wrapped by
	// the executor). Its context is cancelled when Context is, when the
	// hook's deadline passes or when the service closes.
	Judge func(ctx context.Context, req executor.ActionRequest) executor.Judgement
	// Context is the run's context; nil means context.Background().
	Context context.Context
}

// Options configure a Server.
type Options struct {
	// Executable is the app's agentrelay at its actual location. Peers must
	// run this file (compared with os.SameFile after resolving symlinks).
	Executable string
	// Log receives one redacted line per refused or failed call: reason
	// codes, task and run keys, never hook input. Nil discards them.
	Log func(line string)
}

// Server is the guard.sock service.
type Server struct {
	path string
	exe  string
	log  func(string)
	ln   *net.UnixListener

	// Tests replace these to exercise the checks without real processes.
	procPath  func(pid int) (string, error)
	sandboxed func(pid int) (bool, error)
	chain     func(pid int) ([]proc.Process, error)

	mu     sync.Mutex
	runs   map[string]*Run
	closed bool
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	sem    chan struct{}
}

// maxConns bounds the calls handled at once; more are closed unanswered,
// which the hook takes as a block.
const maxConns = 256

// Listen creates the socket at path, readable and writable only by the
// current user, and starts serving. A stale socket file at path is
// replaced; anything else there is an error. The directory should be the
// application data directory (0700).
func Listen(path string, opts Options) (*Server, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("guard: socket path %q is not absolute", path)
	}
	if opts.Executable == "" {
		return nil, errors.New("guard: Options.Executable is required")
	}
	exe, err := filepath.EvalSymlinks(opts.Executable)
	if err != nil {
		return nil, fmt.Errorf("guard: executable: %w", err)
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("guard: %s exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("guard: remove stale socket: %w", err)
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("guard: listen: %w", err)
	}
	ln.SetUnlinkOnClose(true)
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, fmt.Errorf("guard: socket permissions: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		path: path, exe: exe, log: opts.Log, ln: ln,
		procPath: ProcPath, sandboxed: Sandboxed, chain: proc.ParentChain,
		runs: map[string]*Run{}, ctx: ctx, cancel: cancel,
		sem: make(chan struct{}, maxConns),
	}
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

// Path is the socket path, the AGENTRELAY_SOCKET of runs.
func (s *Server) Path() string { return s.path }

// Executable is the resolved path peers must run, the program the hook
// command in the agent configuration names.
func (s *Server) Executable() string { return s.exe }

// Close stops accepting, cancels the judges in progress, waits for the
// calls being answered and removes the socket file.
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

// Register makes the service answer hook calls whose AGENTRELAY_RUN is
// r.Key. Call it after the kiro-cli process exists and before it gets its
// prompt; call the returned function after the process and its
// descendants are gone.
func (s *Server) Register(r Run) (unregister func(), err error) {
	if r.Key == "" || r.Judge == nil || r.Process.PID <= 0 || r.Process.Start.IsZero() {
		return nil, errors.New("guard: Run needs Key, Judge and Process")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("guard: server closed")
	}
	if _, ok := s.runs[r.Key]; ok {
		return nil, fmt.Errorf("guard: run %s already registered", safeKey(r.Key))
	}
	reg := r
	s.runs[r.Key] = &reg
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.runs[r.Key] == &reg {
			delete(s.runs, r.Key)
		}
	}, nil
}

func (s *Server) lookup(key string) *Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[key]
}

func (s *Server) serve() {
	defer s.wg.Done()
	for {
		c, err := s.ln.AcceptUnix()
		if err != nil {
			if s.ctx.Err() != nil {
				return
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		select {
		case s.sem <- struct{}{}:
		default:
			c.Close()
			s.logf("guard: refused reason=busy")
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
	if s.log != nil {
		s.log(fmt.Sprintf(format, args...))
	}
}

var safeKeyRE = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// safeKey makes a client-supplied key fit for a log line.
func safeKey(k string) string {
	k = safeKeyRE.ReplaceAllString(k, "?")
	if len(k) > 64 {
		k = k[:64]
	}
	return k
}

func (s *Server) handle(c *net.UnixConn) {
	defer c.Close()
	start := time.Now()
	_ = c.SetDeadline(start.Add(normalTimeout))
	pid, err := peerPID(c)
	if err != nil {
		s.logf("guard: refused reason=no_peer_pid")
		s.send(c, blockReply(msgRefused))
		return
	}
	var req request
	line, err := readLine(bufio.NewReader(c), MaxInput+4096)
	if err == nil {
		err = json.Unmarshal(line, &req)
	}
	if err != nil {
		s.logf("guard: refused peer=%d reason=bad_request", pid)
		s.send(c, blockReply(msgBroken))
		return
	}
	run := s.lookup(req.Run)
	if run == nil {
		s.logf("guard: refused peer=%d task=%s run=%s reason=unknown_run", pid, safeKey(req.Task), safeKey(req.Run))
		s.send(c, blockReply(msgRefused))
		return
	}
	if req.Task != strconv.FormatInt(run.Task, 10) {
		s.logf("guard: refused peer=%d task=%s run=%s reason=task_mismatch", pid, safeKey(req.Task), safeKey(req.Run))
		s.send(c, blockReply(msgRefused))
		return
	}
	if reason := s.verifyPeer(pid, run.Process); reason != "" {
		s.logf("guard: refused peer=%d task=%s run=%s reason=%s", pid, safeKey(req.Task), safeKey(req.Run), reason)
		s.send(c, blockReply(msgRefused))
		return
	}
	var in HookInput
	if err := json.Unmarshal(req.Input, &in); err != nil || in.HookEventName != "PreToolUse" {
		s.logf("guard: blocked task=%s run=%s reason=bad_input", safeKey(req.Task), safeKey(req.Run))
		s.send(c, blockReply(msgNoInput))
		return
	}
	if keys, ok := UnknownInput(in); ok {
		// A tool AgentRelay knows sent input it does not recognise (a newer
		// kiro-cli): it is graded 无法判定. Only the key names are logged.
		s.logf("guard: tool=%s input keys not understood: %s", safeKey(in.ToolName), strings.Join(keys, ","))
	}
	j, ok := s.judge(c, run, ActionRequest(in), start)
	if !ok {
		s.logf("guard: blocked task=%s run=%s reason=judge_timeout", safeKey(req.Task), safeKey(req.Run))
		s.send(c, blockReply(msgTimeout))
		return
	}
	s.send(c, verdictReply(j))
}

// verifyPeer returns "" when pid is AgentRelay's executable, outside any
// sandbox, with want among its ancestors; otherwise a reason code.
func (s *Server) verifyPeer(pid int, want Process) string {
	path, err := s.procPath(pid)
	if err != nil {
		return "no_executable"
	}
	if !s.sameExecutable(path) {
		return "executable"
	}
	boxed, err := s.sandboxed(pid)
	if err != nil {
		return "sandbox_unknown"
	}
	if boxed {
		return "sandboxed"
	}
	chain, err := s.chain(pid)
	if err != nil {
		return "no_parent_chain"
	}
	// The chain starts with the peer itself: a shell that execs the hook
	// command keeps its PID and start time, which the self-check relies on.
	// kiro-cli itself never passes the executable check above.
	for _, p := range chain {
		if p.PID == want.PID && p.Start.Equal(want.Start) {
			return ""
		}
	}
	return "not_under_run"
}

func (s *Server) sameExecutable(path string) bool {
	if path == s.exe {
		return true
	}
	a, err1 := os.Stat(path)
	b, err2 := os.Stat(s.exe)
	return err1 == nil && err2 == nil && os.SameFile(a, b)
}

// judge runs the run's Judge and waits for it until the hook's deadline,
// extended to ProxyTimeout when the judge calls ExtendDeadline. It reports
// false when the judge did not answer in time.
func (s *Server) judge(c *net.UnixConn, run *Run, ar executor.ActionRequest, start time.Time) (executor.Judgement, bool) {
	parent := run.Context
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	ext := &extension{ch: make(chan struct{})}
	ctx = context.WithValue(ctx, deadlineKey{}, ext)

	done := make(chan executor.Judgement, 1)
	go func() { done <- run.Judge(ctx, ar) }()
	timer := time.NewTimer(time.Until(start.Add(normalTimeout - serverMargin)))
	defer timer.Stop()
	extend := ext.ch
	for {
		select {
		case j := <-done:
			return j, true
		case <-extend:
			extend = nil
			_ = c.SetDeadline(start.Add(proxyTimeout))
			if !s.send(c, reply{Wait: true}) {
				return executor.Judgement{}, false
			}
			timer.Reset(time.Until(start.Add(proxyTimeout - serverMargin)))
		case <-timer.C:
			return executor.Judgement{}, false
		}
	}
}

func blockReply(msg string) reply {
	code := ExitBlock
	return reply{Exit: &code, Stderr: msg}
}

// verdictReply turns a judgement into the hook's exit code and stderr.
func verdictReply(j executor.Judgement) reply {
	switch {
	case j.Verdict == executor.Accept:
		code := ExitAllow
		return reply{Exit: &code}
	case j.Message != "":
		return blockReply(j.Message)
	case j.Verdict == executor.Cancel:
		return blockReply(defaultCancel)
	case j.Paused:
		return blockReply(defaultPaused)
	default:
		return blockReply(defaultDecline)
	}
}

func (s *Server) send(c *net.UnixConn, r reply) bool {
	b, err := json.Marshal(r)
	if err != nil {
		return false
	}
	_, err = c.Write(append(b, '\n'))
	return err == nil
}
