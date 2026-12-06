package plaincopy

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// TestDiffEmptyAfterClone: an untouched copy has no changes, although
// cloning gives directories new modification times.
func TestDiffEmptyAfterClone(t *testing.T) {
	ws := newWorkspace(t)
	mkfifo(t, ws+"/pipe")
	dir := Path(filepath.Join(tempDir(t), "copies"), 1)
	mustCreate(t, ws, dir, Options{})
	setMtime(t, FilesDir(dir)+"/docs", time.Now())
	setMtime(t, BaseDir(dir)+"/empty", past)
	f, err := os.Lstat(FilesDir(dir) + "/docs")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Lstat(BaseDir(dir) + "/docs")
	if err != nil {
		t.Fatal(err)
	}
	if f.ModTime().Equal(b.ModTime()) {
		t.Fatal("directory times are equal; the test needs them to differ")
	}

	if entries := mustDiff(t, dir); len(entries) != 0 {
		t.Errorf("Diff = %v, want none", entries)
	}
	if dirty, err := Dirty(dir); err != nil || dirty {
		t.Errorf("Dirty = %v, %v; want false", dirty, err)
	}
}

func TestDiffListsChanges(t *testing.T) {
	ws := newWorkspace(t)
	write(t, ws+"/same-size.txt", "12345\n")
	write(t, ws+"/touched.txt", "same\n")
	write(t, ws+"/became-link.txt", "file\n")
	write(t, ws+"/became-dir", "file\n")
	write(t, ws+"/became-file/inner.txt", "inner\n")
	mkfifo(t, ws+"/pipe-kept")
	mkfifo(t, ws+"/pipe-to-socket")
	agePaths(t, ws)
	outside := filepath.Join(tempDir(t), "outside")
	write(t, outside+"/secret.txt", "s3cret")
	dir := Path(filepath.Join(tempDir(t), "copies"), 1)
	mustCreate(t, ws, dir, Options{})

	f := FilesDir(dir)
	write(t, f+"/a.txt", "alpha, longer now\n")
	write(t, f+"/same-size.txt", "54321\n")
	setMtime(t, f+"/touched.txt", time.Now())
	rmPath(t, f+"/b.txt")
	rmPath(t, f+"/old")
	write(t, f+"/new/sub/n.txt", "new\n")
	write(t, f+"/docs/added.md", "added\n")
	rmPath(t, f+"/link-rel")
	symlink(t, "docs/deep/d.md", f+"/link-rel")
	symlink(t, outside, f+"/new-link")
	mkfifo(t, f+"/new-pipe")
	rmPath(t, f+"/became-link.txt")
	symlink(t, "a.txt", f+"/became-link.txt")
	rmPath(t, f+"/became-dir")
	write(t, f+"/became-dir/inside.txt", "x\n")
	rmPath(t, f+"/became-file")
	write(t, f+"/became-file", "x\n")
	mkdir(t, f+"/new-empty-dir")
	rmPath(t, f+"/empty")
	rmPath(t, f+"/pipe-to-socket")
	t.Chdir(f) // a socket path relative to the copy stays under the 104-byte limit
	l, err := net.Listen("unix", "pipe-to-socket")
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()

	want := []Entry{
		{"a.txt", Modified, Regular, Regular},
		{"b.txt", Deleted, None, Regular},
		{"became-dir", Modified, Dir, Regular},
		{"became-file", Modified, Regular, Dir},
		{"became-link.txt", Modified, Symlink, Regular},
		{"docs/added.md", Added, Regular, None},
		{"link-rel", Modified, Symlink, Symlink},
		{"new-link", Added, Symlink, None},
		{"new-pipe", Added, Other, None},
		{"new/sub/n.txt", Added, Regular, None},
		{"old/e.txt", Deleted, None, Regular},
		{"pipe-to-socket", Modified, Other, Other},
		{"same-size.txt", Modified, Regular, Regular},
	}
	if got := mustDiff(t, dir); !slices.Equal(got, want) {
		t.Errorf("Diff =\n%v\nwant\n%v", got, want)
	}
	if dirty, err := Dirty(dir); err != nil || !dirty {
		t.Errorf("Dirty = %v, %v; want true", dirty, err)
	}
}

