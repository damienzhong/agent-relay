package codexapp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MinVersion is the first codex-cli version whose app-server protocol
// passed the contract tests and the real runs (verification/task-8-v4.md;
// later ones in verification/codex-0.178.md and codex-versions.md), and the
// one to install by hand or with one-click install. Codex updates itself,
// and ChatGPT.app's comes with the app, so every newer version is accepted
// (Accepts): each run still checks what app-server really applied (the
// configuration, the sandbox, the writable roots, the approval policy)
// before the turn starts, and refuses requests it does not know.
const MinVersion = "0.174.0"

// ChatGPTApp is where ChatGPT.app (which carries the Codex app) keeps its
// codex-cli, under /Applications or ~/Applications.
const ChatGPTApp = "ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"

// Accepts reports whether AgentRelay runs codex-cli version v: MinVersion
// and every newer one, pre-releases (0.178.0-alpha.5) included.
func Accepts(v string) bool {
	num, pre, isPre := strings.Cut(v, "-")
	if isPre && pre == "" {
		return false
	}
	a, ok := parts(num)
	if !ok {
		return false
	}
	min, _ := parts(MinVersion)
	if c := slices.Compare(a[:], min[:]); c != 0 {
		return c > 0
	}
	return !isPre // a pre-release of MinVersion came before it
}

func parts(v string) ([3]int, bool) {
	var out [3]int
	f := strings.Split(v, ".")
	if len(f) != len(out) {
		return out, false
	}
	for i, p := range f {
		n, err := strconv.ParseUint(p, 10, 31)
		if err != nil {
			return out, false
		}
		out[i] = int(n)
	}
	return out, true
}

// Codex's own installer keeps its versions in
// <CODEX_HOME>/packages/standalone/releases/<version>-<target>/ and points
// packages/standalone/current at the one in use.
const standaloneReleases = "/packages/standalone/releases"

// Current returns the path to use for a saved CLI path. An update replaces
// the installer's version folder, so a saved releases/<version> may be
// gone: then it is the same program under current. Any other path is
// returned as it is, and so is a missing one when current has none.
func Current(bin string) string {
	i := strings.Index(bin, standaloneReleases+"/")
	if i < 0 {
		return bin
	}
	_, rel, ok := strings.Cut(bin[i+len(standaloneReleases)+1:], "/")
	if !ok {
		return bin
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		return bin
	}
	cur := filepath.Join(bin[:i], filepath.Dir(standaloneReleases), "current", rel)
	if _, err := os.Stat(cur); err != nil {
		return bin
	}
	return cur
}

const versionTimeout = 30 * time.Second

// Resolve returns the real path of bin (Current, then symbolic links
// resolved) and the version that real binary reports. Run starts the real path, so the
// version read is the version that runs.
func Resolve(bin string) (path, version string, err error) {
	path, err = filepath.EvalSymlinks(Current(bin))
	if err != nil {
		return "", "", fmt.Errorf("codex: resolve %s: %w", bin, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return "", "", fmt.Errorf("codex: %s --version: %w", path, err)
	}
	f := strings.Fields(string(out))
	if len(f) < 2 {
		return "", "", fmt.Errorf("codex: unexpected version output %q", strings.TrimSpace(string(out)))
	}
	return path, f[len(f)-1], nil
}
