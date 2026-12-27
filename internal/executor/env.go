package executor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"agentrelay/internal/netproxy"
)

// Env is the part of an executor process's environment both executors
// share (design「两个执行器共用的约定」). Request.KiroEnv and
// Request.CodexEnv turn it into the whole environment: nothing is inherited
// from the calling process, and fields left empty are left out. Paths must
// be absolute.
type Env struct {
	Path   string // PATH recorded from the owner's login shell during setup
	Home   string // the owner's home directory
	User   string
	TmpDir string // real path of the owner's temporary directory
	Lang   string // empty means DefaultLang
	// DataDir is AgentRelay's application data directory: GIT_CONFIG_GLOBAL
	// is GitConfigPath(DataDir) and the cache variables point into
	// CacheDir(DataDir).
	DataDir string
	// Proxy is the system proxy of the moment (netproxy.System): set, the
	// process gets HTTPS_PROXY, HTTP_PROXY and NO_PROXY (both spellings),
	// so kiro-cli, Codex and the tools they run go the way the owner's
	// browser does. The zero value adds nothing.
	Proxy netproxy.Settings
	// Sandboxed: the run is inside Kiro's command sandbox (严格模式),
	// which reads and writes neither the application data directory nor
	// the home (only the workspace and TMPDIR). Its caches and git config
	// then live under SandboxDir(TmpDir) instead (the owner, 12-24: 接受
	// AI 能改这份 git 配置).
	Sandboxed bool
	// Ports are the local ports the run may listen on (an AI team
	// dispatch's band, "18100-18109"); set, the process gets
	// AGENTRELAY_PORTS. "" adds nothing.
	Ports string
}

// SandboxDir is where a sandboxed run keeps its caches and git config.
func SandboxDir(tmpDir string) string { return filepath.Join(tmpDir, "agentrelay-sandbox") }

// CacheDirOf is the cache directory of a run with env e.
func CacheDirOf(e Env) string {
	if e.Sandboxed && e.TmpDir != "" {
		return filepath.Join(SandboxDir(e.TmpDir), "cache")
	}
	return CacheDir(e.DataDir)
}

// GitConfigOf is the git config file of a run with env e.
func GitConfigOf(e Env) string {
	if e.Sandboxed && e.TmpDir != "" {
		return filepath.Join(SandboxDir(e.TmpDir), "gitconfig")
	}
	return GitConfigPath(e.DataDir)
}

// DefaultLang is LANG when none was recorded. launchd starts the backend
// without one, and tools need UTF-8 for non-ASCII file names.
const DefaultLang = "en_US.UTF-8"

// cacheVars are the build and dependency cache variables and their
// directories under CacheDir. All tasks share them; the owner's own caches
// are never used, so code the AI changed there cannot reach the owner's
// builds outside the sandbox.
var cacheVars = []struct{ name, dir string }{
	{"GOCACHE", "go-build"},
	{"GOMODCACHE", "go-mod"},
	{"npm_config_cache", "npm"},
	{"PIP_CACHE_DIR", "pip"},
	{"YARN_CACHE_FOLDER", "yarn"},
	{"CARGO_HOME", "cargo"},
}

// CacheDir is the build and dependency cache directory in the application
// data directory. The sandbox lets the AI write it.
func CacheDir(dataDir string) string { return filepath.Join(dataDir, "cache") }

// GitConfigPath is the file GIT_CONFIG_GLOBAL points to.
func GitConfigPath(dataDir string) string { return filepath.Join(dataDir, "gitconfig") }

// KiroEnv returns the whole environment of a kiro-cli process: the shared
// variables, KIRO_HOME, and for the guard hook AGENTRELAY_TASK (task
// number), AGENTRELAY_RUN (run ID) and AGENTRELAY_SOCKET (guardSocket, the
// path of guard.sock).
func (r Request) KiroEnv(kiroHome, guardSocket string) []string {
	vars := r.Env.shared()
	set(vars, "KIRO_HOME", kiroHome)
	set(vars, "AGENTRELAY_TASK", number(r.Task))
	set(vars, "AGENTRELAY_RUN", number(r.Run))
	set(vars, "AGENTRELAY_SOCKET", guardSocket)
	return list(vars)
}

// CodexEnv returns the whole environment of a codex app-server process: the
// shared variables and CODEX_HOME. Codex has no hook, so it gets no
// AGENTRELAY_* variables.
func (r Request) CodexEnv(codexHome string) []string {
	vars := r.Env.shared()
	set(vars, "CODEX_HOME", codexHome)
	return list(vars)
}

// ClaudeEnv returns the whole environment of a Claude Code process: the
// shared variables only. CLAUDE_CONFIG_DIR stays unset, so Claude Code uses
// the owner's ~/.claude and the login it keeps in the login keychain under
// the default name (setting the variable would make it look for another
// one). It has no hook, so it gets no AGENTRELAY_* variables.
func (r Request) ClaudeEnv() []string {
	return list(r.Env.shared())
}

