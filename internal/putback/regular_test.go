package putback

import (
	"os"
	"slices"
	"testing"

	"golang.org/x/sys/unix"

	"agentrelay/internal/task"
)

// Guard (regular files only, lstat): a symbolic link to a synthetic
// credential file, a FIFO, .git/hooks/pre-commit and the Kiro and Codex
// configuration in the copy are listed as not put back and never reach the
// workspace; the other files are written.
func TestOnlyRegularFilesArePutBack(t *testing.T) {
	f := newFixture(t)
	secret := f.root + "/credentials/id_synthetic"
	write(t, secret, "SYNTHETIC-PRIVATE-KEY\n")
	ref := f.open(ws1ID)
	if err := os.Symlink(secret, ref.files+"/cred-link"); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(ref.files+"/pipe", 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{".git/hooks/pre-commit", ".kiro/hooks/x.json", ".kiro/settings/mcp.json", ".kiro/agents/a.json", ".codex/config.toml"} {
		write(t, ref.files+"/"+p, "#!/bin/sh\necho synthetic\n")
	}
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	write(t, ref.files+"/notes/new.md", "new\n")
	f.done(ref)
	out := f.mustPutBack(ref)
	if out.State != task.RecordDone || !slices.Equal(out.Written, []string{"a.txt", "notes/new.md"}) {
		t.Fatalf("outcome %+v", out)
	}
	want := []Held{
		{".codex/config.toml", ReasonProtected},
		{".git/hooks/pre-commit", ReasonProtected},
		{".kiro/agents/a.json", ReasonProtected},
		{".kiro/hooks/x.json", ReasonProtected},
		{".kiro/settings/mcp.json", ReasonProtected},
		{"cred-link", ReasonNotRegular},
		{"pipe", ReasonNotRegular},
	}
	if !slices.Equal(out.Held, want) {
		t.Fatalf("held %v\nwant %v", out.Held, want)
	}
	for _, p := range []string{"cred-link", "pipe", ".git", ".kiro", ".codex"} {
		if exists(f.ws + "/" + p) {
			t.Errorf("%s reached the workspace", p)
		}
	}
	if read(t, f.ws+"/a.txt") != "alpha by AI\n" || read(t, f.ws+"/notes/new.md") != "new\n" || read(t, secret) != "SYNTHETIC-PRIVATE-KEY\n" {
		t.Fatal("files")
	}
	if n := f.count(`SELECT COUNT(*) FROM put_back_file`); n != 2 {
		t.Fatalf("registered files=%d", n)
	}
}

// Put-back never follows a link in the workspace: a directory replaced by
// a link to a folder outside the workspace after the copy was made is not
// written through, and a link at a file's own path is not replaced.
func TestWorkspaceLinksAreNotFollowed(t *testing.T) {
	f := newFixture(t)
	outside := f.root + "/outside"
	write(t, outside+"/c.md", "outside\n")
	ref := f.open(ws1ID)
	write(t, ref.files+"/docs/c.md", "charlie by AI\n")
	write(t, ref.files+"/docs/new.md", "new\n")
	write(t, ref.files+"/b.txt", "bravo by AI\n")
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	f.done(ref)
	remove(t, f.ws+"/docs")
	if err := os.Symlink(outside, f.ws+"/docs"); err != nil {
		t.Fatal(err)
	}
	remove(t, f.ws+"/b.txt")
	if err := os.Symlink(outside+"/c.md", f.ws+"/b.txt"); err != nil {
		t.Fatal(err)
	}
	before := tree(t, outside)
	out := f.mustPutBack(ref)
	want := []Held{{"b.txt", ReasonWorkspace}, {"docs/c.md", ReasonWorkspace}, {"docs/new.md", ReasonWorkspace}}
	if out.State != task.RecordDone || !slices.Equal(out.Written, []string{"a.txt"}) || !slices.Equal(out.Held, want) {
		t.Fatalf("outcome %+v", out)
	}
	sameTree(t, "outside", tree(t, outside), before)
	if target, err := os.Readlink(f.ws + "/b.txt"); err != nil || target != outside+"/c.md" {
		t.Fatalf("b.txt link %q %v", target, err)
	}
	// Not put back, so still pending.
	if p := f.pending(ref); !slices.Equal(p, []string{"modified b.txt", "modified docs/c.md", "added docs/new.md"}) {
		t.Fatalf("pending %v", p)
	}
}

// A workspace on a volume that cannot clone: backups and writes are
// copies, with the same content, permissions and times.
func TestPutBackAndUndoWithoutClone(t *testing.T) {
	unsupported := func(...any) error { return unix.ENOTSUP }
	old1, old2 := clonefileat, fclonefileat
	clonefileat = func(int, string, int, string, int) error { return unsupported() }
	fclonefileat = func(int, int, string, int) error { return unsupported() }
	t.Cleanup(func() { clonefileat, fclonefileat = old1, old2 })

	f := newFixture(t)
	if err := os.Chmod(f.ws+"/b.txt", 0o600); err != nil {
		t.Fatal(err)
	}
	ref := f.open(ws1ID)
	before := tree(t, f.ws)
	write(t, ref.files+"/a.txt", "alpha by AI\n")
	write(t, ref.files+"/b.txt", "bravo by AI\n")
	write(t, ref.files+"/run.sh", "#!/bin/sh\n")
	if err := os.Chmod(ref.files+"/run.sh", 0o755|os.ModeSetuid); err != nil {
		t.Fatal(err)
	}
	remove(t, ref.files+"/docs")
	f.done(ref)
	if out := f.mustPutBack(ref); out.State != task.RecordDone {
		t.Fatalf("outcome %+v", out)
	}
	if read(t, f.ws+"/b.txt") != "bravo by AI\n" || exists(f.ws+"/docs/c.md") {
		t.Fatal("not written")
	}
	// The workspace file keeps its permission bits; a new file gets the
	// copy's, without set-id bits.
	for p, mode := range map[string]os.FileMode{"b.txt": 0o600, "run.sh": 0o755} {
		if fi, err := os.Stat(f.ws + "/" + p); err != nil || fi.Mode() != mode {
			t.Errorf("%s mode %v %v, want %v", p, fi.Mode(), err, mode)
		}
	}
	if out := f.mustUndo(ref); out.State != task.RecordDone {
		t.Fatalf("undo %+v", out)
	}
	sameTree(t, "workspace after the undo", tree(t, f.ws), before)
}
