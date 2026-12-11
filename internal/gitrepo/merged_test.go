package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestMerged(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	run(t, dir, "branch", "done")
	run(t, dir, "checkout", "-q", "-b", "wip")
	if err := os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "wip.txt")
	run(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "wip")
	run(t, dir, "checkout", "-q", "main")
	r := Repo{Dir: dir}
	if ok, err := r.Merged(ctx, "done", "main"); err != nil || !ok {
		t.Fatalf("done: %v %v", ok, err)
	}
	if ok, err := r.Merged(ctx, "wip", "main"); err != nil || ok {
		t.Fatalf("wip: %v %v", ok, err)
	}
	for _, b := range []string{"missing", "-x", "a..b", ""} {
		if _, err := r.Merged(ctx, b, "main"); err == nil {
			t.Errorf("%q: no error", b)
		}
	}
}

func TestWorktreeBranch(t *testing.T) {
	dir := newRepo(t)
	ctx := context.Background()
	run(t, dir, "worktree", "add", "-q", "-b", "feat", filepath.Join(dir, ".worktrees", "feat"))
	run(t, dir, "worktree", "add", "-q", "--detach", filepath.Join(dir, ".worktrees", "loose"))
	r := Repo{Dir: dir}
	if b, err := r.WorktreeBranch(ctx, ".worktrees/feat", dir); err != nil || b != "feat" {
		t.Fatalf("feat: %q %v", b, err)
	}
	if b, err := r.WorktreeBranch(ctx, filepath.Join(dir, ".worktrees", "loose"), "/"); err != nil || b != "" {
		t.Fatalf("detached: %q %v", b, err)
	}
	if _, err := r.WorktreeBranch(ctx, ".worktrees/none", dir); err == nil {
		t.Fatal("missing worktree: no error")
	}
}
