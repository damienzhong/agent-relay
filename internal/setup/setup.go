// Package setup is the setup page of the background process (design
// 「网页引导和草稿状态」): a loopback HTTP server that trades one-time tickets
// for same-origin sessions, the welcome page and the four stages, a check
// function per step, the line states with drafts that switch atomically,
// executor detection, one-click install, login, the executor's real-run
// verification per workspace kind, and the workspaces.
//
// The page is data driven: the Go side owns the steps, their texts (from
// setup-web-v4.html) and their check results, and the embedded page renders
// whatever /api/state returns. Nothing stores "which step"; the current step
// is the earliest one that has not passed.
package setup

import (
	"agentrelay/internal/confchange"
	"agentrelay/internal/evolve"
	"agentrelay/internal/executor"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"agentrelay/internal/kirousage"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/peer"
	"agentrelay/internal/task"
)

// Executor IDs (executor_profile.executor).
const (
	Kiro   = "kiro"
	Codex  = "codex"
	Claude = "claude"
)

// Executors are every executor, in the order the pages list them.
var Executors = []string{Kiro, Codex, Claude}

// Workspace kinds (workspace.kind).
const (
	KindGit   = "git"
	KindPlain = "plain"
)

// DefaultPollInterval is how often waiting checks run again (design: every
// 30 seconds).
const DefaultPollInterval = 30 * time.Second

// Config wires the setup service. DB, Tasks, DataDir and Home are required;
// the interfaces are implemented elsewhere (GUI by task 14, channels by
// tasks 16 and 17) and faked in tests.
type Config struct {
	DB      *sql.DB
	Tasks   *task.Store
	DataDir string // ~/Library/Application Support/AgentRelay, real path
	// Version and Executable are this program's (the console's 帮助 and the
	// diagnostics bundle say them).
	Version, Executable string
	// Who is the owner's full name (the macOS account's) and this Mac's
	// name, for the console's greeting and its 这台 Mac card; nil or ""
	// leaves them out.
	Who    func() (owner, computer string)
	Home   string // the owner's home directory
	User   string
	TmpDir string // real path of the owner's $TMPDIR
	// Shell is the owner's login shell; empty uses $SHELL, then /bin/zsh.
	Shell string
	// Proxy is the system proxy (netproxy.System), read for each CLI the
	// setup page runs and for the run check, so they go the way the tasks
	// do. Nil is no proxy.
	Proxy func(context.Context) netproxy.Settings

	GUI      GUI
	Secrets  SecretStore
	Channels []ChannelProvider
	Verifier RunVerifier
	// Models are the owner's custom models (「连接 → 自定义模型」); nil
	// hides them.
	Models *Models
	// ListModels asks Claude Code or Codex which models the owner's account
	// can use and the efforts each takes; it sends no message. Nil: the
	// member page takes a typed model ID.
	ListModels func(ctx context.Context, tool string) ([]executor.Model, error)
	// IDELogin offers 「复用 Kiro IDE 登录」; nil hides it.
	IDELogin IDELogin
	// Usage is the Kiro account's credits for the console's overview
	// (kirousage.Cache.Get); nil shows none.
	Usage func() (*kirousage.Usage, error)
	// Hooks writes the IDE completion push's hook files; nil turns the
	// push on and off without files (tests).
	Hooks HookFiles
	// WT is 工作站点 (internal/wt): the console's page; nil hides it.
	WT WorkSites
	// Conf writes a project's configuration back into the project
	// (写回项目文件); nil leaves project files read-only on the page.
	Conf *confchange.Service
	// Evolve is 进化 (generations, upgrade, going back); PlanNow starts this
	// week's improvement plan now; Quota is the month's Kiro credits (used,
	// limit). Nil: the page says there is none.
	Evolve  *evolve.Service
	PlanNow func() string
	Quota   func() (used, limit float64)

	// Locations are the official install locations per executor; nil uses
	// DefaultLocations(Home).
	Locations map[string][]string
	// Install is the one-click install source per executor. A source
	// without a SHA-256 is not offered.
	Install    map[string]InstallSource
	HTTPClient *http.Client // downloads; nil uses a client with a 10-minute timeout
	// XcodeSelect is xcode-select, run before any git (design 第 4 步);
	// empty uses /usr/bin/xcode-select.
	XcodeSelect string

	// MemoryPaused are the assistants 从对话里自动记 cannot ask at the
	// moment (memory.Worker.Paused); nil: none.
	MemoryPaused func() []string
	// LineResumed gets the runs ResumeLine promoted when a re-check on the
	// setup page brings a paused line back; the scheduler starts them.
	LineResumed func(context.Context, task.Resumed)

	Now          func() time.Time
	Logf         func(format string, args ...any) // never gets tickets, sessions or credentials
	PollInterval time.Duration
	// Console is the running background's side of the console (控制台):
	// decisions, stops, the round grant and notices. Nil until set
	// (SetConsole); the console then shows its data without those actions.
	Console ConsoleBackend
	// Peer runs lark-cli for 另一台电脑 (peer.Exec); nil runs the lark-cli
	// found on the login PATH.
	Peer peer.Runner
}

