// Package app assembles the background process (`agentrelay serve`): one
// instance per application data directory, the database, control.sock and
// guard.sock, and the components other tasks build (scheduler, channels,
// setup page, ops), which it starts and stops in order (design「macOS 分发
// 及启动」).
//
// Stopping, on SIGTERM or a control.sock stop: intake stops first, then the
// scheduler cancels and reaps every run, with StopTimeout as the deadline;
// after that the other components stop, then guard.sock, the database and
// finally control.sock, so a client that waits for control.sock to go away
// knows everything else is done.
package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"agentrelay/internal/control"
	"agentrelay/internal/guard"
	"agentrelay/internal/store"
	"agentrelay/internal/team"
)

// Scheduler runs tasks (task 11).
type Scheduler interface {
	// Run takes and runs rounds until ctx is cancelled.
	Run(ctx context.Context) error
	// StopIntake stops starting rounds and returns at once. Messages that
	// arrive afterwards stay queued for the next start.
	StopIntake()
	// Shutdown cancels every active run along the stop path (R5.7), waits
	// until each executor reports its processes reaped, and records the
	// outcome. When ctx ends first it ends the remaining runs forcibly,
	// records them interrupted (replayed at the next start, R7.2) and
	// returns ctx.Err(). Called once, after StopIntake.
	Shutdown(ctx context.Context) error
	// Tasks lists the tasks with a round running, waiting for approval or
	// queued, for status.
	Tasks(ctx context.Context) ([]control.Task, error)
}

// Channels are the IM connections (tasks 16, 17).
type Channels interface {
	// Run keeps the connections up until ctx is cancelled. It runs until
	// the scheduler has shut down, so cards can still be updated.
	Run(ctx context.Context) error
	// Lines lists the configured lines for status.
	Lines(ctx context.Context) ([]control.Line, error)
}

// Setup is the setup page service (task 15).
type Setup interface {
	// Run serves the page on 127.0.0.1 until ctx is cancelled.
	Run(ctx context.Context) error
	// Ticket issues a one-time ticket for the page.
	Ticket(ctx context.Context) (control.Ticket, error)
}

// Ops is the heartbeat, the dependency checks and the daily status
// (task 19).
type Ops interface {
	Run(ctx context.Context) error
}

// Deps are what the background hands to the components it builds.
type Deps struct {
	DataDir string
	// Executable is this agentrelay with symlinks resolved, at the app's
	// actual location: the program of Kiro's hook command and of the IDE
	// hook (ide-notify).
	Executable string
	DB         *sql.DB
	// Guard is guard.sock; executors register their runs with it.
	Guard *guard.Server
	// GUI submits requests to the GUI process (folder panel, moving the
	// app, notifications, login item).
	GUI *control.GUIQueue
	Log *log.Logger
	// Version is this program's (agentrelay version).
	Version string
}

// Components are what Options.Build returns. Nil fields get empty
// implementations: a scheduler and channels with nothing to do, a
// placeholder setup page, an ide-notify handler that only logs.
type Components struct {
	Scheduler Scheduler
	Channels  Channels
	Setup     Setup
	Ops       Ops
	// IDENotify takes ide-notify events (task 18).
	IDENotify func(ctx context.Context, event []byte, truncated bool) error
	// WT runs `agentrelay wt` (internal/wt); nil: not offered.
	WT func(ctx context.Context, req json.RawMessage, peer control.Peer) (json.RawMessage, error)
}

// Options configure Run.
type Options struct {
	// DataDir is the application data directory, absolute.
	DataDir string
	Version string
	// Executable defaults to os.Executable().
	Executable string
	// Build creates the components once the database and guard.sock are
	// up. Nil runs the empty components.
	Build func(Deps) (Components, error)
	// StopTimeout is the scheduler's deadline for reaping runs when
	// stopping; 0 means DefaultStopTimeout.
	StopTimeout time.Duration
	// LaunchGUI starts the GUI process for a GUI request. Nil opens the
	// AgentRelay.app that contains Executable (open -a … --args
	// --gui-requests).
	LaunchGUI func() error
	// Log defaults to discarding.
	Log *log.Logger
	// Ready, when set, is called once everything is up.
	Ready func()
}

const (
	// DefaultStopTimeout leaves room for SIGTERM, proc.Grace (5 s) and
	// SIGKILL per run, and stays below the LaunchAgent's ExitTimeOut (60 s).
	DefaultStopTimeout = 30 * time.Second
	// forceGrace is how much longer than StopTimeout the background waits
	// for a scheduler that ignores its deadline before it exits anyway.
	forceGrace = 2 * time.Second
	// closeTimeout bounds the wait for the other components to return.
	closeTimeout = 5 * time.Second
)

// ErrStopTimeout is returned when runs were still being reaped when the
// deadline passed.
var ErrStopTimeout = errors.New("app: runs not reaped within the stop deadline")

