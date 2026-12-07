package app

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"sync/atomic"
	"time"

	"agentrelay/internal/attachments"
	"agentrelay/internal/card"
	"agentrelay/internal/executor"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/im"
	"agentrelay/internal/im/devchat"
	"agentrelay/internal/kiroauth"
	"agentrelay/internal/ops"
	"agentrelay/internal/pushproxy"
	"agentrelay/internal/putback"
	"agentrelay/internal/redact"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/secret"
	"agentrelay/internal/setup"
	"agentrelay/internal/setup/runcheck"
	"agentrelay/internal/task"
)

// SecretStore is the keychain the channels and the setup page use.
type SecretStore interface {
	Get(service, account string) (string, error)
	Set(service, account, value string) error
	Delete(service, account string) error
}

// Keychain is the login keychain through internal/secret.
type Keychain struct{}

func (Keychain) Get(service, account string) (string, error) { return secret.Get(service, account) }
func (Keychain) Set(service, account, value string) error    { return secret.Set(service, account, value) }
func (Keychain) Delete(service, account string) error        { return secret.Delete(service, account) }

// Assembly builds the real components: Options.Build is Assembly.Build.
// The zero value is the product: the channels of the channel list, the
// executors per executor_profile, the login keychain.
type Assembly struct {
	// Home and User are the owner's; empty takes the process's.
	Home, User string
	// Dev enables the local simulated channel (serve --foreground --dev):
	// devchat takes the place of the real channels and answers the setup
	// page's GUI requests. DevAddr is its address, empty 127.0.0.1 with a
	// port the system picks.
	Dev     bool
	DevAddr string
	// Secrets replaces the login keychain (tests).
	Secrets SecretStore
	// Executors replace the executors of executor_profile (tests: the
	// executortest fixtures, one per ID).
	Executors []executor.Executor
	// Verifier replaces the setup page's real-run verification (tests).
	Verifier setup.RunVerifier
	// CodexEffort is passed to Codex's turn/start (the real-executor tests
	// use "low"); empty keeps the owner's configured effort.
	CodexEffort string
	// Git is the git of AgentRelay's own calls; empty detects it the way
	// the setup page does.
	Git string
	// TickInterval is the scheduler's; 0 is its default (tests shorten it).
	TickInterval time.Duration
	// Built, when set, gets the system once it is built (tests).
	Built func(*System)
}

// System is everything Build made, for tests and the components.
type System struct {
	DataDir   string // the real path of the application data directory
	Home      string
	DB        *sql.DB
	Store     *task.Store
	Scheduler *scheduler.Scheduler
	Notifier  *card.Notifier
	Setup     *setup.Service
	Page      *setup.Server
	Sessions  *idesessions.Service
	Ops       *ops.Ops
	Channels  []*Channel
	Registry  *im.Registry
	Dev       *devchat.Server // nil without --dev
	Recovery  scheduler.Recovery
	Git       string

	deps    Deps
	logf    func(format string, args ...any)
	closers []func()
}

// Build implements Options.Build.
func (a Assembly) Build(d Deps) (Components, error) {
	sys, err := a.build(d)
	if err != nil {
		return Components{}, err
	}
	if a.Built != nil {
		a.Built(sys)
	}
	return sys.components(), nil
}