// Service holds the setup state. It is safe for concurrent use.
type Service struct {
	bridge  bridgeCache // the earlier bridge on this Mac (conflict.go)
	cfg     Config
	db      *sql.DB
	tasks   *task.Store
	now     func() time.Time
	state   *stateFile
	plugins pluginWork // adding and updating plugins (plugins.go)
	chans   map[string]ChannelProvider
	order   []string // channel IDs in registration order

	mu      sync.Mutex
	running map[string]bool // step keys whose check is running
	offers  modelOffers     // the custom models the last add check read
	ide     ConsoleIDE      // the IDE sessions 对话 lists (SetIDE)
	logins  map[string]*loginProc
	models  map[string][]Model    // executor profile ID key → cached model list
	tools   map[string]toolModels // Claude Code's and Codex's lists (toolmodels.go)
	// direct are the Kiro models without a proxy (DirectModels), read at
	// directAt.
	direct   []string
	directAt time.Time
	// groupList is the notification chat's bot's groups (pushTarget).
	groupList *groupCache
	// wtNote is what the last 工作站点 change said.
	wtNote string
	folder *FolderInfo // analysed folder waiting for 「用这个文件夹」
	detect map[string]Detection
	gui    *guiCache
	trials map[int64]*trial // draft line ID → 「试一下」 state
	env    *envCache        // the first screen's detections
	doctor *DoctorView      // the console's last 「一键体检」
	// teamRunner starts AI team collaboration tasks (SetTeamRunner).
	teamRunner TeamRunner
	// picked are the folders the owner chose in the window's folder panel
	// for 新建团队 (teampick.go), by real path, with when.
	picked map[string]time.Time
	// peerCache is the other computer's waiting cards, read at peerAt.
	peerCache *PeerView
	peerAt    time.Time

	wg sync.WaitGroup // checks running in the background
	// observe sees every program setup starts for its own checks (tests).
	observe func(path string)
	// installing is set while 「一键安装」 runs.
	installing atomic.Bool
	ctx        context.Context
	cancel     context.CancelFunc
}

// New opens the setup state in DataDir and starts the 30-second poller.
func New(cfg Config) (*Service, error) {
	if cfg.DB == nil || cfg.Tasks == nil || cfg.DataDir == "" || cfg.Home == "" {
		return nil, errors.New("setup: DB, Tasks, DataDir and Home are required")
	}
	if !filepath.IsAbs(cfg.DataDir) || !filepath.IsAbs(cfg.Home) {
		return nil, errors.New("setup: DataDir and Home must be absolute")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = DefaultPollInterval
	}
	if cfg.Locations == nil {
		cfg.Locations = DefaultLocations(cfg.Home)
	}
	if cfg.XcodeSelect == "" {
		cfg.XcodeSelect = "/usr/bin/xcode-select"
	}
	if cfg.TmpDir == "" {
		cfg.TmpDir = os.TempDir()
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Minute}
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("setup: %w", err)
	}
	st, err := openState(filepath.Join(cfg.DataDir, stateFileName))
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, db: cfg.DB, tasks: cfg.Tasks, now: cfg.Now, state: st,
		chans: map[string]ChannelProvider{}, running: map[string]bool{}, logins: map[string]*loginProc{},
		models: map[string][]Model{}, tools: map[string]toolModels{}, detect: map[string]Detection{}, trials: map[int64]*trial{}}
	for _, c := range cfg.Channels {
		id := c.ID()
		if id != "lark" && id != "dingtalk" {
			return nil, fmt.Errorf("setup: unknown channel %q", id)
		}
		if _, dup := s.chans[id]; dup {
			return nil, fmt.Errorf("setup: channel %q registered twice", id)
		}
		s.chans[id] = c
		s.order = append(s.order, id)
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.wg.Add(1)
	go s.pollLoop()
	return s, nil
}

// Close stops the poller, ends running login processes and waits for the
// checks in flight.
func (s *Service) Close() error {
	s.cancel()
	s.mu.Lock()
	for _, p := range s.logins {
		p.stop()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}

// Settings returns the setup page's settings that other components read:
// notification chat, optional features, IDE login reuse and the recorded
// login shell environment.
func (s *Service) Settings() Settings {
	var out Settings
	s.state.read(func(p *persisted) { out = p.Settings })
	if out.NotifyBinding == 0 {
		out.NotifyBinding = s.firstLineBinding()
	}
	return out
}

func (s *Service) logf(format string, args ...any) { s.cfg.Logf("setup: "+format, args...) }

// SetConsole sets the console's backend once the scheduler and ops exist,
// and applies the saved console settings to them.
func (s *Service) SetConsole(b ConsoleBackend) {
	s.mu.Lock()
	s.cfg.Console = b
	s.mu.Unlock()
	s.ApplyConsoleSettings()
	s.associatePushGroup(context.Background())
}

func (s *Service) nowMs() int64 { return s.now().UnixMilli() }

// goCheck runs fn for key in the background unless it is already running.
// The view shows the step as running until fn returns.
func (s *Service) goCheck(key string, fn func(ctx context.Context)) bool {
	s.mu.Lock()
	if s.running[key] {
		s.mu.Unlock()
		return false
	}
	s.running[key] = true
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.running, key)
			s.mu.Unlock()
		}()
		fn(s.ctx)
	}()
	return true
}

func (s *Service) isRunning(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[key]
}

// idle waits until no check runs; tests use it.
func (s *Service) idle(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		n := len(s.running)
		s.mu.Unlock()
		if n == 0 {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