type daemon struct {
	opts      Options
	dataDir   string
	exe       string
	log       *log.Logger
	startedAt time.Time
	state     atomic.Value // string
	comps     atomic.Pointer[Components]
	stopOnce  sync.Once
	stopCh    chan struct{}
	// db is the database, set once it is open: status reads the AI team's
	// dispatches under way from it.
	db atomic.Pointer[sql.DB]
}

// Run runs the background until ctx is cancelled (SIGTERM) or a stop
// arrives on control.sock, then stops it in order. It returns
// *AlreadyRunningError when another background holds the data directory.
func Run(ctx context.Context, opts Options) error {
	if !filepath.IsAbs(opts.DataDir) {
		return fmt.Errorf("app: data directory %q is not absolute", opts.DataDir)
	}
	a := &daemon{opts: opts, dataDir: opts.DataDir, log: opts.Log, startedAt: time.Now(), stopCh: make(chan struct{})}
	if a.log == nil {
		a.log = log.New(io.Discard, "", 0)
	}
	a.state.Store(control.StateStarting)
	if err := prepare(a.dataDir); err != nil {
		return err
	}
	lock, err := acquire(LockPath(a.dataDir))
	if err != nil {
		return err
	}
	// Cleanups run in reverse: control.sock goes just before the lock.
	var cleanups []func()
	defer func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}()
	cleanups = append(cleanups, lock.release)

	if a.exe, err = executable(opts.Executable); err != nil {
		return err
	}
	launch := opts.LaunchGUI
	if launch == nil {
		launch = openApp(a.exe, guiRunning, a.log)
	}
	gui := control.NewGUIQueue(launch)
	csrv, err := control.Listen(ControlSocket(a.dataDir), control.Options{
		Version:   opts.Version,
		State:     a.currentState,
		Status:    a.status,
		Ticket:    a.ticket,
		Stop:      a.requestStop,
		IDENotify: a.ideNotify,
		WT:        a.wt,
		GUI:       gui,
		Log:       func(line string) { a.log.Print(line) },
	})
	if err != nil {
		return err
	}
	cleanups = append(cleanups, func() { csrv.Close() })

	db, err := store.Open(DatabasePath(a.dataDir))
	if err != nil {
		return err
	}
	cleanups = append(cleanups, func() { db.Close() })
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Chmod(DatabasePath(a.dataDir)+suffix, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("app: database permissions: %w", err)
		}
	}
	gsrv, err := guard.Listen(GuardSocket(a.dataDir), guard.Options{Executable: a.exe, Log: func(line string) { a.log.Print(line) }})
	if err != nil {
		return err
	}
	cleanups = append(cleanups, func() { gsrv.Close() })
	cleanups = append(cleanups, gui.Close)

	a.db.Store(db)
	comps := Components{}
	if opts.Build != nil {
		if comps, err = opts.Build(Deps{DataDir: a.dataDir, Executable: a.exe, DB: db, Guard: gsrv, GUI: gui, Log: a.log, Version: opts.Version}); err != nil {
			return fmt.Errorf("app: build components: %w", err)
		}
	}
	fill(&comps, a.log)
	a.comps.Store(&comps)
	return a.serve(ctx, comps)
}

func executable(exe string) (string, error) {
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return "", fmt.Errorf("app: executable: %w", err)
		}
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("app: executable: %w", err)
	}
	return resolved, nil
}

func fill(c *Components, l *log.Logger) {
	if c.Scheduler == nil {
		c.Scheduler = idleScheduler{}
	}
	if c.Channels == nil {
		c.Channels = idleChannels{}
	}
	if c.Setup == nil {
		c.Setup = newPlaceholderSetup()
	}
	if c.Ops == nil {
		c.Ops = idleOps{}
	}
	if c.IDENotify == nil {
		c.IDENotify = logIDENotify(l)
	}
}

// guiProcess is the GUI process's name (CFBundleExecutable).
const guiProcess = "AgentRelayApp"

// guiRunning reports whether the owner has a GUI process running, from any
// copy of the app.
func guiRunning() bool {
	return exec.Command("/usr/bin/pgrep", "-x", "-U", strconv.Itoa(os.Getuid()), guiProcess).Run() == nil
}

// openApp starts the GUI process of the bundle exe lives in, unless one is
// running: that one takes the request once it polls (right after the
// background starts it has not yet), and open -a would only send it a
// reopen event, which the app answers like a double-click by opening the
// setup page: every start opened two tabs.
func openApp(exe string, running func() bool, l *log.Logger) func() error {
	return func() error {
		bundle, ok := AppBundle(exe)
		if !ok {
			return errors.New("agentrelay is not inside AgentRelay.app")
		}
		if running() {
			return nil
		}
		l.Printf("app: starting the GUI process for a request")
		return exec.Command("/usr/bin/open", "-a", bundle, "--args", "--gui-requests").Run()
	}
}

type result struct {
	name string
	err  error
}

