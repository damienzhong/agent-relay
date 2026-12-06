package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// A round that ends normally: uncommitted, deleted and untracked changes
// are committed to the branch with the round's message and the user's
// global identity, ignored files are not, and the worktree is clean as the
// executor's git sees it.
func TestAutoCommit(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 5)
	ctx := context.Background()
	if got, err := c.AutoCommit(ctx, 1); err != nil || got != "" {
		t.Fatalf("nothing to commit: %q, %v", got, err)
	}
	writeFile(t, filepath.Join(c.Path, "a.txt"), "changed\n")
	os.Remove(filepath.Join(c.Path, "c.txt"))
	writeFile(t, filepath.Join(c.Path, "new.txt"), "untracked\n")
	writeFile(t, filepath.Join(c.Path, ".gitignore"), "*.log\n")
	writeFile(t, filepath.Join(c.Path, "build.log"), "ignored\n")
	tip := ai(t, c, "rev-parse", "HEAD")

	commit, err := c.AutoCommit(ctx, 2)
	if err != nil || commit == "" {
		t.Fatalf("AutoCommit = %q, %v", commit, err)
	}
	if got := ai(t, c, "rev-parse", "refs/heads/"+c.Branch); got != commit {
		t.Errorf("branch = %s, want %s", got, commit)
	}
	want := tip + "\nRelay Test <relay-test@example.invalid>\nRelay Test <relay-test@example.invalid>\nagentrelay: #5 第 2 轮"
	if got := ai(t, c, "log", "-1", "--format=%P%n%an <%ae>%n%cn <%ce>%n%s", commit); got != want {
		t.Errorf("commit:\n%s\nwant\n%s", got, want)
	}
	if got := ai(t, c, "ls-tree", "--name-only", commit); got != ".gitignore\na.txt\nnew.txt" {
		t.Errorf("tree = %q", got)
	}
	if got := ai(t, c, "status", "--porcelain"); got != "" {
		t.Errorf("worktree not clean: %q", got)
	}
	if exists(filepath.Join(c.adminDir(), "index.lock")) {
		t.Error("index.lock left behind")
	}
	st, err := c.Stats(ctx)
	if err != nil || st.Dirty || st.Commits != 1 {
		t.Errorf("stats after commit = %+v, %v", st, err)
	}
	if got, err := c.AutoCommit(ctx, 3); err != nil || got != "" {
		t.Errorf("second AutoCommit = %q, %v", got, err)
	}
}

// Without user.name and user.email in the global config the automatic
// commit is by AgentRelay.
func TestAutoCommitFallbackIdentity(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 1)
	t.Setenv("HOME", tempDir(t))
	writeFile(t, filepath.Join(c.Path, "n.txt"), "n\n")
	commit, err := c.AutoCommit(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := ai(t, c, "log", "-1", "--format=%an <%ae>|%cn <%ce>", commit); got != "AgentRelay <agentrelay@localhost>|AgentRelay <agentrelay@localhost>" {
		t.Errorf("identity = %q", got)
	}
}

// A stopped round is not committed (the package is not called), its
// uncommitted and untracked changes and the AI's own commit stay, and
// nothing reaches the remote; the operations that still run (object merge,
// statistics, cleanup of the idle copy) do not change that.
func TestStopKeepsBranchAndChanges(t *testing.T) {
	repo := newRepo(t)
	bare := filepath.Join(tempDir(t), "remote.git")
	run(t, repo, "init", "-q", "--bare", bare)
	run(t, repo, "remote", "add", "origin", bare)
	run(t, repo, "push", "-q", "origin", "main")
	remoteBefore := run(t, bare, "for-each-ref")
	ctx := context.Background()

	c := newCopy(t, repo, tempDir(t), 1)
	writeFile(t, filepath.Join(c.Path, "d.txt"), "done\n")
	ai(t, c, "add", "d.txt")
	ai(t, c, "commit", "-q", "-m", "work")
	tip := ai(t, c, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(c.Path, "c.txt"), "changed\n")
	writeFile(t, filepath.Join(c.Path, "u.txt"), "untracked\n")

	if err := c.MergeObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if st, err := c.Stats(ctx); err != nil || !st.Dirty {
		t.Fatalf("stats = %+v, %v", st, err)
	}
	res, err := Cleanup(ctx, []Candidate{{Copy: c, LastActivity: now.Add(-30 * 24 * time.Hour)}}, now)
	if err != nil || len(res.Kept) != 1 || res.Kept[0].Reason != KeepDirty {
		t.Fatalf("cleanup = %+v, %v", res, err)
	}

	if got := run(t, repo, "rev-parse", "refs/heads/"+c.Branch); got != tip {
		t.Errorf("branch = %s, want the AI's commit %s", got, tip)
	}
	if got := readFile(t, filepath.Join(c.Path, "c.txt")); got != "changed\n" {
		t.Errorf("c.txt = %q", got)
	}
	if got := ai(t, c, "status", "--porcelain"); got != "M c.txt\n?? u.txt" {
		t.Errorf("status = %q", got)
	}
	if got := run(t, bare, "for-each-ref"); got != remoteBefore {
		t.Errorf("remote refs changed:\nbefore %s\nafter  %s", remoteBefore, got)
	}
}

