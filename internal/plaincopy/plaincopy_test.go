package plaincopy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCreateClonesWorkspaceTwice(t *testing.T) {
	ws := newWorkspace(t)
	mkfifo(t, ws+"/pipe")
	before := snapshot(t, ws, true)
	copies := filepath.Join(tempDir(t), "copies")
	dir := Path(copies, 7)

	res := mustCreate(t, ws, dir, Options{})
	if !res.Cloned || len(res.Skipped) != 0 || res.Rebuilt {
		t.Fatalf("Create = %+v, want cloned with nothing skipped", res)
	}
	want := snapshot(t, ws, false)
	sameTree(t, "files/", snapshot(t, FilesDir(dir), false), want)
	sameTree(t, "base/", snapshot(t, BaseDir(dir), false), want)
	sameTree(t, "workspace", snapshot(t, ws, true), before)

	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o700 {
		t.Errorf("copy dir mode = %v, want 0700", perm)
	}
	names, err := os.ReadDir(copies)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || names[0].Name() != "7" {
		t.Errorf("copies/ holds %v, want only 7", names)
	}
}

func TestCreateRefuses(t *testing.T) {
	ws := newWorkspace(t)
	copies := filepath.Join(tempDir(t), "copies")
	dir := Path(copies, 1)
	mustCreate(t, ws, dir, Options{})

	if _, err := Create(ws, dir, Options{}); !errors.Is(err, ErrExists) {
		t.Errorf("second Create: err = %v, want ErrExists", err)
	}
	if _, err := Create(ws, filepath.Join(ws, "copies", "2"), Options{}); err == nil || !strings.Contains(err.Error(), "inside workspace") {
		t.Errorf("Create inside the workspace: err = %v", err)
	}
	if _, err := Create(ws+"/a.txt", Path(copies, 3), Options{}); err == nil {
		t.Error("Create from a file succeeded")
	}
	link := filepath.Join(tempDir(t), "ws-link")
	symlink(t, ws, link)
	if _, err := Create(link, Path(copies, 4), Options{}); err == nil {
		t.Error("Create from a symbolic link succeeded")
	}
	for _, bad := range []string{"", ".", "/abs", "../x", "a/../b", "a//b", "./a", "a/"} {
		if _, err := Create(ws, Path(copies, 5), Options{Skip: []string{bad}}); !errors.Is(err, ErrBadPath) {
			t.Errorf("Skip %q: err = %v, want ErrBadPath", bad, err)
		}
	}
	for _, n := range []int{3, 4, 5} {
		if exists(Path(copies, n)) {
			t.Errorf("refused Create left %s", Path(copies, n))
		}
	}
}

func TestCreateSkipsPaths(t *testing.T) {
	ws := newWorkspace(t)
	const hook = ".kiro/hooks/agentrelay-ide-notify.kiro.hook"
	write(t, ws+"/"+hook, `{"name":"notify"}`)
	write(t, ws+"/.kiro/hooks/mine.kiro.hook", `{"name":"mine"}`)
	write(t, ws+"/skipdir/inner/x.txt", "x")
	outside := filepath.Join(tempDir(t), "outside")
	write(t, outside+"/hooks/target", "keep")
	symlink(t, outside, ws+"/linked")
	before := snapshot(t, ws, true)
	dir := Path(filepath.Join(tempDir(t), "copies"), 1)

	mustCreate(t, ws, dir, Options{Skip: []string{hook, "skipdir", "missing/file", "linked/hooks/target"}})
	for _, tree := range []string{FilesDir(dir), BaseDir(dir)} {
		for _, gone := range []string{hook, "skipdir"} {
			if exists(filepath.Join(tree, gone)) {
				t.Errorf("%s/%s exists", tree, gone)
			}
		}
		if read(t, tree+"/.kiro/hooks/mine.kiro.hook") != `{"name":"mine"}` {
			t.Errorf("%s lost a hook that was not skipped", tree)
		}
		if fi, err := os.Lstat(tree + "/linked"); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			t.Errorf("%s/linked is not a symbolic link: %v", tree, err)
		}
	}
	if read(t, outside+"/hooks/target") != "keep" {
		t.Error("skipping a path through a symbolic link removed the target")
	}
	sameTree(t, "workspace", snapshot(t, ws, true), before)
	if entries := mustDiff(t, dir); len(entries) != 0 {
		t.Errorf("Diff = %v, want none", entries)
	}
}

