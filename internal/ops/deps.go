package ops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agentrelay/internal/executor/claude"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/task"
)

// Probe checks the dependencies of the lines. Each method returns "" when
// the dependency is fine, else what is wrong in the owner's words.
type Probe interface {
	// Executor checks an executor profile's CLI: its real path exists and
	// is executable, and the version it reports is a verified one.
	Executor(ctx context.Context, exec task.Executor, cliPath, homeDir string) string
	// Git checks the git AgentRelay runs, without ever starting
	// /usr/bin/git when the command line developer tools are missing (that
	// opens the install dialog).
	Git(ctx context.Context) string
}

// Problems in the owner's words.
const (
	ProblemMissing       = "找不到了"
	ProblemNotExecutable = "不能执行了"
	ProblemNoVersion     = "运行不了（读不出版本）"
	ProblemNoDevTools    = "用不了（命令行开发者工具不见了）"
)

// Prober is the Probe over the real files.
type Prober struct {
	// GitPath is the git of AgentRelay's own calls (scheduler.Config.Git);
	// empty or "git" is /usr/bin/git.
	GitPath string
	// Path and Home are the environment of the version checks; empty
	// Path is /usr/bin:/bin:/usr/sbin:/sbin, empty Home the process's.
	Path, Home string
	// XcodeSelect is xcode-select; empty is /usr/bin/xcode-select.
	XcodeSelect string
	// Timeout bounds one version check; 0 is 30 seconds.
	Timeout time.Duration
}

func (p Prober) env(extra ...string) []string {
	path := p.Path
	if path == "" {
		path = "/usr/bin:/bin:/usr/sbin:/sbin"
	}
	home := p.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return append([]string{"PATH=" + path, "HOME=" + home, "LANG=en_US.UTF-8"}, extra...)
}

// Executor implements Probe.
func (p Prober) Executor(ctx context.Context, ex task.Executor, cliPath, homeDir string) string {
	if ex == task.Claude {
		cliPath = claude.Current(cliPath) // an update may have deleted the saved version
	}
	if ex == task.Codex {
		cliPath = codexapp.Current(cliPath) // an update may have replaced the saved version
	}
	real, err := filepath.EvalSymlinks(cliPath)
	if err != nil {
		return ProblemMissing
	}
	fi, err := os.Stat(real)
	switch {
	case err != nil || fi.IsDir():
		return ProblemMissing
	case !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0:
		return ProblemNotExecutable
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var version string
	var verified bool
	switch ex {
	case task.Kiro:
		var extra []string
		if homeDir != "" {
			extra = append(extra, "KIRO_HOME="+homeDir)
		}
		_, version, err = kiro.Resolve(ctx, real, p.env(extra...))
		verified = kiro.Accepts(version)
	case task.Codex:
		_, version, err = codexapp.Resolve(real)
		verified = codexapp.Accepts(version)
	case task.Claude:
		_, version, err = claude.Resolve(real, p.env())
		verified = claude.Accepts(version)
	default:
		return ""
	}
	switch {
	case err != nil || version == "":
		return ProblemNoVersion
	case !verified:
		return "版本 " + version + " 不在已验证的版本里"
	}
	return ""
}

// Git implements Probe, the way the setup page detects git: /usr/bin/git
// needs `xcode-select -p` to name an existing developer directory; any
// other git must be an executable file.
func (p Prober) Git(ctx context.Context) string {
	git := p.GitPath
	if git == "" || git == "git" {
		git = "/usr/bin/git"
	}
	if git == "/usr/bin/git" {
		xs := p.XcodeSelect
		if xs == "" {
			xs = "/usr/bin/xcode-select"
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, xs, "-p")
		cmd.Env = p.env()
		cmd.Dir = "/"
		out, err := cmd.Output()
		dir := strings.TrimSpace(string(out))
		if err != nil || dir == "" {
			return ProblemNoDevTools
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return ProblemNoDevTools
		}
		return ""
	}
	real, err := filepath.EvalSymlinks(git)
	if err != nil {
		return ProblemMissing
	}
	fi, err := os.Stat(real)
	switch {
	case err != nil || fi.IsDir():
		return ProblemMissing
	case fi.Mode()&0o111 == 0:
		return ProblemNotExecutable
	}
	return ""
}
