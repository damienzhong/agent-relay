package plaincopy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestUpdateBaseMovesBaseForward is the data model guard for moving the
// base after put-back: what was put back leaves the list, what put-back
// does not take stays, and a file the agent changes again comes back.
func TestUpdateBaseMovesBaseForward(t *testing.T) {
	ws := newWorkspace(t)
	before := snapshot(t, ws, true)
	dir := Path(filepath.Join(tempDir(t), "copies"), 1)
	mustCreate(t, ws, dir, Options{})
	f, b := FilesDir(dir), BaseDir(dir)
	write(t, f+"/a.txt", "changed\n")
	write(t, f+"/new/deeper/n.txt", "new\n")
	rmPath(t, f+"/b.txt")
	rmPath(t, f+"/old")
	rmPath(t, f+"/docs/deep/d.md")
	symlink(t, "a.txt", f+"/agent-link")

	var left []Entry
	for _, e := range mustDiff(t, dir) {
		if !PutBackable(e) {
			left = append(left, e)
			continue
		}
		if err := UpdateBase(dir, e.Path); err != nil {
			t.Fatalf("UpdateBase(%s): %v", e.Path, err)
		}
	}
	if want := []Entry{{"agent-link", Added, Symlink, None}}; !slices.Equal(left, want) {
		t.Fatalf("not put back = %v, want %v", left, want)
	}
	if got := mustDiff(t, dir); !slices.Equal(got, left) {
		t.Errorf("Diff after put-back = %v, want %v", got, left)
	}
	if read(t, b+"/a.txt") != "changed\n" || read(t, b+"/new/deeper/n.txt") != "new\n" {
		t.Error("base/ does not hold the put-back content")
	}
	if exists(b+"/b.txt") || exists(b+"/old") || exists(b+"/docs/deep/d.md") {
		t.Error("base/ kept a deleted file, or old/ that files/ no longer has")
	}
	if !exists(b + "/docs/deep") {
		t.Error("base/ lost docs/deep, which files/ still has")
	}
	sameTree(t, "workspace", snapshot(t, ws, true), before)

	write(t, f+"/a.txt", "changed again\n")
	want := append([]Entry{{"a.txt", Modified, Regular, Regular}}, left...)
	if got := mustDiff(t, dir); !slices.Equal(got, want) {
		t.Errorf("Diff after another change = %v, want %v", got, want)
	}
}

func TestUpdateBaseWithoutClone(t *testing.T) {
	stub(t, &clonefileat, func(int, string, int, string, int) error { return unix.ENOTSUP })
	ws := newWorkspace(t)
	dir := Path(filepath.Join(tempDir(t), "copies"), 1)
	mustCreate(t, ws, dir, Options{})
	f := FilesDir(dir)
	write(t, f+"/a.txt", "changed\n")
	if err := os.Chmod(f+"/a.txt", 0o755); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2025, 6, 7, 8, 9, 10, 111213141, time.UTC)
	setMtime(t, f+"/a.txt", when)
	write(t, f+"/added.txt", "added\n")

	for _, p := range []string{"a.txt", "added.txt"} {
		if err := UpdateBase(dir, p); err != nil {
			t.Fatal(err)
		}
	}
	if entries := mustDiff(t, dir); len(entries) != 0 {
		t.Errorf("Diff = %v, want none", entries)
	}
	fi, err := os.Lstat(BaseDir(dir) + "/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 || !fi.ModTime().Equal(when) {
		t.Errorf("base/a.txt mode %v, time %v; want 0755 and %v", fi.Mode().Perm(), fi.ModTime(), when)
	}
	names, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 {
		t.Errorf("copy root holds %v, want only files and base", names)
	}
}