// TestDiffMatchesFoldedNames: on a volume that folds case and Unicode
// normalization, a file rewritten under another spelling of its name is one
// modification, not a deletion plus an addition that put-back would apply
// to the same file.
func TestDiffMatchesFoldedNames(t *testing.T) {
	const nfd, nfc = "cafe\u0301.txt", "caf\u00e9.txt"
	ws := filepath.Join(tempDir(t), "ws")
	write(t, ws+"/Readme.md", "readme\n")
	write(t, ws+"/ABC.txt", "abc\n")
	write(t, ws+"/Same.txt", "same\n")
	write(t, ws+"/"+nfd, "cafe\n")
	agePaths(t, ws)
	dir := Path(filepath.Join(tempDir(t), "copies"), 1)
	mustCreate(t, ws, dir, Options{})
	f := FilesDir(dir)
	if !exists(f+"/README.MD") || !exists(f+"/"+nfc) {
		t.Skip("the temp volume does not fold case and normalization")
	}

	for _, r := range []struct{ from, to, content string }{
		{"Readme.md", "README.md", "readme, edited\n"}, // new spelling sorts first
		{"ABC.txt", "abc.txt", "abc, edited\n"},        // old spelling sorts first
		{"Same.txt", "SAME.txt", "same\n"},             // same content
		{nfd, nfc, "café, edited\n"},
	} {
		rmPath(t, f+"/"+r.from)
		write(t, f+"/"+r.to, r.content)
	}
	names, err := os.ReadDir(f)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range names {
		got = append(got, n.Name())
	}
	if !slices.Equal(got, []string{"README.md", "SAME.txt", "abc.txt", nfc}) {
		t.Fatalf("files/ holds %q; the renames did not take", got)
	}

	want := []Entry{
		{"ABC.txt", Modified, Regular, Regular},
		{"README.md", Modified, Regular, Regular},
		{nfd, Modified, Regular, Regular},
	}
	if entries := mustDiff(t, dir); !slices.Equal(entries, want) {
		t.Errorf("Diff =\n%q\nwant\n%q", entries, want)
	}
	// Moving base/ forward works under the spelling Diff reported.
	for _, e := range want {
		if err := UpdateBase(dir, e.Path); err != nil {
			t.Fatal(err)
		}
	}
	if entries := mustDiff(t, dir); len(entries) != 0 {
		t.Errorf("Diff after UpdateBase = %q, want none", entries)
	}
}

func TestPutBackable(t *testing.T) {
	for _, c := range []struct {
		e    Entry
		want bool
	}{
		{Entry{"a.txt", Added, Regular, None}, true},
		{Entry{"a.txt", Modified, Regular, Regular}, true},
		{Entry{"a.txt", Deleted, None, Regular}, true},
		{Entry{"docs/.gitignore", Added, Regular, None}, true},
		{Entry{"my.git/x", Added, Regular, None}, true},
		{Entry{"link", Added, Symlink, None}, false},
		{Entry{"link", Deleted, None, Symlink}, false},
		{Entry{"link", Modified, Symlink, Symlink}, false},
		{Entry{"became-link", Modified, Symlink, Regular}, false},
		{Entry{"was-link", Modified, Regular, Symlink}, false},
		{Entry{"pipe", Added, Other, None}, false},
		{Entry{"d", Modified, Dir, Regular}, false},
		{Entry{"d", Modified, Regular, Dir}, false},
		{Entry{".git", Added, Regular, None}, false},
		{Entry{".git/hooks/pre-commit", Added, Regular, None}, false},
		{Entry{"sub/.git/config", Modified, Regular, Regular}, false},
		{Entry{"sub/.git/index", Deleted, None, Regular}, false},
		{Entry{".GIT/hooks/pre-commit", Added, Regular, None}, false},
		{Entry{".Git/config", Added, Regular, None}, false},
		{Entry{".g\u200cit/hooks/pre-commit", Added, Regular, None}, false},
		{Entry{"\ufeff.git/config", Added, Regular, None}, false},
		{Entry{"x/.gi\u200dt\u202e/config", Added, Regular, None}, false},
		// What Kiro and Codex load from a workspace: hooks, settings,
		// agents and the Codex configuration, at any depth and in any case.
		{Entry{".kiro/hooks/x.json", Added, Regular, None}, false},
		{Entry{".kiro/settings/mcp.json", Modified, Regular, Regular}, false},
		{Entry{".kiro/agents/a.json", Deleted, None, Regular}, false},
		{Entry{".kiro/hooks", Added, Regular, None}, false},
		{Entry{"sub/.kiro/hooks/x.json", Added, Regular, None}, false},
		{Entry{".KIRO/Hooks/x.json", Added, Regular, None}, false},
		{Entry{".ki\u200cro/agents/a.json", Added, Regular, None}, false},
		{Entry{".codex/config.toml", Added, Regular, None}, false},
		{Entry{".codex", Added, Regular, None}, false},
		{Entry{"sub/.Codex/config.toml", Modified, Regular, Regular}, false},
		{Entry{".kiro/steering/notes.md", Added, Regular, None}, true},
		{Entry{".kiro/hooksx/x.json", Added, Regular, None}, true},
		{Entry{"kiro/hooks/x.json", Added, Regular, None}, true},
		{Entry{"hooks/.kiro", Added, Regular, None}, true},
		{Entry{".codexrc", Added, Regular, None}, true},
	} {
		if got := PutBackable(c.e); got != c.want {
			t.Errorf("PutBackable(%+q) = %v, want %v", c.e, got, c.want)
		}
	}
}
