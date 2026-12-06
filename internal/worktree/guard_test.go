package worktree

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC)

// Stopping a round does nothing to the worktree: the branch, its commit and
// the uncommitted and untracked files stay, and nothing reaches the remote.
func TestStopKeepsBranchAndChanges(t *testing.T) {
	repo := newRepo(t)
	bare := filepath.Join(tempDir(t), "remote.git")
	run(t, repo, "init", "-q", "--bare", bare)
	run(t, repo, "remote", "add", "origin", bare)
	run(t, repo, "push", "-q", "origin", "main")
	remoteBefore := run(t, bare, "for-each-ref")
	ctx := context.Background()

	path, branch, base := newTask(t, repo, filepath.Join(tempDir(t), "worktrees"), 1)
	writeFile(t, filepath.Join(path, "d.txt"), "done\n")
	run(t, path, "add", "d.txt")
	run(t, path, "commit", "-q", "-m", "work")
	tip := run(t, path, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(path, "c.txt"), "changed\n")
	writeFile(t, filepath.Join(path, "u.txt"), "untracked\n")

	// Stop: the package is not involved. Then the remaining operations.
	if _, err := RoundStats(ctx, path, branch, base); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, repo, path, branch); err != nil {
		t.Fatal(err)
	}
	if _, err := Cleanup(ctx, repo, []Candidate{{Path: path, Branch: branch, LastRoundEnded: now.Add(-30 * 24 * time.Hour)}}, now); err != nil {
		t.Fatal(err)
	}

	if got := run(t, repo, "rev-parse", "refs/heads/"+branch); got != tip {
		t.Errorf("branch %s = %s, want %s", branch, got, tip)
	}
	if got := readFile(t, filepath.Join(path, "c.txt")); got != "changed\n" {
		t.Errorf("c.txt = %q", got)
	}
	if got := readFile(t, filepath.Join(path, "u.txt")); got != "untracked\n" {
		t.Errorf("u.txt = %q", got)
	}
	if got := run(t, path, "status", "--porcelain"); got != "M c.txt\n?? u.txt" {
		t.Errorf("status = %q", got)
	}
	if got := run(t, bare, "for-each-ref"); got != remoteBefore {
		t.Errorf("remote refs changed:\nbefore %s\nafter  %s", remoteBefore, got)
	}
}

func TestCleanupRemovesOnlyCleanExpired(t *testing.T) {
	repo := newRepo(t)
	root := filepath.Join(tempDir(t), "worktrees")
	var cs []Candidate
	for i := 1; i <= 4; i++ {
		path, branch, _ := newTask(t, repo, root, i)
		cs = append(cs, Candidate{Path: path, Branch: branch, LastRoundEnded: now.Add(-8 * 24 * time.Hour)})
	}
	writeFile(t, filepath.Join(cs[1].Path, "u.txt"), "keep me\n") // dirty
	cs[2].RoundActive = true
	cs[3].LastRoundEnded = now.Add(-RetentionPeriod) // exactly 7 days: not yet

	res, err := Cleanup(context.Background(), repo, cs, now)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Removed, cs[:1]) || !reflect.DeepEqual(res.Dirty, cs[1:2]) {
		t.Errorf("result = %+v", res)
	}
	if _, err := os.Stat(cs[0].Path); !os.IsNotExist(err) {
		t.Errorf("clean expired worktree still present: %v", err)
	}
	if strings.Contains(run(t, repo, "worktree", "list"), cs[0].Path+" ") {
		t.Error("removed worktree still registered")
	}
	for _, c := range cs[1:] {
		if _, err := os.Stat(c.Path); err != nil {
			t.Errorf("%s removed: %v", c.Path, err)
		}
	}
	if got := readFile(t, filepath.Join(cs[1].Path, "u.txt")); got != "keep me\n" {
		t.Errorf("dirty file = %q", got)
	}
	for _, c := range cs {
		if !branchExists(t, repo, c.Branch) {
			t.Errorf("branch %s deleted", c.Branch)
		}
	}
}