func TestUpdateBaseDoesNotFollowLinks(t *testing.T) {
	outside := filepath.Join(tempDir(t), "outside")
	mkdir(t, outside)
	ws := newWorkspace(t)
	symlink(t, outside, ws+"/linkdir")
	dir := Path(filepath.Join(tempDir(t), "copies"), 1)
	mustCreate(t, ws, dir, Options{})
	f := FilesDir(dir)
	// The agent replaces the workspace's link with a directory.
	rmPath(t, f+"/linkdir")
	write(t, f+"/linkdir/x.txt", "x\n")
	// And makes a link of its own.
	symlink(t, outside, f+"/agentlink")

	if want, got := []Entry{{"agentlink", Added, Symlink, None}, {"linkdir", Modified, Dir, Symlink}}, mustDiff(t, dir); !slices.Equal(got, want) {
		t.Fatalf("Diff = %v, want %v", got, want)
	}
	for _, c := range []struct {
		rel  string
		want error
	}{
		{"linkdir/x.txt", ErrUnsafePath},   // base/linkdir is a link
		{"agentlink/y.txt", ErrUnsafePath}, // files/agentlink is a link
		{"a.txt/z", ErrUnsafePath},         // a file as a directory
		{"agentlink", ErrNotRegular},
		{"", ErrBadPath},
		{".", ErrBadPath},
		{"/etc/hosts", ErrBadPath},
		{"../outside/x.txt", ErrBadPath},
		{"docs/../a.txt", ErrBadPath},
		{"docs//c.md", ErrBadPath},
	} {
		if err := UpdateBase(dir, c.rel); !errors.Is(err, c.want) {
			t.Errorf("UpdateBase(%q) = %v, want %v", c.rel, err, c.want)
		}
	}
	if names, _ := os.ReadDir(outside); len(names) != 0 {
		t.Errorf("outside directory holds %v", names)
	}
	if exists(BaseDir(dir) + "/agentlink") {
		t.Error("base/agentlink exists")
	}
}

// TestRestoreBase: undoing a put-back sets base/ back from the put-back's
// copy, so the undone changes are listed again.
func TestRestoreBase(t *testing.T) {
	ws := newWorkspace(t)
	dir := Path(filepath.Join(tempDir(t), "copies"), 1)
	mustCreate(t, ws, dir, Options{})
	f, b := FilesDir(dir), BaseDir(dir)
	write(t, f+"/docs/c.md", "changed\n")
	write(t, f+"/new/added.txt", "added\n")
	rmPath(t, f+"/b.txt")
	before := mustDiff(t, dir)

	// Put-back keeps the base version of each file it handles.
	backups := filepath.Join(tempDir(t), "putbacks", "1", "base")
	mkdir(t, backups+"/docs")
	for _, p := range []string{"docs/c.md", "b.txt"} {
		if err := unix.Clonefile(filepath.Join(b, p), filepath.Join(backups, p), unix.CLONE_NOFOLLOW); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range before {
		if err := UpdateBase(dir, e.Path); err != nil {
			t.Fatal(err)
		}
	}
	if entries := mustDiff(t, dir); len(entries) != 0 {
		t.Fatalf("Diff after put-back = %v, want none", entries)
	}

	for p, backup := range map[string]string{
		"docs/c.md":     backups + "/docs/c.md",
		"b.txt":         backups + "/b.txt",
		"new/added.txt": "", // added by the put-back: base/ had nothing
		"never/was.txt": "",
	} {
		if err := RestoreBase(dir, p, backup); err != nil {
			t.Errorf("RestoreBase(%s, %q) = %v", p, backup, err)
		}
	}
	if got := mustDiff(t, dir); !slices.Equal(got, before) {
		t.Errorf("Diff after undo = %v, want %v", got, before)
	}

	symlink(t, backups+"/b.txt", backups+"/link")
	if err := RestoreBase(dir, "b.txt", backups+"/link"); !errors.Is(err, ErrNotRegular) {
		t.Errorf("RestoreBase from a link = %v, want ErrNotRegular", err)
	}
	if err := RestoreBase(dir, "b.txt", "putbacks/1/base/b.txt"); !errors.Is(err, ErrBadPath) {
		t.Errorf("RestoreBase from a relative path = %v, want ErrBadPath", err)
	}
	if err := RestoreBase(dir, "docs/deep/d.md", backups+"/docs/missing.md"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("RestoreBase from a missing file = %v, want not exist", err)
	}
}