func TestCleanup(t *testing.T) {
	repo := newRepo(t)
	app := tempDir(t)
	ctx := context.Background()
	var cs []Candidate
	for i := 1; i <= 6; i++ {
		c := newCopy(t, repo, app, i)
		inbox := filepath.Join(app, "inbox", fmt.Sprint(i))
		if err := os.MkdirAll(inbox, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(inbox, "1-1-photo.png"), "png")
		cs = append(cs, Candidate{Copy: c, InboxDir: inbox, LastActivity: now.Add(-8 * 24 * time.Hour)})
	}
	// 1: clean, with an AI commit whose objects are only in its object directory.
	writeFile(t, filepath.Join(cs[0].Path, "w.txt"), "work\n")
	ai(t, cs[0].Copy, "add", "w.txt")
	ai(t, cs[0].Copy, "commit", "-q", "-m", "work")
	tip1 := ai(t, cs[0].Copy, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(cs[1].Path, "u.txt"), "keep me\n") // 2: dirty
	cs[2].LastActivity = now.Add(-6 * 24 * time.Hour)             // 3: put back 6 days ago
	cs[3].LastActivity = now.Add(-RetentionPeriod)                // 4: exactly 7 days
	cs[4].Busy = true                                             // 5: queued round
	cs[5].UndoWindow = true                                       // 6: put back can be undone

	res, err := Cleanup(ctx, cs, now)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Removed, cs[:1]) {
		t.Errorf("removed = %+v", res.Removed)
	}
	wantKept := []Kept{{Candidate: cs[1], Reason: KeepDirty}, {Candidate: cs[4], Reason: KeepBusy}, {Candidate: cs[5], Reason: KeepUndoWindow}}
	if !reflect.DeepEqual(res.Kept, wantKept) {
		t.Errorf("kept = %+v", res.Kept)
	}
	gone := cs[0]
	for _, p := range []string{gone.Path, gone.InboxDir, gone.ObjectDir, gone.adminDir()} {
		if exists(p) {
			t.Errorf("%s still present", p)
		}
	}
	if strings.Contains(run(t, repo, "worktree", "list"), gone.Path+" ") {
		t.Error("removed worktree still registered")
	}
	// Merged before the object directory went: the user's git reads the branch.
	if got := run(t, repo, "show", gone.Branch+":w.txt"); got != "work" || run(t, repo, "rev-parse", gone.Branch) != tip1 {
		t.Errorf("branch content after cleanup = %q", got)
	}
	for _, c := range cs[1:] {
		for _, p := range []string{c.Path, c.InboxDir, c.ObjectDir} {
			if !exists(p) {
				t.Errorf("#%d: %s removed", c.Number, p)
			}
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
	app := tempDir(t)
	ctx := context.Background()

	t.Run("branch gone", func(t *testing.T) {
		c := newCopy(t, repo, app, 1)
		run(t, repo, "worktree", "remove", c.Path)
		run(t, repo, "branch", "-q", "-D", c.Branch)
		if err := c.Restore(ctx); !errors.Is(err, ErrBranchGone) {
			t.Fatalf("err = %v, want ErrBranchGone", err)
		}
		if exists(c.Path) {
			t.Error("path created")
		}
	})

	t.Run("worktree deleted", func(t *testing.T) {
		c := newCopy(t, repo, app, 2)
		writeFile(t, filepath.Join(c.Path, "a.txt"), "latest\n")
		ai(t, c, "commit", "-q", "-am", "latest") // objects only in the object directory
		tip := ai(t, c, "rev-parse", "HEAD")
		if err := os.RemoveAll(c.Path); err != nil { // deleted without git: stale metadata
			t.Fatal(err)
		}
		if err := c.Restore(ctx); err != nil {
			t.Fatal(err)
		}
		if got := ai(t, c, "rev-parse", "HEAD"); got != tip {
			t.Errorf("HEAD = %s, want %s", got, tip)
		}
		if got := ai(t, c, "symbolic-ref", "HEAD"); got != "refs/heads/"+c.Branch {
			t.Errorf("HEAD ref = %s", got)
		}
		if got := readFile(t, filepath.Join(c.Path, "a.txt")); got != "latest\n" {
			t.Errorf("a.txt = %q", got)
		}
	})

	t.Run("after cleanup", func(t *testing.T) {
		c := newCopy(t, repo, app, 3)
		writeFile(t, filepath.Join(c.Path, "w.txt"), "w\n")
		if _, err := c.AutoCommit(ctx, 1); err != nil {
			t.Fatal(err)
		}
		res, err := Cleanup(ctx, []Candidate{{Copy: c, LastActivity: now.Add(-8 * 24 * time.Hour)}}, now)
		if err != nil || len(res.Removed) != 1 || exists(c.ObjectDir) {
			t.Fatalf("cleanup = %+v, %v", res, err)
		}
		if err := c.Restore(ctx); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, filepath.Join(c.Path, "w.txt")); got != "w\n" {
			t.Errorf("w.txt = %q", got)
		}
		if !exists(filepath.Join(c.ObjectDir, "info", "alternates")) {
			t.Error("object directory not recreated")
		}
	})

	t.Run("worktree present", func(t *testing.T) {
		c := newCopy(t, repo, app, 4)
		writeFile(t, filepath.Join(c.Path, "u.txt"), "wip\n")
		if err := c.Restore(ctx); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, filepath.Join(c.Path, "u.txt")); got != "wip\n" {
			t.Errorf("u.txt = %q", got)
		}
	})
}