func TestRestore(t *testing.T) {
	repo := newRepo(t)
	root := filepath.Join(tempDir(t), "worktrees")
	ctx := context.Background()

	t.Run("branch gone", func(t *testing.T) {
		path, branch, _ := newTask(t, repo, root, 1)
		run(t, repo, "worktree", "remove", path)
		run(t, repo, "branch", "-q", "-D", branch)
		err := Restore(ctx, repo, path, branch)
		if !errors.Is(err, ErrBranchGone) {
			t.Fatalf("err = %v, want ErrBranchGone", err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("path created: %v", err)
		}
	})

	t.Run("worktree deleted", func(t *testing.T) {
		path, branch, _ := newTask(t, repo, root, 2)
		writeFile(t, filepath.Join(path, "a.txt"), "latest\n")
		run(t, path, "commit", "-q", "-am", "latest")
		tip := run(t, path, "rev-parse", "HEAD")
		// Deleted without git: metadata is stale until pruned.
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := Restore(ctx, repo, path, branch); err != nil {
			t.Fatal(err)
		}
		if got := run(t, path, "rev-parse", "HEAD"); got != tip {
			t.Errorf("HEAD = %s, want %s", got, tip)
		}
		if got := run(t, path, "symbolic-ref", "HEAD"); got != "refs/heads/"+branch {
			t.Errorf("HEAD ref = %s", got)
		}
		if got := readFile(t, filepath.Join(path, "a.txt")); got != "latest\n" {
			t.Errorf("a.txt = %q", got)
		}
	})

	t.Run("worktree present", func(t *testing.T) {
		path, branch, _ := newTask(t, repo, root, 3)
		writeFile(t, filepath.Join(path, "u.txt"), "wip\n")
		if err := Restore(ctx, repo, path, branch); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, filepath.Join(path, "u.txt")); got != "wip\n" {
			t.Errorf("u.txt = %q", got)
		}
	})
}

type userState struct {
	Files                           map[string]string
	Head, Status, Index, MainCommit string
}

func captureUser(t *testing.T, repo string) userState {
	t.Helper()
	s := userState{Files: map[string]string{}}
	err := filepath.WalkDir(repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			s.Files[p] = string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.Head = run(t, repo, "symbolic-ref", "HEAD")
	s.Status = run(t, repo, "status", "--porcelain")
	s.Index = run(t, repo, "ls-files", "--stage")
	s.MainCommit = run(t, repo, "rev-parse", "refs/heads/main")
	return s
}

// The user's checkout (on a non-default branch, with staged, unstaged and
// untracked changes) is identical before and after every operation.
func TestUserWorkdirUnchanged(t *testing.T) {
	repo := newRepo(t)
	main := run(t, repo, "rev-parse", "main")
	run(t, repo, "switch", "-q", "-c", "feature")
	writeFile(t, filepath.Join(repo, "f.txt"), "feature\n")
	run(t, repo, "add", "f.txt")
	run(t, repo, "commit", "-q", "-m", "feature")
	writeFile(t, filepath.Join(repo, "c.txt"), "staged\n")
	run(t, repo, "add", "c.txt")
	writeFile(t, filepath.Join(repo, "a.txt"), "unstaged\n")
	writeFile(t, filepath.Join(repo, "notes.txt"), "untracked\n")
	before := captureUser(t, repo)
	if !strings.Contains(before.Status, "?? notes.txt") || before.Head != "refs/heads/feature" {
		t.Fatalf("setup state wrong: %+v", before)
	}

	ctx := context.Background()
	root := filepath.Join(tempDir(t), "worktrees")
	p1, b1, base := newTask(t, repo, root, 1)
	p2, b2, _ := newTask(t, repo, root, 2)
	if base != main {
		t.Fatalf("base = %s, want main %s", base, main)
	}
	writeFile(t, filepath.Join(p1, "a.txt"), "task\n")
	run(t, p1, "commit", "-q", "-am", "task")
	writeFile(t, filepath.Join(p1, "t.txt"), "task untracked\n")
	if _, err := RoundStats(ctx, p1, b1, base); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(p2); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, repo, p2, b2); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-8 * 24 * time.Hour)
	res, err := Cleanup(ctx, repo, []Candidate{
		{Path: p1, Branch: b1, LastRoundEnded: old},
		{Path: p2, Branch: b2, LastRoundEnded: old},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 1 || res.Removed[0].Path != p2 || len(res.Dirty) != 1 || res.Dirty[0].Path != p1 {
		t.Fatalf("cleanup = %+v", res)
	}

	after := captureUser(t, repo)
	if !reflect.DeepEqual(before, after) {
		t.Errorf("user workdir changed:\nbefore %+v\nafter  %+v", before, after)
	}
	if !slices.Contains(strings.Split(run(t, repo, "branch", "--format=%(refname:short)"), "\n"), b2) {
		t.Errorf("branch %s deleted", b2)
	}
}
