// Package gitrepo runs AgentRelay's own git calls on a git workspace
// (design「工作区」: AgentRelay 自己的 git 调用): reading the default
// branch candidates during setup, reading the checked-out branch, and the
// push PushProxy makes. All of them run outside the sandbox, so every call
// is hardened against what the AI may have written into the repository:
//
//   - GIT_DIR=<workspace>/.git and GIT_WORK_TREE=<workspace>, with the
//     workspace path taken from the database, never discovered;
//   - -c core.fsmonitor=false -c core.hooksPath=/dev/null on the command
//     line, which wins over every config file;
//   - GIT_CONFIG_NOSYSTEM=1 except for pushing (the osxkeychain credential
//     helper is configured in the system config), GIT_TERMINAL_PROMPT=0,
//     LC_ALL=C, and inherited GIT_* variables and SSH_ASKPASS removed;
//   - no call at all when .git is a symbolic link or a file (a linked
//     worktree, a submodule).
//
// The AI cannot write .git/config or .git/hooks (Policy and both
// sandboxes), so the configuration a push reads is the owner's.
package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DefaultGit is the git executable used when Repo.Git is empty.
const DefaultGit = "git"

// NoIndex is the GIT_INDEX_FILE for calls that need no index: /dev/null
// cannot be read as an index or locked, so such a call never touches the
// owner's .git/index.
const NoIndex = "GIT_INDEX_FILE=/dev/null"

// ErrUnsafe: the workspace's .git is not a real directory.
var ErrUnsafe = errors.New("gitrepo: .git is not a directory")

// hardenedArgs come before every subcommand. Command-line config reaches
// git's child processes through GIT_CONFIG_PARAMETERS.
var hardenedArgs = []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}

// Repo is a git workspace: Dir is its real path from the database.
type Repo struct {
	Dir string
	Git string // the git executable; empty is DefaultGit
}

// GitDir is <Dir>/.git.
func (r Repo) GitDir() string { return filepath.Join(r.Dir, ".git") }

// Check requires an absolute workspace path whose .git is a directory and
// no symbolic link.
func (r Repo) Check() error {
	if !filepath.IsAbs(r.Dir) {
		return fmt.Errorf("gitrepo: workspace path %q is not absolute", r.Dir)
	}
	fi, err := os.Lstat(r.GitDir())
	if err != nil {
		return fmt.Errorf("gitrepo: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%w: %s", ErrUnsafe, r.GitDir())
	}
	return nil
}

// Command returns a hardened git command run from Dir. System config is
// ignored unless systemConfig is set, which only pushing needs. env is
// appended last (NoIndex for calls without an index). It does not run
// Check; Output does. Bound it with ctx.
func (r Repo) Command(ctx context.Context, systemConfig bool, env []string, args ...string) *exec.Cmd {
	git := r.Git
	if git == "" {
		git = DefaultGit
	}
	cmd := exec.CommandContext(ctx, git, append(append([]string(nil), hardenedArgs...), args...)...)
	cmd.Dir = r.Dir
	cmd.Env = hardenedEnv(os.Environ(), r.GitDir(), r.Dir, systemConfig, env)
	return cmd
}

// hardenedEnv returns base without inherited GIT_* variables, SSH_ASKPASS
// and LC_ALL, followed by the fixed hardening and extra.
func hardenedEnv(base []string, gitDir, workTree string, systemConfig bool, extra []string) []string {
	env := make([]string, 0, len(base)+6+len(extra))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "GIT_") || k == "SSH_ASKPASS" || k == "LC_ALL" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GIT_DIR="+gitDir, "GIT_WORK_TREE="+workTree)
	if !systemConfig {
		env = append(env, "GIT_CONFIG_NOSYSTEM=1")
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	return append(env, extra...)
}

// Output runs a hardened read-only call without an index after Check and
// returns trimmed stdout.
func (r Repo) Output(ctx context.Context, args ...string) (string, error) {
	if err := r.Check(); err != nil {
		return "", err
	}
	out, err := r.Command(ctx, false, []string{NoIndex}, args...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// CurrentBranch reads the branch checked out in the workspace (HEAD); ""
// when HEAD is detached.
func (r Repo) CurrentBranch(ctx context.Context) (string, error) {
	if err := r.Check(); err != nil {
		return "", err
	}
	out, err := r.Command(ctx, false, []string{NoIndex}, "symbolic-ref", "-q", "HEAD").Output()
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		return "", nil // detached
	case err != nil:
		return "", fmt.Errorf("git symbolic-ref HEAD: %w", err)
	}
	ref := strings.TrimSpace(string(out))
	branch, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok || branch == "" {
		return "", fmt.Errorf("gitrepo: HEAD is %q", ref)
	}
	return branch, nil
}
