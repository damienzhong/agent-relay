package gitrepo

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRepo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "a.txt")
	run(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "init")
	return dir
}

// TestCurrentBranch: the checked-out branch, "" for a detached HEAD.
func TestCurrentBranch(t *testing.T) {
	dir := newRepo(t)
	r := Repo{Dir: dir}
	ctx := context.Background()
	if b, err := r.CurrentBranch(ctx); err != nil || b != "main" {
		t.Fatalf("on main: %q %v", b, err)
	}
	run(t, dir, "checkout", "-q", "-b", "feature/x")
	if b, err := r.CurrentBranch(ctx); err != nil || b != "feature/x" {
		t.Fatalf("on feature/x: %q %v", b, err)
	}
	run(t, dir, "checkout", "-q", "--detach")
	if b, err := r.CurrentBranch(ctx); err != nil || b != "" {
		t.Fatalf("detached: %q %v", b, err)
	}
}

// TestNoCallThroughALinkedGitDir: a .git that is a symbolic link or a file
// (a linked worktree, a submodule) is never used.
func TestNoCallThroughALinkedGitDir(t *testing.T) {
	real := newRepo(t)
	for name, mk := range map[string]func(dir string) error{
		"symlink": func(dir string) error { return os.Symlink(filepath.Join(real, ".git"), filepath.Join(dir, ".git")) },
		"file": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+filepath.Join(real, ".git")+"\n"), 0o644)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := mk(dir); err != nil {
				t.Fatal(err)
			}
			r := Repo{Dir: dir}
			if _, err := r.CurrentBranch(context.Background()); !errors.Is(err, ErrUnsafe) {
				t.Errorf("CurrentBranch: %v, want ErrUnsafe", err)
			}
			if _, err := r.Output(context.Background(), "status"); !errors.Is(err, ErrUnsafe) {
				t.Errorf("Output: %v, want ErrUnsafe", err)
			}
		})
	}
}

// TestHardenedAgainstRepositoryConfig (design「数据模型」: AgentRelay 的
// git 调用一律设 GIT_DIR、core.fsmonitor=false、core.hooksPath=/dev/null):
// a repository whose .git/config names an fsmonitor script and a hooks
// directory, and inherited GIT_DIR/GIT_WORK_TREE pointing elsewhere: the
// calls read this repository and run neither.
func TestHardenedAgainstRepositoryConfig(t *testing.T) {
	dir := newRepo(t)
	markers := t.TempDir()
	mark := filepath.Join(markers, "ran")
	hook := filepath.Join(markers, "hook.sh")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho x >> "+mark+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "config", "core.fsmonitor", hook)
	hooks := filepath.Join(markers, "hooks")
	os.MkdirAll(hooks, 0o755)
	for _, h := range []string{"post-checkout", "reference-transaction", "pre-push"} {
		os.WriteFile(filepath.Join(hooks, h), []byte("#!/bin/sh\necho x >> "+mark+"\n"), 0o755)
	}
	run(t, dir, "config", "core.hooksPath", hooks)
	other := newRepo(t)
	run(t, other, "checkout", "-q", "-b", "elsewhere")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)

	r := Repo{Dir: dir}
	if b, err := r.CurrentBranch(context.Background()); err != nil || b != "main" {
		t.Fatalf("current branch %q %v", b, err)
	}
	cmd := r.Command(context.Background(), false, nil, "status", "--porcelain")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("status: %v %s", err, out)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("the repository's fsmonitor or hooks ran")
	}
	env := strings.Join(cmd.Env, "\n")
	for _, want := range []string{"GIT_DIR=" + filepath.Join(dir, ".git"), "GIT_WORK_TREE=" + dir, "GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C"} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
	if strings.Contains(env, other) {
		t.Error("the inherited GIT_DIR or GIT_WORK_TREE survived")
	}
	if push := strings.Join(r.Command(context.Background(), true, nil, "push").Env, "\n"); strings.Contains(push, "GIT_CONFIG_NOSYSTEM") {
		t.Error("a push must read the system config (credential helper)")
	}
}