func TestCreateFallsBackToRegularCopy(t *testing.T) {
	stub(t, &clonefile, func(string, string, int) error { return unix.ENOTSUP })
	ws := newWorkspace(t)
	outside := filepath.Join(tempDir(t), "outside")
	write(t, outside+"/secret.txt", "s3cret")
	symlink(t, outside, ws+"/link-abs")
	symlink(t, "nowhere", ws+"/dangling")
	if err := os.Chmod(ws+"/a.txt", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ws+"/b.txt", 0o600); err != nil {
		t.Fatal(err)
	}
	agePaths(t, ws)
	want := snapshot(t, ws, false)
	mkfifo(t, ws+"/pipe")
	mkfifo(t, ws+"/docs/pipe2")
	before := snapshot(t, ws, true)
	dir := Path(filepath.Join(tempDir(t), "copies"), 2)

	res := mustCreate(t, ws, dir, Options{})
	if res.Cloned {
		t.Error("Cloned = true, want a regular copy")
	}
	if !slices.Equal(res.Skipped, []string{"docs/pipe2", "pipe"}) {
		t.Errorf("Skipped = %v, want the two FIFOs", res.Skipped)
	}
	sameTree(t, "files/", snapshot(t, FilesDir(dir), false), want)
	sameTree(t, "base/", snapshot(t, BaseDir(dir), false), want)
	sameTree(t, "workspace", snapshot(t, ws, true), before)
	if entries := mustDiff(t, dir); len(entries) != 0 {
		t.Errorf("Diff = %v, want none", entries)
	}
}

func TestCreateChecksFreeSpace(t *testing.T) {
	ws := newWorkspace(t)
	copies := filepath.Join(tempDir(t), "copies")
	var statfsCalls int
	full := func(_ string, st *unix.Statfs_t) error {
		statfsCalls++
		*st = unix.Statfs_t{Bsize: 4096, Bavail: 3}
		return nil
	}
	stub(t, &statfs, full)

	t.Run("regular copy", func(t *testing.T) {
		stub(t, &clonefile, func(string, string, int) error { return unix.EXDEV })
		dir := Path(copies, 1)
		_, err := Create(ws, dir, Options{})
		if !errors.Is(err, ErrNoSpace) {
			t.Fatalf("err = %v, want ErrNoSpace", err)
		}
		if !strings.Contains(err.Error(), "free") {
			t.Errorf("error %q does not give the numbers", err)
		}
		if exists(dir) || exists(filepath.Join(copies, ".1.partial")) {
			t.Error("a refused Create left files behind")
		}
	})
	t.Run("clone needs no space", func(t *testing.T) {
		statfsCalls = 0
		res := mustCreate(t, ws, Path(copies, 2), Options{})
		if !res.Cloned || statfsCalls != 0 {
			t.Errorf("Cloned = %v after %d statfs calls, want a clone without a space check", res.Cloned, statfsCalls)
		}
	})
	t.Run("clone out of space", func(t *testing.T) {
		stub(t, &clonefile, func(string, string, int) error { return unix.ENOSPC })
		if _, err := Create(ws, Path(copies, 3), Options{}); !errors.Is(err, ErrNoSpace) {
			t.Errorf("err = %v, want ErrNoSpace", err)
		}
	})
}

// TestCreateFromGitRepoTreatedAsPlain is the data model guard for a git
// repository the owner chose to treat as a plain folder: the copy is a
// cloned directory and the repository gets no worktree and no ar/* branch,
// even when the agent runs git in the copy.
func TestCreateFromGitRepoTreatedAsPlain(t *testing.T) {
	gitEnv(t)
	repo := filepath.Join(tempDir(t), "notes")
	write(t, repo+"/note.md", "note\n")
	write(t, repo+"/sub/todo.md", "todo\n")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "init", "-q")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "init")
	head := git(t, repo, "rev-parse", "HEAD")
	before := snapshot(t, repo, true)
	dir := Path(filepath.Join(tempDir(t), "copies"), 9)

	res := mustCreate(t, repo, dir, Options{})
	if !res.Cloned {
		t.Error("Cloned = false")
	}
	files := FilesDir(dir)
	write(t, files+"/note.md", "changed by the agent\n")
	git(t, files, "checkout", "-q", "-b", "ar/9/task")
	git(t, files, "commit", "-qam", "agent")

	var putBack []string
	for _, e := range mustDiff(t, dir) {
		if PutBackable(e) {
			putBack = append(putBack, e.Path)
		}
	}
	if !slices.Equal(putBack, []string{"note.md"}) {
		t.Errorf("put-back candidates = %v, want only note.md", putBack)
	}

	sameTree(t, "repository", snapshot(t, repo, true), before)
	if refs := git(t, repo, "for-each-ref", "--format=%(refname)", "refs/heads/"); refs != "refs/heads/main" {
		t.Errorf("repository branches = %q, want only main", refs)
	}
	if got := git(t, repo, "rev-parse", "refs/heads/main"); got != head {
		t.Errorf("main moved from %s to %s", head, got)
	}
	if n := strings.Count(git(t, repo, "worktree", "list", "--porcelain"), "worktree "); n != 1 {
		t.Errorf("repository has %d worktrees, want 1", n)
	}
	if exists(repo + "/.git/worktrees") {
		t.Error(".git/worktrees exists")
	}
}

