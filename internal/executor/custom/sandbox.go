package custom

import (
	"os"
	"path/filepath"
	"strings"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// SandboxExec runs a command of 严格模式 in AgentRelay's own macOS sandbox
// (design 第 3 版 「严格模式」: 命令在 AgentRelay 自带的 macOS 沙箱里跑).
const SandboxExec = "/usr/bin/sandbox-exec"

// sandboxed reports whether the run's commands go into the sandbox: every
// run that is neither 「和 IDE 一样」 nor 完全权限 (AI team dispatches too).
func sandboxed(req executor.Request) bool { return !req.Loose && !req.FullAccess }

// credentials are the places under the home no command of 严格模式 reads:
// the ones Policy names, and the executors' own logins.
var credentials = []string{".ssh", ".aws", ".gnupg", ".config/gh", ".netrc", ".git-credentials", ".docker/config.json",
	".kube", "Library/Keychains", ".codex/auth.json", ".claude/.credentials.json", "Library/Application Support/kiro-cli",
	"Library/Application Support/Kiro", ".kiro/settings"}

func real(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	// Not there yet (a cache made later): resolve the parent.
	if r, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return filepath.Join(r, filepath.Base(p))
	}
	return filepath.Clean(p)
}

// sbString quotes a path for the profile.
func sbString(p string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(p) + `"`
}

// SandboxProfile is the sandbox of a 严格模式 command (用户说明「严格模式 →
// 沙箱的边界」): it writes only the workspace's folders (not .kiro, .codex,
// .claude, .git/config, .git/hooks), the temporary directory and the build
// and dependency cache; it reads neither the credential places nor
// AgentRelay's data, except the task's inbox (read only) and the cache; it
// reaches no simulator service; the network is on.
func SandboxProfile(req executor.Request) string {
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n(deny file-write* (subpath \"/\"))\n(allow file-write*")
	cache := real(executor.CacheDirOf(req.Env))
	writable := append([]string{req.Workspace}, req.MoreFolders...)
	writable = append(writable, req.Env.TmpDir, cache, executor.SandboxDir(req.Env.TmpDir))
	for _, p := range writable {
		if p = real(p); p != "" {
			b.WriteString(" (subpath " + sbString(p) + ")")
		}
	}
	b.WriteString(" (literal \"/dev/null\") (literal \"/dev/zero\") (literal \"/dev/tty\") (regex #\"^/dev/fd/\") (regex #\"^/dev/ttys\"))\n")
	b.WriteString("(deny file-write*")
	if req.Env.TmpDir != "" {
		b.WriteString(" (subpath " + sbString(real(rulesCopy(req))) + ")")
	}
	for _, f := range append([]string{req.Workspace}, req.MoreFolders...) {
		f = real(f)
		if f == "" {
			continue
		}
		for _, c := range policy.ProtectedConfig() {
			b.WriteString(" (subpath " + sbString(filepath.Join(f, c)) + ")")
		}
	}
	b.WriteString(")\n(deny file-read*")
	if req.Env.DataDir != "" {
		b.WriteString(" (subpath " + sbString(real(req.Env.DataDir)) + ")")
	}
	if req.Env.Home != "" {
		for _, c := range credentials {
			b.WriteString(" (subpath " + sbString(filepath.Join(real(req.Env.Home), c)) + ")")
		}
	}
	b.WriteString(")\n(allow file-read*")
	for _, p := range []string{req.Inbox, cache} {
		if p = real(p); p != "" {
			b.WriteString(" (subpath " + sbString(p) + ")")
		}
	}
	b.WriteString(")\n(deny mach-lookup (global-name-prefix \"com.apple.CoreSimulator\"))\n")
	return b.String()
}

// sandboxAvailable is false when sandbox-exec is missing.
func sandboxAvailable() bool {
	fi, err := os.Stat(SandboxExec)
	return err == nil && !fi.IsDir()
}
