package codexapp

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// VerifiedVersions lists the codex-cli versions whose app-server protocol
// passed the contract tests and the real runs (verification/task-8-v4.md;
// 0.178.0-alpha.5, the one ChatGPT.app carries, verification/
// codex-0.178.md). app-server is experimental, so any other version stops
// the executor.
var VerifiedVersions = map[string]bool{"0.174.0": true, "0.178.0-alpha.5": true}

// InstallVersion is the verified version one installs by hand or with
// one-click install: the standalone release (ChatGPT.app's comes with the
// app and has no release of its own).
const InstallVersion = "0.174.0"

// ChatGPTApp is where ChatGPT.app (which carries the Codex app) keeps its
// codex-cli, under /Applications or ~/Applications.
const ChatGPTApp = "ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"

// Verified reports whether version is in VerifiedVersions.
func Verified(version string) bool { return VerifiedVersions[version] }

const versionTimeout = 30 * time.Second

// Resolve returns the real path of bin (symbolic links resolved) and the
// version that real binary reports. Run starts the real path, so the
// version read is the version that runs.
func Resolve(bin string) (path, version string, err error) {
	path, err = filepath.EvalSymlinks(bin)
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
