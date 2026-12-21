package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/netproxy"
)

// basePath is the PATH before the login shell's is recorded; it is what a
// Finder-started process has.
const basePath = "/usr/bin:/bin:/usr/sbin:/sbin"

// envMarker separates the values printed by the login shell from anything
// its profile prints.
const envMarker = "__AGENTRELAY_ENV__"

// readLoginShell runs the owner's login shell and returns its PATH and LANG
// (design 第 4 步: `$SHELL -lc 'printf %s "$PATH"'`; LANG is read in the
// same run). It asks the interactive login shell first (-ilc), which also
// reads ~/.zshrc or ~/.bashrc, where tools such as ~/.local/bin are often
// added to PATH: the AI's commands then find what the owner's terminal
// finds. When that fails it asks the plain login shell. The values are
// framed by a marker because profiles may print text of their own.
func readLoginShell(ctx context.Context, shell, home, user, tmp string) (path, lang string, err error) {
	if path, lang, err = runLoginShell(ctx, "-ilc", shell, home, user, tmp); err == nil {
		return path, lang, nil
	}
	return runLoginShell(ctx, "-lc", shell, home, user, tmp)
}

func runLoginShell(ctx context.Context, flags, shell, home, user, tmp string) (path, lang string, err error) {
	if shell == "" || !filepath.IsAbs(shell) {
		return "", "", fmt.Errorf("setup: login shell %q is not an absolute path", shell)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	script := `printf '` + envMarker + `%s` + envMarker + `%s` + envMarker + `' "$PATH" "$LANG"`
	cmd := exec.CommandContext(ctx, shell, flags, script)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "USER=" + user, "LOGNAME=" + user, "SHELL=" + shell, "TMPDIR=" + tmp, "PATH=" + basePath}
	cmd.Stdin = nil // /dev/null
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("setup: login shell: %w", err)
	}
	parts := strings.Split(out.String(), envMarker)
	if len(parts) < 4 {
		return "", "", errors.New("setup: login shell printed no PATH")
	}
	path, lang = parts[len(parts)-3], parts[len(parts)-2]
	if path == "" || strings.ContainsAny(path, "\n\r\x00") {
		return "", "", errors.New("setup: login shell printed an unusable PATH")
	}
	if strings.ContainsAny(lang, "\n\r\x00 ") {
		lang = ""
	}
	return path, lang, nil
}

func (s *Service) shell() string {
	if s.cfg.Shell != "" {
		return s.cfg.Shell
	}
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh
	}
	return "/bin/zsh"
}

// recordLoginShell records PATH and LANG of the login shell in the
// settings. A failure keeps the previous values.
func (s *Service) recordLoginShell(ctx context.Context) (string, error) {
	path, lang, err := readLoginShell(ctx, s.shell(), s.cfg.Home, s.cfg.User, s.cfg.TmpDir)
	if err != nil {
		s.logf("login shell: %v", err)
		return s.loginPath(), err
	}
	return path, s.state.update(func(p *persisted) {
		p.Settings.LoginPath = path
		p.Settings.Lang = lang
	})
}

