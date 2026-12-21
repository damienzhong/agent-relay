// Package doctor is AgentRelay's health check (体检): the checks of
// `agentrelay doctor` and of the console's 「一键体检」 (onboarding-console
// R10.1). The caller adds the background's own state; everything else is
// read here, never written: the database opens read-only.
package doctor

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"time"

	_ "modernc.org/sqlite"

	"agentrelay/internal/appmode"
	"agentrelay/internal/control"
	"agentrelay/internal/launchd"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/redact"
)

// Levels of a finding.
const (
	OK   = "ok"
	Warn = "warn"
	Fail = "fail"
)

// Console fix actions (Finding.Action): the console tab or step that
// fixes it.
const (
	ActConn  = "conn"  // 控制台「连接」: lines, AI assistants, folders
	ActLogin = "login" // log in to the AI assistant again
)

// Finding is one line of the report. Fix is what to do, as the command
// line says it; Hint is the same for the console, without terminal
// commands, and Action its button.
type Finding struct {
	Level  string `json:"level"`
	Name   string `json:"name"`
	Text   string `json:"text"`
	Fix    string `json:"fix,omitempty"`
	Hint   string `json:"hint,omitempty"`
	Action string `json:"action,omitempty"`
}

// Config is what the checks need. Zero fields skip their check.
type Config struct {
	DataDir string
	Home    string
	// DBPath is the database; Status is the running background's status,
	// nil when it does not run (the lines are then read from the
	// database).
	DBPath string
	Status *control.Status
	// Executable is this agentrelay with symlinks resolved, "" when it
	// could not be read; Bundle is the .app that contains it
	// (app.AppBundle), nil skips the location check.
	Executable string
	Bundle     func(exe string) (string, bool)
	// Launchctl and UID look up the login item; AgentPlist is the
	// LaunchAgent definition it should be loaded from.
	Launchctl  launchd.Runner
	UID        int
	AgentPlist string
	// Files reports the data directory's and sockets' permission problems
	// (app.CheckFiles); Sockets must exist while the background runs.
	Files   func() []string
	Sockets []string
	// Proxy is the proxy the executors get (netproxy.System); the model
	// service check goes the same way. Nil is no proxy.
	Proxy func(ctx context.Context) netproxy.Settings
	// Dial and Power replace the network check and pmset (tests).
	Dial  func(ctx context.Context, p netproxy.Settings, host string) error
	Power func(ctx context.Context) (string, error)
}

// Run runs every check but the background's own and returns the findings
// in report order, screened for credentials.
func Run(ctx context.Context, cfg Config) []Finding {
	var fs []Finding
	if cfg.DBPath != "" {
		fs = append(fs, checkDatabase(ctx, cfg.DBPath))
		fs = append(fs, checkSetup(ctx, cfg)...)
	}
	if cfg.Launchctl != nil {
		fs = append(fs, checkLoginItem(ctx, cfg))
	}
	if cfg.Bundle != nil {
		if cfg.Executable == "" {
			fs = append(fs, Finding{Level: Warn, Name: "应用位置", Text: "读不到程序位置"})
		} else {
			fs = append(fs, LocationFinding(cfg.Executable, cfg.Home, cfg.Bundle))
		}
	}
	if cfg.Files != nil {
		fs = append(fs, checkPermissions(cfg))
	}
	if cfg.Home != "" {
		if f, ok := checkIDEHook(cfg.Home); ok {
			fs = append(fs, f)
		}
	}
	fs = append(fs, checkPower(ctx, cfg))
	return Screen(fs)
}

// Screen screens every finding's texts for credentials.
func Screen(fs []Finding) []Finding {
	for i := range fs {
		fs[i].Name, fs[i].Text = redact.Screen(fs[i].Name), redact.Screen(fs[i].Text)
		fs[i].Fix, fs[i].Hint = redact.Screen(fs[i].Fix), redact.Screen(fs[i].Hint)
	}
	return fs
}

// Failed reports whether a finding failed.
func Failed(fs []Finding) bool {
	for _, f := range fs {
		if f.Level == Fail {
			return true
		}
	}
	return false
}

// openReadOnly opens the database without migrating or writing it.
func openReadOnly(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro&_pragma=busy_timeout(5000)")
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// checkSetup: the lines with their pause reasons, the executors' paths,
// versions and logins and their model services, the workspaces, Kiro's
// workspace configuration, and whether the simulated channel is on.
func checkSetup(ctx context.Context, cfg Config) []Finding {
	db, err := openReadOnly(cfg.DBPath)
	if err != nil {
		return nil // checkDatabase reports it
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var fs []Finding
	fs = append(fs, CheckLines(ctx, db, cfg.Status)...)
	if cfg.Status != nil {
		fs = append(fs, CheckTeamTasks(cfg.Status.TeamTasks, time.Now()))
	}
	execs, efs := checkExecutors(ctx, db, cfg.Home)
	fs = append(fs, efs...)
	fs = append(fs, checkModels(ctx, cfg, execs)...)
	fs = append(fs, checkWorkspaces(ctx, db)...)
	fs = append(fs, checkKiroConfig(ctx, db)...)
	if st := cfg.Status; st != nil && st.DevChat != "" {
		fs = append(fs, Finding{Level: Warn, Name: "模拟渠道", Text: "已启用（" + st.DevChat + "）：后台以 --dev 运行，真实的 Lark 和钉钉没有连接",
			Fix: "开发和走查结束后停掉这个后台，" + appmode.Start() + " 启动正式的后台", Hint: "这是开发用的后台，真实的聊天工具没有连接"})
	} else {
		fs = append(fs, Finding{Level: OK, Name: "模拟渠道", Text: "没有启用"})
	}
	return fs
}