func (a *daemon) serve(ctx context.Context, c Components) error {
	compCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan result, 4)
	var wg sync.WaitGroup
	for _, comp := range []struct {
		name string
		run  func(context.Context) error
	}{
		{"setup", c.Setup.Run},
		{"ops", c.Ops.Run},
		{"channels", c.Channels.Run},
		{"scheduler", c.Scheduler.Run},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- result{comp.name, comp.run(compCtx)}
		}()
	}
	a.state.Store(control.StateRunning)
	a.log.Printf("app: running, pid %d, data directory %s", os.Getpid(), a.dataDir)
	if a.opts.Ready != nil {
		a.opts.Ready()
	}

	var failure error
wait:
	for {
		select {
		case <-ctx.Done():
			a.log.Print("app: stopping (signal)")
			break wait
		case <-a.stopCh:
			a.log.Print("app: stopping (control.sock)")
			break wait
		case r := <-results:
			if r.err != nil {
				failure = fmt.Errorf("app: %s: %w", r.name, r.err)
				a.log.Printf("app: stopping: %v", failure)
				break wait
			}
		}
	}

	a.state.Store(control.StateStopping)
	if err := a.shutdownScheduler(c.Scheduler); err != nil && failure == nil {
		failure = err
	}
	cancel()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(closeTimeout):
		a.log.Printf("app: components still running after %s; exiting anyway", closeTimeout)
	}
	a.log.Print("app: stopped")
	return failure
}

// shutdownScheduler stops intake, then has the scheduler cancel and reap
// every run within StopTimeout. A scheduler that overruns its deadline by
// forceGrace is left behind: the process exits and the next start reaps
// what is left (R7.2).
func (a *daemon) shutdownScheduler(s Scheduler) error {
	s.StopIntake()
	timeout := a.opts.StopTimeout
	if timeout <= 0 {
		timeout = DefaultStopTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Shutdown(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			a.log.Printf("app: scheduler shutdown: %v", err)
			if ctx.Err() != nil {
				return ErrStopTimeout
			}
			return fmt.Errorf("app: scheduler shutdown: %w", err)
		}
		return nil
	case <-time.After(timeout + forceGrace):
		a.log.Printf("app: scheduler did not stop within %s; exiting anyway", timeout)
		return ErrStopTimeout
	}
}

func (a *daemon) currentState() string { return a.state.Load().(string) }

func (a *daemon) requestStop() {
	a.stopOnce.Do(func() { close(a.stopCh) })
}

func (a *daemon) status(ctx context.Context) (control.Status, error) {
	st := control.Status{
		PID: os.Getpid(), Version: a.opts.Version, State: a.currentState(), StartedAt: a.startedAt,
		DataDir: a.dataDir, Executable: a.exe, Lines: []control.Line{}, Tasks: []control.Task{},
	}
	c := a.comps.Load()
	if c == nil {
		return st, nil
	}
	if lines, err := c.Channels.Lines(ctx); err != nil {
		a.log.Printf("app: status: lines: %v", err)
		st.Notes = append(st.Notes, "读不到线路状态")
	} else if lines != nil {
		st.Lines = lines
	}
	if tasks, err := c.Scheduler.Tasks(ctx); err != nil {
		a.log.Printf("app: status: tasks: %v", err)
		st.Notes = append(st.Notes, "读不到任务状态")
	} else if tasks != nil {
		st.Tasks = tasks
	}
	if db := a.db.Load(); db != nil {
		if runs, err := team.ActiveRuns(ctx, db); err != nil {
			a.log.Printf("app: status: team tasks: %v", err)
			st.Notes = append(st.Notes, "读不到协作任务状态")
		} else {
			for _, r := range runs {
				st.TeamTasks = append(st.TeamTasks, control.TeamTask{Code: r.Task, Title: r.Title, Member: r.Member, Tool: r.Tool, Session: r.Session, Since: r.Since})
			}
		}
	}
	if d, ok := c.Scheduler.(interface{ DevChat() string }); ok {
		st.DevChat = d.DevChat()
	}
	if in, ok := c.Scheduler.(interface{ Intake(context.Context) string }); ok {
		st.Intake = in.Intake(ctx)
	}
	return st, nil
}

func (a *daemon) ticket(ctx context.Context) (control.Ticket, error) {
	c := a.comps.Load()
	if c == nil {
		return control.Ticket{}, errors.New("后台还在启动")
	}
	return c.Setup.Ticket(ctx)
}

func (a *daemon) wt(ctx context.Context, req json.RawMessage, peer control.Peer) (json.RawMessage, error) {
	c := a.comps.Load()
	if c == nil || c.WT == nil {
		return nil, errors.New("后台还在启动")
	}
	return c.WT(ctx, req, peer)
}

func (a *daemon) ideNotify(ctx context.Context, event []byte, truncated bool) error {
	c := a.comps.Load()
	if c == nil {
		return errors.New("后台还在启动")
	}
	return c.IDENotify(ctx, event, truncated)
}