// CustomEnv returns the whole environment of a command a custom model
// runs: the shared variables only. The model's API key is never in it.
func (r Request) CustomEnv() []string {
	return list(r.Env.shared())
}

func (e Env) shared() map[string]string {
	vars := map[string]string{}
	set(vars, "PATH", e.Path)
	set(vars, "HOME", e.Home)
	set(vars, "USER", e.User)
	set(vars, "TMPDIR", e.TmpDir)
	lang := e.Lang
	if lang == "" {
		lang = DefaultLang
	}
	set(vars, "LANG", lang)
	for _, kv := range e.Proxy.Vars() {
		name, value, _ := strings.Cut(kv, "=")
		set(vars, name, value)
	}
	if e.Ports != "" {
		set(vars, "AGENTRELAY_PORTS", e.Ports)
	}
	if e.DataDir != "" {
		set(vars, "GIT_CONFIG_GLOBAL", GitConfigOf(e))
		for _, c := range cacheVars {
			set(vars, c.name, filepath.Join(CacheDirOf(e), c.dir))
		}
	}
	return vars
}

func set(vars map[string]string, name, value string) {
	if value != "" {
		vars[name] = value
	}
}

func number(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

func list(vars map[string]string) []string {
	out := make([]string, 0, len(vars))
	for name, value := range vars {
		out = append(out, name+"="+value)
	}
	sort.Strings(out)
	return out
}

// GitConfig is the content of the GIT_CONFIG_GLOBAL file for an owner whose
// home directory is home. Setting GIT_CONFIG_GLOBAL makes git skip
// ~/.gitconfig, so the file includes it first; the two settings after it
// win over it and keep parallel tasks from starting automatic gc and
// maintenance on the shared repository. GIT_CONFIG_COUNT is not used
// because Codex drops variables whose names contain KEY from command
// environments.
func GitConfig(home string) string {
	return "[include]\n" +
		"\tpath = " + gitQuote(filepath.Join(home, ".gitconfig")) + "\n" +
		"[gc]\n" +
		"\tauto = 0\n" +
		"[maintenance]\n" +
		"\tauto = false\n"
}

// gitQuote writes s as a quoted git config value.
func gitQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`).Replace(s) + `"`
}

// SandboxGitConfig is the git config of a sandboxed run: the sandbox
// cannot read ~/.gitconfig, so instead of including it the owner's
// identity is copied in (user.name, user.email), with the same gc and
// maintenance settings. Nothing else of ~/.gitconfig goes in.
func SandboxGitConfig(name, email string) string {
	var b strings.Builder
	if name != "" || email != "" {
		b.WriteString("[user]\n")
		if name != "" {
			b.WriteString("\tname = " + gitQuote(name) + "\n")
		}
		if email != "" {
			b.WriteString("\temail = " + gitQuote(email) + "\n")
		}
	}
	b.WriteString("[gc]\n\tauto = 0\n[maintenance]\n\tauto = false\n")
	return b.String()
}

// PrepareSandbox makes SandboxDir(e.TmpDir) with its cache directory and
// writes its git config (the owner's identity read from ~/.gitconfig by
// AgentRelay, outside the sandbox). Owner-only permissions.
func PrepareSandbox(ctx context.Context, e Env) error {
	dir := SandboxDir(e.TmpDir)
	if err := os.MkdirAll(filepath.Join(dir, "cache"), 0o700); err != nil {
		return fmt.Errorf("executor: sandbox dir: %w", err)
	}
	get := func(key string) string {
		cmd := exec.CommandContext(ctx, "git", "config", "--file", filepath.Join(e.Home, ".gitconfig"), "--get", key)
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	f, err := os.CreateTemp(dir, ".gitconfig-*")
	if err != nil {
		return fmt.Errorf("executor: sandbox git config: %w", err)
	}
	_, err = f.WriteString(SandboxGitConfig(get("user.name"), get("user.email")))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o600)
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, "gitconfig"))
	}
	if err != nil {
		os.Remove(f.Name())
		return fmt.Errorf("executor: sandbox git config: %w", err)
	}
	return nil
}

// WriteGitConfig writes GitConfig(home) to GitConfigPath(dataDir), readable
// only by the owner, and returns the path. It replaces the file atomically,
// so running git processes never see half a file.
func WriteGitConfig(dataDir, home string) (string, error) {
	path := GitConfigPath(dataDir)
	f, err := os.CreateTemp(dataDir, ".gitconfig-*")
	if err != nil {
		return "", fmt.Errorf("executor: git config: %w", err)
	}
	_, err = f.WriteString(GitConfig(home))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o600)
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
		return "", fmt.Errorf("executor: git config: %w", err)
	}
	return path, nil
}
