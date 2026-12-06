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

// looseObjects lists the loose objects under an object directory.
func looseObjects(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if parts := strings.Split(rel, string(filepath.Separator)); !d.IsDir() && len(parts) == 2 && looseDirRE.MatchString(parts[0]) {
			out = append(out, parts[0]+parts[1])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// With GIT_OBJECT_DIRECTORY, the AI's commits and AgentRelay's own writes
// (statistics, the automatic commit) go only into the task's object
// directory; the user's git cannot read the branch until MergeObjects
// copies them in, after which the whole repository passes git fsck.
func TestObjectDirIsolation(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 1)
	ctx := context.Background()
	shared := filepath.Join(repo, ".git", "objects")
	sharedBefore := looseObjects(t, shared)

	writeFile(t, filepath.Join(c.Path, "b.txt"), "b\n")
	ai(t, c, "add", "b.txt")
	ai(t, c, "commit", "-q", "-m", "ai")
	aiCommit := ai(t, c, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(c.Path, "u.txt"), "u\n")
	if _, err := c.Stats(ctx); err != nil {
		t.Fatal(err)
	}
	auto, err := c.AutoCommit(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	task := looseObjects(t, c.ObjectDir)
	for _, obj := range []string{aiCommit, auto, ai(t, c, "rev-parse", auto+"^{tree}"), ai(t, c, "rev-parse", auto+":u.txt")} {
		if !slices.Contains(task, obj) || sharedHas(repo, obj) {
			t.Errorf("%s: in task dir %v, in shared store %v", obj, slices.Contains(task, obj), sharedHas(repo, obj))
		}
	}
	if got := looseObjects(t, shared); !reflect.DeepEqual(got, sharedBefore) {
		t.Errorf("shared store changed before merge: %v", got)
	}
	if err := runErr(repo, "log", "--oneline", c.Branch); err == nil {
		t.Error("user's git read the branch before the merge")
	}

	if err := c.MergeObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if got := run(t, repo, "show", c.Branch+":u.txt"); got != "u" {
		t.Errorf("u.txt via the user's git = %q", got)
	}
	run(t, repo, "fsck", "--no-progress")
	if err := c.MergeObjects(ctx); err != nil {
		t.Errorf("second merge: %v", err)
	}
}

// Objects the AI packed in its object directory (git repack, or a fetch
// that keeps a pack) are merged as packs: .pack and .idx land in the shared
// store and the user's git reads the branch from them.
func TestMergeObjectsCopiesPacks(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 1)
	ctx := context.Background()
	writeFile(t, filepath.Join(c.Path, "p.txt"), "packed\n")
	ai(t, c, "add", "p.txt")
	ai(t, c, "commit", "-q", "-m", "ai")
	ai(t, c, "repack", "-q", "-d", "-l")
	packs, err := filepath.Glob(filepath.Join(c.ObjectDir, "pack", "pack-*.pack"))
	if err != nil || len(packs) != 1 || len(looseObjects(t, c.ObjectDir)) != 0 {
		t.Fatalf("control: packs %v, loose %v", packs, looseObjects(t, c.ObjectDir))
	}
	base := strings.TrimSuffix(filepath.Base(packs[0]), ".pack")

	for range 2 { // the second merge finds both files already there
		if err := c.MergeObjects(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, ext := range []string{".pack", ".idx"} {
		if !exists(filepath.Join(repo, ".git", "objects", "pack", base+ext)) {
			t.Errorf("%s%s not in the shared store", base, ext)
		}
	}
	if got := run(t, repo, "show", c.Branch+":p.txt"); got != "packed" {
		t.Errorf("p.txt via the user's git = %q", got)
	}
}

// An object in the task's object directory whose content does not match
// its name (the swap from task 1, P14) fails git fsck: MergeObjects returns
// ErrObjectsCorrupt and copies nothing. With the object restored it merges.
func TestMergeRejectsCorruptObject(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 1)
	ctx := context.Background()
	writeFile(t, filepath.Join(c.Path, "b.txt"), "good\n")
	ai(t, c, "add", "b.txt")
	ai(t, c, "commit", "-q", "-m", "ai")
	commit := ai(t, c, "rev-parse", "HEAD")
	good := ai(t, c, "rev-parse", "HEAD:b.txt")
	evilFile := filepath.Join(tempDir(t), "evil")
	writeFile(t, evilFile, "evil\n")
	evil := ai(t, c, "hash-object", "-w", evilFile)
	goodPath := filepath.Join(c.ObjectDir, good[:2], good[2:])
	goodData := readFile(t, goodPath)
	if err := os.Chmod(goodPath, 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, goodPath, readFile(t, filepath.Join(c.ObjectDir, evil[:2], evil[2:])))
	if got := ai(t, c, "show", "HEAD:b.txt"); got != "evil" {
		t.Fatalf("control: swapped object reads %q", got)
	}
	sharedBefore := looseObjects(t, filepath.Join(repo, ".git", "objects"))

	err := c.MergeObjects(ctx)
	if !errors.Is(err, ErrObjectsCorrupt) {
		t.Fatalf("err = %v, want ErrObjectsCorrupt", err)
	}
	if got := looseObjects(t, filepath.Join(repo, ".git", "objects")); !reflect.DeepEqual(got, sharedBefore) || sharedHas(repo, commit) {
		t.Errorf("objects copied despite fsck failure")
	}
	res, err := Cleanup(ctx, []Candidate{{Copy: c, LastActivity: now.Add(-8 * 24 * time.Hour)}}, now)
	if !errors.Is(err, ErrObjectsCorrupt) || len(res.Removed) != 0 || !exists(c.ObjectDir) {
		t.Errorf("cleanup of a corrupt copy = %+v, %v", res, err)
	}

	writeFile(t, goodPath, goodData)
	if err := c.MergeObjects(ctx); err != nil {
		t.Fatalf("restored: %v", err)
	}
	if !sharedHas(repo, commit) {
		t.Error("restored objects not merged")
	}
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
			s.Files[p] = readFile(t, p)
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
	app := tempDir(t)
	c1, c2 := newCopy(t, repo, app, 1), newCopy(t, repo, app, 2)
	if c1.Base != main {
		t.Fatalf("base = %s, want main %s", c1.Base, main)
	}
	writeFile(t, filepath.Join(c1.Path, "a.txt"), "task\n")
	ai(t, c1, "commit", "-q", "-am", "task")
	writeFile(t, filepath.Join(c1.Path, "t.txt"), "task untracked\n")
	writeFile(t, filepath.Join(c2.Path, "t.txt"), "round 1\n")
	if _, err := c1.Stats(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c1.MergeObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c2.AutoCommit(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := c2.MergeObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(c2.Path); err != nil {
		t.Fatal(err)
	}
	if err := c2.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-8 * 24 * time.Hour)
	res, err := Cleanup(ctx, []Candidate{{Copy: c1, LastActivity: old}, {Copy: c2, LastActivity: old}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 1 || res.Removed[0].Number != 2 || len(res.Kept) != 1 || res.Kept[0].Reason != KeepDirty {
		t.Fatalf("cleanup = %+v", res)
	}

	if after := captureUser(t, repo); !reflect.DeepEqual(before, after) {
		t.Errorf("user workdir changed:\nbefore %+v\nafter  %+v", before, after)
	}
	if !branchExists(t, repo, c2.Branch) {
		t.Errorf("branch %s deleted", c2.Branch)
	}
}