func TestRestoreUsesExistingCopy(t *testing.T) {
	ws := newWorkspace(t)
	dir := Path(filepath.Join(tempDir(t), "copies"), 1)
	mustCreate(t, ws, dir, Options{})
	write(t, FilesDir(dir)+"/a.txt", "agent edit\n")
	write(t, ws+"/a.txt", "owner edit\n")

	res, err := Restore(ws, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rebuilt {
		t.Error("Rebuilt = true for an existing copy")
	}
	if got := read(t, FilesDir(dir)+"/a.txt"); got != "agent edit\n" {
		t.Errorf("files/a.txt = %q, want the agent's edit", got)
	}
	if got := read(t, BaseDir(dir)+"/a.txt"); got != "alpha\n" {
		t.Errorf("base/a.txt = %q, want the content at copy time", got)
	}
}

func TestRestoreRebuildsMissingCopy(t *testing.T) {
	ws := newWorkspace(t)
	const hook = ".kiro/hooks/agentrelay-ide-notify.kiro.hook"
	write(t, ws+"/"+hook, "{}")
	opt := Options{Skip: []string{hook}}
	dir := Path(filepath.Join(tempDir(t), "copies"), 1)
	mustCreate(t, ws, dir, opt)
	if err := os.RemoveAll(dir); err != nil { // cleaned up
		t.Fatal(err)
	}
	write(t, ws+"/a.txt", "owner edit\n")
	if err := os.Remove(ws + "/b.txt"); err != nil {
		t.Fatal(err)
	}

	res, err := Restore(ws, dir, opt)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Rebuilt || !res.Cloned {
		t.Errorf("Restore = %+v, want a rebuilt clone", res)
	}
	for _, tree := range []string{FilesDir(dir), BaseDir(dir)} {
		if got := read(t, tree+"/a.txt"); got != "owner edit\n" {
			t.Errorf("%s/a.txt = %q, want the workspace's current content", tree, got)
		}
		if exists(tree+"/b.txt") || exists(tree+"/"+hook) {
			t.Errorf("%s has b.txt or the skipped hook", tree)
		}
	}
	if entries := mustDiff(t, dir); len(entries) != 0 {
		t.Errorf("Diff = %v, want none", entries)
	}
}

func TestRestoreRefusesIncompleteCopy(t *testing.T) {
	ws := newWorkspace(t)
	dir := Path(filepath.Join(tempDir(t), "copies"), 1)
	mustCreate(t, ws, dir, Options{})
	write(t, FilesDir(dir)+"/a.txt", "agent edit\n")
	if err := os.RemoveAll(BaseDir(dir)); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ws, dir, Options{}); !errors.Is(err, ErrIncomplete) {
		t.Errorf("err = %v, want ErrIncomplete", err)
	}
	if got := read(t, FilesDir(dir)+"/a.txt"); got != "agent edit\n" {
		t.Errorf("files/a.txt = %q, want the agent's edit kept", got)
	}
}

func TestMeasure(t *testing.T) {
	ws := newWorkspace(t)
	mkfifo(t, ws+"/pipe")
	outside := filepath.Join(tempDir(t), "outside")
	write(t, outside+"/big.bin", strings.Repeat("x", 1<<20))
	symlink(t, outside, ws+"/link-abs")

	got, err := Measure(ws)
	if err != nil {
		t.Fatal(err)
	}
	// a, b, c, d, e, link-rel, pipe, link-abs; docs, docs/deep, old, empty.
	want := Stats{Files: 8, Dirs: 4, Bytes: int64(len("alpha\nbravo\ncharlie\ndelta\necho\n"))}
	if got != want {
		t.Errorf("Measure = %+v, want %+v", got, want)
	}
	for _, c := range []struct {
		s    Stats
		over bool
	}{
		{Stats{Files: MaxFiles, Bytes: MaxBytes}, false},
		{Stats{Files: MaxFiles + 1}, true},
		{Stats{Bytes: MaxBytes + 1}, true},
	} {
		if c.s.OverLimit() != c.over {
			t.Errorf("%+v.OverLimit() = %v", c.s, !c.over)
		}
	}
	if MaxFiles != 100_000 || MaxBytes != 5_000_000_000 {
		t.Errorf("limits = %d files, %d bytes; P22 set 100,000 files and 5GB", MaxFiles, MaxBytes)
	}
}
