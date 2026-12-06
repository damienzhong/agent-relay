package worktree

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
)

// DefaultGit is the git executable used when Repo.Git is empty.
const DefaultGit = "git"

const (
	// gitTimeout bounds every git invocation in addition to the caller's
	// context; fsck reads the whole shared object store and gets longer.
	gitTimeout  = 2 * time.Minute
	fsckTimeout = 10 * time.Minute
)

// noIndex is GIT_INDEX_FILE for calls that must not touch any index. With
// GIT_DIR pointing at the repository, git's default index is the user's own;
// /dev/null cannot be read as an index or locked, so a call that reaches for
// an index fails instead of touching the user's.
const noIndex = "/dev/null"

// hardenedArgs come before every subcommand. Command-line config wins over
// every config file and reaches git's child processes through
// GIT_CONFIG_PARAMETERS.
var hardenedArgs = []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}

// hardenedEnv returns base without inherited GIT_* variables, SSH_ASKPASS
// and LC_ALL, followed by the fixed hardening, GIT_DIR and extra.
// GIT_CONFIG_NOSYSTEM=1 is left out only when systemConfig is set.
func hardenedEnv(base []string, gitDir string, systemConfig bool, extra []string) []string {
	env := make([]string, 0, len(base)+5+len(extra))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "GIT_") || k == "SSH_ASKPASS" || k == "LC_ALL" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GIT_DIR="+gitDir)
	if !systemConfig {
		env = append(env, "GIT_CONFIG_NOSYSTEM=1")
	}
	env = append(env,
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C", // parseable output
	)
	return append(env, extra...)
}

// Command returns a git command for the repository hardened like every call
// in this package: GIT_DIR=<Dir>/.git, -c core.fsmonitor=false
// -c core.hooksPath=/dev/null, GIT_TERMINAL_PROMPT=0, LC_ALL=C, inherited
// GIT_* variables and SSH_ASKPASS removed, run from Dir. System config is
// ignored (GIT_CONFIG_NOSYSTEM=1) unless systemConfig is set, which only
// pushing needs (the osxkeychain credential helper is configured there).
// env is appended last, e.g. GIT_OBJECT_DIRECTORY or GIT_INDEX_FILE; the
// command sets no GIT_INDEX_FILE itself, so a command that uses an index
// must name one. Bound it with ctx.
func (r Repo) Command(ctx context.Context, systemConfig bool, env []string, args ...string) *exec.Cmd {
	git := r.Git
	if git == "" {
		git = DefaultGit
	}
	cmd := exec.CommandContext(ctx, git, append(append([]string(nil), hardenedArgs...), args...)...)
	cmd.Dir = r.Dir
	cmd.Env = hardenedEnv(os.Environ(), r.gitDir(), systemConfig, env)
	return cmd
}

// run runs a hardened git command in dir and returns trimmed stdout. The
// repository is always GIT_DIR=<Dir>/.git; extra adds GIT_WORK_TREE,
// GIT_OBJECT_DIRECTORY, GIT_INDEX_FILE or the commit identity.
func (r Repo) run(ctx context.Context, timeout time.Duration, dir string, extra []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := r.Command(ctx, false, extra, args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		// fsck reports some problems on stdout.
		out := strings.TrimSpace(stderr.String() + "\n" + stdout.String())
		if len(out) > maxErrOutput {
			out = out[:maxErrOutput] + "..."
		}
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(stdout.String()), nil
}

const maxErrOutput = 2000

// exitCode returns git's exit status, or -1 when it did not run to an exit.
func exitCode(err error) int {
	var e *exec.ExitError
	if errors.As(err, &e) {
		return e.ExitCode()
	}
	return -1
}

func (r Repo) gitDir() string { return filepath.Join(r.Dir, ".git") }

// check requires an absolute workspace path whose .git is a directory, so
// that the paths derived from it (objects/, worktrees/<n>/) are the real ones.
func (r Repo) check() error {
	if !filepath.IsAbs(r.Dir) {
		return fmt.Errorf("worktree: repository path %q is not absolute", r.Dir)
	}
	fi, err := os.Stat(r.gitDir())
	if err != nil {
		return fmt.Errorf("worktree: repository: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("worktree: %s is not a directory", r.gitDir())
	}
	return nil
}

// repoGit runs a repository-level command that belongs to no task (the
// default branch commit) from the workspace directory.
func (r Repo) repoGit(ctx context.Context, args ...string) (string, error) {
	return r.run(ctx, gitTimeout, r.Dir, []string{"GIT_INDEX_FILE=" + noIndex}, args...)
}

// git runs a hardened command on the task worktree with the task's object
// directory. index is GIT_INDEX_FILE: a temporary index or noIndex.
func (c Copy) git(ctx context.Context, index string, args ...string) (string, error) {
	return c.gitEnv(ctx, gitTimeout, index, nil, args...)
}

func (c Copy) gitEnv(ctx context.Context, timeout time.Duration, index string, extra []string, args ...string) (string, error) {
	env := append([]string{
		"GIT_WORK_TREE=" + c.Path,
		"GIT_OBJECT_DIRECTORY=" + c.ObjectDir,
		"GIT_INDEX_FILE=" + index,
	}, extra...)
	return c.Repo.run(ctx, timeout, c.Path, env, args...)
}

// worktreeAdd runs `git worktree add args...` for the task. GIT_INDEX_FILE
// stays unset: the checkout git runs inside add must write the new
// worktree's own index. The parent directory must exist, because git
// resolves GIT_WORK_TREE before creating it.
func (c Copy) worktreeAdd(ctx context.Context, args ...string) error {
	env := []string{"GIT_WORK_TREE=" + c.Path, "GIT_OBJECT_DIRECTORY=" + c.ObjectDir}
	_, err := c.Repo.run(ctx, gitTimeout, filepath.Dir(c.Path), env, append([]string{"worktree", "add"}, args...)...)
	return err
}
