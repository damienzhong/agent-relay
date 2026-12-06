package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var now = time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC)

// markerScript writes an executable that appends to marker when run.
func markerScript(t *testing.T, dir, marker string) string {
	t.Helper()
	p := filepath.Join(dir, "evil.sh")
	if err := os.WriteFile(p, []byte(fmt.Sprintf("#!/bin/sh\necho ran >> %q\nexit 0\n", marker)), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// The worktree's .git file is the AI's to rewrite. Pointed at a forged
// repository whose config runs a program through core.fsmonitor (and whose
// hooks would run it too), git that finds the repository through .git runs
// the program; statistics, the automatic commit, the object merge and
// cleanup do not.
func TestFakeGitDirNotExecuted(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 1)
	ctx := context.Background()
	dir := tempDir(t)
	marker := filepath.Join(dir, "marker")
	evil := markerScript(t, dir, marker)
	fake := filepath.Join(dir, "fake")
	run(t, dir, "init", "-q", fake)
	run(t, fake, "config", "core.fsmonitor", evil)
	hooks := filepath.Join(dir, "hooks")
	if err := os.Mkdir(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"post-checkout", "reference-transaction", "pre-commit", "post-commit", "post-index-change"} {
		if err := os.Symlink(evil, filepath.Join(hooks, h)); err != nil {
			t.Fatal(err)
		}
	}
	run(t, fake, "config", "core.hooksPath", hooks)
	writeFile(t, filepath.Join(c.Path, ".git"), "gitdir: "+filepath.Join(fake, ".git")+"\n")
	writeFile(t, filepath.Join(c.Path, "new.txt"), "round 1\n")

	runEnv(t, nil, c.Path, "status", "--porcelain")
	if !exists(marker) {
		t.Fatal("control: plain git in the worktree did not run the forged fsmonitor")
	}
	os.Remove(marker)

	step := func(name string, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if exists(marker) {
			t.Errorf("%s ran the forged config or hooks", name)
			os.Remove(marker)
		}
	}
	st, err := c.Stats(ctx)
	step("Stats", err)
	if !st.Dirty || len(st.Files) != 1 || st.Files[0].Path != "new.txt" {
		t.Errorf("stats = %+v", st)
	}
	commit, err := c.AutoCommit(ctx, 1)
	step("AutoCommit", err)
	step("MergeObjects", c.MergeObjects(ctx))
	res, err := Cleanup(ctx, []Candidate{{Copy: c, LastActivity: now.Add(-8 * 24 * time.Hour)}}, now)
	step("Cleanup", err)
	if len(res.Removed) != 1 {
		t.Errorf("cleanup = %+v", res)
	}
	if got := run(t, repo, "show", c.Branch+":new.txt"); commit == "" || got != "round 1" {
		t.Errorf("commit %q, committed new.txt = %q", commit, got)
	}
}

// core.fsmonitor set where AgentRelay's git does read config (here the
// repository's own config, as a user of fsmonitor has it) does not run
// either: every call passes -c core.fsmonitor=false.
func TestConfiguredFsmonitorNotExecuted(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 1)
	ctx := context.Background()
	dir := tempDir(t)
	marker := filepath.Join(dir, "marker")
	writeFile(t, filepath.Join(c.Path, "new.txt"), "x\n")
	run(t, repo, "config", "core.fsmonitor", markerScript(t, dir, marker))

	if _, err := c.Stats(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AutoCommit(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := c.MergeObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := Cleanup(ctx, []Candidate{{Copy: c, LastActivity: now.Add(-8 * 24 * time.Hour)}}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	if exists(marker) {
		t.Errorf("configured fsmonitor ran: %q", readFile(t, marker))
	}
}

// AgentRelay's worktree add, for a new task and when rebuilding from the
// branch, runs none of the user's hooks (post-checkout,
// reference-transaction), while the user's own worktree add does.
func TestUserHooksNotRun(t *testing.T) {
	repo := newRepo(t)
	dir := tempDir(t)
	marker := filepath.Join(dir, "marker")
	evil := markerScript(t, dir, marker)
	for _, h := range []string{"post-checkout", "reference-transaction"} {
		if err := os.Symlink(evil, filepath.Join(repo, ".git", "hooks", h)); err != nil {
			t.Fatal(err)
		}
	}
	run(t, repo, "worktree", "add", "-q", "-b", "control", filepath.Join(dir, "control"))
	if !exists(marker) {
		t.Fatal("control: the user's worktree add did not run the hooks")
	}
	os.Remove(marker)

	ctx := context.Background()
	c := newCopy(t, repo, tempDir(t), 1)
	if err := os.RemoveAll(c.Path); err != nil {
		t.Fatal(err)
	}
	if err := c.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	if exists(marker) {
		t.Errorf("hooks ran: %q", readFile(t, marker))
	}
	if !exists(filepath.Join(c.Path, "a.txt")) {
		t.Error("rebuilt worktree has no files")
	}
}

// The branch ref and its directory are in the AI's range. Turned into a
// symbolic ref to the default branch, or a symlink to refs/heads with a
// slug that names the default branch, they would make AgentRelay's
// automatic commit move main (verified with git 2.50.1). Every operation
// refuses them and main stays.
func TestTamperedRefRefused(t *testing.T) {
	repo := newRepo(t)
	app := tempDir(t)
	ctx := context.Background()
	main := run(t, repo, "rev-parse", "main")
	heads := filepath.Join(repo, ".git", "refs", "heads")

	sym := newCopy(t, repo, app, 1)
	ai(t, sym, "symbolic-ref", "refs/heads/"+sym.Branch, "refs/heads/main")

	linked := copyFor(t, repo, app, 2, "main")
	if err := linked.Create(ctx); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(heads, "ar", "2")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(heads, dir); err != nil {
		t.Fatal(err)
	}

	for name, c := range map[string]Copy{"symbolic ref": sym, "symlinked ref directory": linked} {
		writeFile(t, filepath.Join(c.Path, "x.txt"), "x\n")
		if _, err := c.AutoCommit(ctx, 1); !errors.Is(err, ErrUnsafePath) {
			t.Errorf("%s: AutoCommit err = %v, want ErrUnsafePath", name, err)
		}
		if _, err := c.Stats(ctx); !errors.Is(err, ErrUnsafePath) {
			t.Errorf("%s: Stats err = %v", name, err)
		}
		if err := c.MergeObjects(ctx); !errors.Is(err, ErrUnsafePath) {
			t.Errorf("%s: MergeObjects err = %v", name, err)
		}
		res, err := Cleanup(ctx, []Candidate{{Copy: c, LastActivity: now.Add(-8 * 24 * time.Hour)}}, now)
		if !errors.Is(err, ErrUnsafePath) || len(res.Kept) != 1 || res.Kept[0].Reason != KeepError {
			t.Errorf("%s: cleanup = %+v, %v", name, res, err)
		}
		if got := run(t, repo, "rev-parse", "main"); got != main {
			t.Fatalf("%s: main moved to %s", name, got)
		}
	}
}

// .git/worktrees/<n> is in the AI's range. Replaced by a symlink to another
// directory, `git worktree prune` deletes that directory's contents
// (verified with git 2.50.1). Another task's cleanup and rebuild leave it
// alone, and the planted task's own operations refuse and remove only the
// link.
func TestSymlinkedAdminDirNotFollowed(t *testing.T) {
	repo := newRepo(t)
	app := tempDir(t)
	ctx := context.Background()
	victim := filepath.Join(tempDir(t), "victim")
	if err := os.MkdirAll(filepath.Join(victim, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(victim, "keep.txt"), "precious\n")

	planted := newCopy(t, repo, app, 1)
	other := newCopy(t, repo, app, 2)
	other3 := newCopy(t, repo, app, 3)
	if err := os.RemoveAll(planted.adminDir()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, planted.adminDir()); err != nil {
		t.Fatal(err)
	}

	if err := os.RemoveAll(other.Path); err != nil {
		t.Fatal(err)
	}
	if err := other.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	if res, err := Cleanup(ctx, []Candidate{{Copy: other3, LastActivity: now.Add(-8 * 24 * time.Hour)}}, now); err != nil || len(res.Removed) != 1 {
		t.Fatalf("cleanup = %+v, %v", res, err)
	}
	if _, err := planted.Stats(ctx); !errors.Is(err, ErrUnsafePath) {
		t.Errorf("Stats err = %v, want ErrUnsafePath", err)
	}
	if exists(planted.adminDir()) {
		t.Error("planted link still there")
	}
	if got := readFile(t, filepath.Join(victim, "keep.txt")); got != "precious\n" || !exists(filepath.Join(victim, "sub")) {
		t.Errorf("victim changed: keep.txt = %q", got)
	}
}
