package setup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"agentrelay/internal/executor/codexapp"
)

// loginTimeout ends a login process the owner never finishes in the
// browser.
const loginTimeout = 15 * time.Minute

// loginProc is the official `kiro-cli login`, `codex login` or `claude auth
// login` running in a
// pseudo-terminal (design 第 3 步; task-1-v4 P2: kiro-cli asks nothing in
// the terminal and opens the browser itself). Its output is kept only for
// the running state and never logged: it may contain a login URL.
type loginProc struct {
	exec    string
	cmd     *exec.Cmd
	control *os.File
	started time.Time
	done    chan struct{}

	mu   sync.Mutex
	exit int // -1 while running or when killed
	tail []byte
}

func (p *loginProc) running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *loginProc) exitCode() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exit
}

// stop ends the login's session: SIGTERM to its process group, SIGKILL 2
// seconds later.
func (p *loginProc) stop() {
	if !p.running() {
		return
	}
	pid := p.cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

// StartLogin runs `<cli> login` in a pseudo-terminal unless one is already
// running for exec. It returns as soon as the process started; the owner
// logs in in the browser and comes back to 「我已登录，检查一下」.
func (s *Service) StartLogin(ex, real string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.logins[ex]; p != nil && p.running() {
		return nil
	}
	control, term, err := openPTY()
	if err != nil {
		return err
	}
	args := []string{"login"}
	switch ex {
	case Claude:
		args = []string{"auth", "login"}
	case Codex:
		real = codexapp.Current(real)
	}
	cmd := newLoginCmd(real, args, s.cfg.Home, s.envFor(ex), term)
	if err := cmd.Start(); err != nil {
		control.Close()
		term.Close()
		return err
	}
	term.Close()
	p := &loginProc{exec: ex, cmd: cmd, control: control, started: s.now(), done: make(chan struct{}), exit: -1}
	s.logins[ex] = p
	s.wg.Add(2)
	go func() { // the terminal: keep the tail, until the process is gone
		defer s.wg.Done()
		buf := make([]byte, 4096)
		for {
			n, err := control.Read(buf)
			if n > 0 {
				p.mu.Lock()
				p.tail = append(p.tail, buf[:n]...)
				if len(p.tail) > 4096 {
					p.tail = p.tail[len(p.tail)-4096:]
				}
				p.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer s.wg.Done()
		timer := time.NewTimer(loginTimeout)
		defer timer.Stop()
		waited := make(chan struct{})
		go func() {
			err := cmd.Wait()
			p.mu.Lock()
			var ee *exec.ExitError
			if err == nil || errors.As(err, &ee) {
				p.exit = cmd.ProcessState.ExitCode()
			}
			p.mu.Unlock()
			close(waited)
		}()
		select {
		case <-waited:
		case <-timer.C:
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-waited
		case <-s.ctx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			select {
			case <-waited:
			case <-time.After(2 * time.Second):
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				<-waited
			}
		}
		control.Close()
		close(p.done)
		// The official login ends once the browser part is done: check at
		// once, so the page moves on by itself.
		if p.exitCode() == 0 && s.ctx.Err() == nil && s.flow().Executor == p.exec {
			_ = s.Check(stepLogin)
		}
	}()
	return nil
}

func newLoginCmd(real string, args []string, dir string, env []string, term *os.File) *exec.Cmd {
	cmd := exec.Command(real, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = term, term, term
	// A new session with the terminal as its controlling terminal (fd 0
	// in the child); the session leader's PID is the process group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	return cmd
}

// loginState is what the login step shows about the login process.
type loginState struct {
	Running bool `json:"running"`
	Started bool `json:"started"`
	Exit    int  `json:"exit"` // -1 while running
}

func (s *Service) loginState(ex string) loginState {
	s.mu.Lock()
	p := s.logins[ex]
	s.mu.Unlock()
	if p == nil {
		return loginState{Exit: -1}
	}
	return loginState{Running: p.running(), Started: true, Exit: p.exitCode()}
}

// endLogin stops a login process that is no longer needed (the check
// passed).
func (s *Service) endLogin(ex string) {
	s.mu.Lock()
	p := s.logins[ex]
	s.mu.Unlock()
	if p != nil {
		p.stop()
	}
}

// waitLogin waits for the login process of exec to end; tests use it.
func (s *Service) waitLogin(ctx context.Context, ex string) int {
	s.mu.Lock()
	p := s.logins[ex]
	s.mu.Unlock()
	if p == nil {
		return -1
	}
	select {
	case <-p.done:
	case <-ctx.Done():
	}
	return p.exitCode()
}

func (s *Service) anyLoginRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.logins {
		if p.running() {
			return true
		}
	}
	return false
}