func (a Assembly) build(d Deps) (sys *System, err error) {
	logf := d.Log.Printf
	sys = &System{deps: d, logf: logf, DB: d.DB}
	defer func() {
		if err != nil {
			sys.close()
			sys = nil
		}
	}()
	if sys.DataDir, err = filepath.EvalSymlinks(d.DataDir); err != nil {
		return nil, fmt.Errorf("app: data directory: %w", err)
	}
	appData := sys.DataDir
	home, userName, tmp, err := a.owner()
	if err != nil {
		return nil, err
	}
	sys.Home = home
	sys.Store = task.New(d.DB, time.Now)
	store := sys.Store
	secrets := a.Secrets
	if secrets == nil {
		secrets = Keychain{}
	}
	if _, err := executor.WriteGitConfig(appData, home); err != nil {
		logf("app: git config: %v", err)
	}

	// The setup page's settings are read by components built before it.
	var svcRef atomic.Pointer[setup.Service]
	settings := func() setup.Settings {
		if s := svcRef.Load(); s != nil {
			return s.Settings()
		}
		return setup.Settings{}
	}

	sys.Registry = im.NewRegistry()
	reg := sys.Registry
	att, err := attachments.New(attachments.Config{Store: store, AppData: appData,
		Files: func(ch im.ID) im.Files {
			if ad, ok := reg.Get(ch); ok {
				if f, ok := ad.(im.Files); ok {
					return f
				}
			}
			return nil
		},
		Screen: func(text string) bool { return redact.Screen(text, sys.secrets()...) != text },
		Logf:   logf})
	if err != nil {
		return nil, err
	}
	sys.Notifier, err = card.New(card.Config{DB: d.DB, Store: store,
		Outbound: func(id im.ID) im.Outbound {
			if ad, ok := reg.Get(id); ok {
				return ad
			}
			return nil
		},
		Secrets: sys.secrets, Logf: logf})
	if err != nil {
		return nil, err
	}

	if a.Dev {
		if sys.Dev, err = devchat.New(devchat.Config{DB: d.DB, Cards: sys.Notifier, Addr: a.DevAddr,
			StateFile: filepath.Join(appData, "devchat.json"), Logf: logf}); err != nil {
			return nil, err
		}
		sys.closers = append(sys.closers, sys.Dev.Close)
		logf("app: devchat (the local simulated channel) at %s", sys.Dev.URL())
	}
	env := ChannelEnv{DB: d.DB, DataDir: appData, Secrets: secrets, Cards: sys.Notifier, Settings: settings, Logf: logf}
	for _, f := range channelList(sys.Dev) {
		ch, err := f.New(env)
		if err != nil {
			return nil, fmt.Errorf("app: channel %s: %w", f.ID(), err)
		}
		if ch.Close != nil {
			sys.closers = append(sys.closers, ch.Close)
		}
		if err := reg.Register(ch.Adapter); err != nil {
			return nil, err
		}
		sys.Channels = append(sys.Channels, ch)
	}

	sys.Git = a.Git
	if sys.Git == "" {
		sys.Git = findGit(settings().LoginPath)
	}
	execs := executor.NewRegistry()
	var kiroEx *profileKiro
	var codexEx *profileCodex
	if a.Executors != nil {
		for _, e := range a.Executors {
			if err := execs.Register(e); err != nil {
				return nil, err
			}
		}
	} else {
		syncer := &kiroauth.Syncer{Paths: kiroauth.DefaultPaths(home, appData)}
		kiroEx = &profileKiro{db: d.DB, home: filepath.Join(appData, "kiro-home"), guard: d.Guard, logf: logf,
			authSync: func(ctx context.Context) error {
				if !settings().KiroIDELogin {
					return nil
				}
				_, err := syncer.Sync(ctx)
				return err
			}}
		codexEx = &profileCodex{db: d.DB, home: home, effort: a.CodexEffort, logf: logf}
		if err := execs.Register(kiroEx); err != nil {
			return nil, err
		}
		if err := execs.Register(codexEx); err != nil {
			return nil, err
		}
	}

	threads := &codexThreads{db: d.DB, home: home, user: userName, tmp: tmp, dir: filepath.Join(appData, "ide-import"), settings: settings}
	sys.Sessions, err = idesessions.New(idesessions.Config{DB: d.DB, Store: store, Notifier: sys.Notifier,
		Settings: func() idesessions.Settings {
			st := settings()
			return idesessions.Settings{NotifyBinding: st.NotifyBinding, IDEPush: st.IDEPush}
		},
		AppData: appData, KiroSessions: filepath.Join(home, ".kiro", "sessions"), Codex: threads, Logf: logf})
	if err != nil {
		return nil, err
	}
	sys.closers = append(sys.closers, sys.Sessions.Close)
	pb, err := putback.New(store, putback.Config{Copies: filepath.Join(appData, "copies"), PutBacks: filepath.Join(appData, "putbacks")})
	if err != nil {
		return nil, err
	}
	bundle, _ := AppBundle(d.Executable)
	sys.Scheduler, err = scheduler.New(scheduler.Config{Store: store, Executors: execs, Notifier: sys.Notifier,
		PushProxy: &pushproxy.Proxy{Store: store}, PutBack: pb, Sessions: sys.Sessions, Attachments: att,
		AppData: appData, AppBundle: bundle, Home: home, User: userName, TmpDir: tmp, Lang: settings().Lang, Git: sys.Git,
		TickInterval: a.TickInterval, Logf: logf})
	if err != nil {
		return nil, err
	}
	sched := sys.Scheduler
	if kiroEx != nil {
		kiroEx.repoGitDir = sched.RepoGitDir
		codexEx.gitDir, codexEx.checkCodexDir, codexEx.unjudged = sched.CodexGitDir, sched.CheckCodexDir, sched.Unjudged
	}

	var gui setup.GUI = &guiBridge{q: d.GUI}
	if sys.Dev != nil {
		gui = sys.Dev.GUI()
	}
	verifier := a.Verifier
	if verifier == nil {
		verifier = &runcheck.Verifier{Guard: d.Guard, Logf: logf}
	}
	var providers []setup.ChannelProvider
	for _, ch := range sys.Channels {
		if ch.Setup != nil {
			providers = append(providers, ch.Setup)
		}
	}
	sys.Setup, err = setup.New(setup.Config{DB: d.DB, Tasks: store, DataDir: appData, Home: home, User: userName, TmpDir: tmp,
		GUI: gui, Secrets: secrets, Channels: providers, Verifier: verifier,
		IDELogin:    setup.KiroIDELogin(&kiroauth.Syncer{Paths: kiroauth.DefaultPaths(home, appData)}),
		Hooks:       hookFiles{idesessions.Hooks{DB: d.DB, Executable: d.Executable}},
		LineResumed: func(_ context.Context, r task.Resumed) { sched.StartRuns(r.Runs) },
		Logf:        logf})
	if err != nil {
		return nil, err
	}
	svcRef.Store(sys.Setup)
	sys.closers = append(sys.closers, func() { sys.Setup.Close() })
	if sys.Page, err = setup.Listen(sys.Setup, setup.ServerOptions{}); err != nil {
		return nil, err
	}
	sys.closers = append(sys.closers, func() { sys.Page.Close() })

	// Restart recovery before any event is received (design「重启恢复」).
	ctx := context.Background()
	if sys.Recovery, err = sched.Recover(ctx); err != nil {
		return nil, fmt.Errorf("app: recovery: %w", err)
	}
	logf("app: recovered: %d requeued, %d not done, %d reaped, %d started", sys.Recovery.Requeued, sys.Recovery.NotDone,
		sys.Recovery.Reaped, sys.Recovery.Started)
	if settings().IDEPush {
		// The app may have moved: rewrite hook commands that are not right.
		if err := (idesessions.Hooks{DB: d.DB, Executable: d.Executable}).Refresh(ctx); err != nil {
			logf("app: refresh hook files: %v", err)
		}
	}
	sys.Ops, err = ops.New(ops.Config{DB: d.DB, Store: store, Lines: sched, Notifier: sys.Notifier,
		Settings: func() ops.Settings {
			st := settings()
			return ops.Settings{NotifyBinding: st.NotifyBinding, DailyStatus: st.DailyStatus}
		},
		Probe:    ops.Prober{GitPath: sys.Git, Path: settings().LoginPath, Home: home},
		Requeued: sys.Recovery.Requeued, Logf: logf})
	if err != nil {
		return nil, err
	}
	return sys, nil
}