// RefreshLoginShell records the login shell's PATH and LANG again (the
// background's start) and gives the folders already added that PATH: an
// AI's commands, phone tasks' and AI team tasks' alike, run with the
// folder's recorded PATH. A failure keeps everything as it was.
func (s *Service) RefreshLoginShell(ctx context.Context) {
	path, err := s.recordLoginShell(ctx)
	if err != nil || path == "" {
		return
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE workspace_root SET login_path=? WHERE removed_at IS NULL AND login_path<>?`, path, path); err != nil {
		s.logf("login shell: folders: %v", err)
	}
}

// loginPath is the recorded PATH, or basePath before one is recorded.
func (s *Service) loginPath() string {
	var path string
	s.state.read(func(p *persisted) { path = p.Settings.LoginPath })
	if path == "" {
		return basePath
	}
	return path
}

func (s *Service) lang() string {
	var lang string
	s.state.read(func(p *persisted) { lang = p.Settings.Lang })
	if lang == "" {
		return executor.DefaultLang
	}
	return lang
}

// proxy is the proxy of the moment: the one typed in 「网络代理」, else
// the system proxy (none without Config.Proxy).
func (s *Service) proxy() netproxy.Settings {
	return ProxyFor(context.Background(), s.Settings(), s.cfg.Proxy)
}

// ProxyFor is the proxy the AI helpers get: st.ProxyAddr when the owner
// typed one, else system (netproxy.System; nil: none). Every component
// that hands a proxy to an executor or checks the route uses it.
func ProxyFor(ctx context.Context, st Settings, system func(context.Context) netproxy.Settings) netproxy.Settings {
	if st.ProxyAddr != "" {
		if m, err := netproxy.Manual(st.ProxyAddr); err == nil {
			return m
		}
	}
	if system == nil {
		return netproxy.Settings{}
	}
	return system(ctx)
}

// cliEnv is the whole environment for running an executor CLI from setup:
// the executors' variables and the system proxy.
func (s *Service) cliEnv(extra ...string) []string {
	env := []string{"HOME=" + s.cfg.Home, "USER=" + s.cfg.User, "LOGNAME=" + s.cfg.User, "PATH=" + s.loginPath(),
		"TMPDIR=" + s.cfg.TmpDir, "LANG=" + s.lang()}
	env = append(env, s.proxy().Vars()...)
	return append(env, extra...)
}

// kiroHome is AgentRelay's own KIRO_HOME (design「Kiro 执行器」).
func (s *Service) kiroHome() string { return filepath.Join(s.cfg.DataDir, "kiro-home") }

// codexHome is the shared ~/.codex (design「Codex 执行器」).
func (s *Service) codexHome() string { return filepath.Join(s.cfg.Home, ".codex") }

// claudeHome is the owner's ~/.claude: Claude Code shares the owner's
// login and settings directory (its CLAUDE_CONFIG_DIR stays unset).
func (s *Service) claudeHome() string { return filepath.Join(s.cfg.Home, ".claude") }

func (s *Service) homeDir(exec string) string {
	switch exec {
	case Kiro:
		return s.kiroHome()
	case Claude:
		return s.claudeHome()
	}
	return s.codexHome()
}

func (s *Service) envFor(exec string) []string {
	switch exec {
	case Kiro:
		return s.cliEnv("KIRO_HOME=" + s.kiroHome())
	case Claude:
		return s.cliEnv()
	}
	return s.cliEnv("CODEX_HOME=" + s.codexHome())
}

// cmdResult is the outcome of runCmd. Output is capped.
type cmdResult struct {
	Stdout, Stderr string
	Exit           int // -1 when the process did not run or was killed
}

const maxCmdOutput = 1 << 20

type capped struct {
	b bytes.Buffer
}

func (c *capped) Write(p []byte) (int, error) {
	if room := maxCmdOutput - c.b.Len(); room > 0 {
		if len(p) > room {
			c.b.Write(p[:room])
		} else {
			c.b.Write(p)
		}
	}
	return len(p), nil
}

// runCmd runs path with args and env, stdin /dev/null, bounded by timeout.
// err is set only when the program could not be started or timed out.
func runCmd(ctx context.Context, timeout time.Duration, dir, path string, args, env []string) (cmdResult, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.WaitDelay = 2 * time.Second
	var out, errb capped
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	res := cmdResult{Stdout: out.b.String(), Stderr: errb.b.String(), Exit: -1}
	if cmd.ProcessState != nil {
		res.Exit = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() != nil {
		return res, fmt.Errorf("%s: %w", filepath.Base(path), ctx.Err())
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return res, err
	}
	return res, nil
}

// oneLine returns the first non-empty line of s without control
// characters, at most n runes; for showing a CLI's answer.
func oneLine(s string, n int) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, l)
		if l = strings.TrimSpace(l); l != "" {
			if r := []rune(l); len(r) > n {
				return string(r[:n]) + "…"
			}
			return l
		}
	}
	return ""
}

// systemProxy is the system's https proxy right now, "" when none.
func (s *Service) systemProxy() string {
	if s.cfg.Proxy == nil {
		return ""
	}
	return s.cfg.Proxy(context.Background()).HTTPS
}