// owner returns the owner's home directory, user name and the real path
// of the temporary directory.
func (a Assembly) owner() (home, name, tmp string, err error) {
	home, name = a.Home, a.User
	if home == "" {
		if home, err = os.UserHomeDir(); err != nil {
			return "", "", "", fmt.Errorf("app: home directory: %w", err)
		}
	}
	if name == "" {
		name = os.Getenv("USER")
	}
	if name == "" {
		if u, err := user.Current(); err == nil {
			name = u.Username
		}
	}
	if tmp, err = filepath.EvalSymlinks(os.TempDir()); err != nil {
		return "", "", "", fmt.Errorf("app: temporary directory: %w", err)
	}
	return home, name, tmp, nil
}

// secrets are the raw app secrets to hide in everything sent.
func (sys *System) secrets() []string {
	var out []string
	for _, ch := range sys.Channels {
		if ch.Secrets != nil {
			out = append(out, ch.Secrets()...)
		}
	}
	return out
}

// close releases what build made, in reverse.
func (sys *System) close() {
	for i := len(sys.closers) - 1; i >= 0; i-- {
		sys.closers[i]()
	}
	sys.closers = nil
}

// components are the parts app.Run starts and stops.
func (sys *System) components() Components {
	return Components{
		Scheduler: schedulerPart{sys},
		Channels:  &channelsPart{sys: sys},
		Setup:     setupPart{sys},
		Ops:       sys.Ops,
		IDENotify: sys.Sessions.IDENotify,
	}
}
