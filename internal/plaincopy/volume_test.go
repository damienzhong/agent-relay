package plaincopy

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestCreateAcrossVolumes uses a real second volume when
// AGENTRELAY_TEST_OTHER_VOLUME names a writable directory on one, such as
// a mounted disk image: an HFS+ image cannot clone at all, an APFS image
// can clone only within itself.
func TestCreateAcrossVolumes(t *testing.T) {
	other := os.Getenv("AGENTRELAY_TEST_OTHER_VOLUME")
	if other == "" {
		t.Skip("AGENTRELAY_TEST_OTHER_VOLUME not set")
	}
	var st unix.Statfs_t
	if err := unix.Statfs(other, &st); err != nil {
		t.Fatal(err)
	}
	t.Logf("other volume: %s (%s)", unix.ByteSliceToString(st.Mntonname[:]), unix.ByteSliceToString(st.Fstypename[:]))
	other, err := os.MkdirTemp(other, "plaincopy-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(other) })
	local := newWorkspace(t)
	symlink(t, "/etc/hosts", local+"/link-abs")
	// HFS+ keeps whole seconds only.
	err = filepath.WalkDir(local, func(p string, _ fs.DirEntry, err error) error {
		if err == nil {
			setMtime(t, p, past.Truncate(time.Second))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(other, "ws")
	if _, err := copyTree(local, remote); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct{ name, ws, copies string }{
		{"workspace on the other volume", remote, filepath.Join(tempDir(t), "copies")},
		{"copies on the other volume", local, filepath.Join(other, "copies")},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := Path(c.copies, 1)
			res, err := Create(c.ws, dir, Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("Create = %+v", res)
			if res.Cloned {
				t.Error("Cloned = true across volumes")
			}
			want := snapshot(t, c.ws, false)
			sameTree(t, "files/", snapshot(t, FilesDir(dir), false), want)
			sameTree(t, "base/", snapshot(t, BaseDir(dir), false), want)
			write(t, FilesDir(dir)+"/a.txt", "changed\n")
			if err := UpdateBase(dir, "a.txt"); err != nil {
				t.Fatal(err)
			}
			if entries := mustDiff(t, dir); len(entries) != 0 {
				t.Errorf("Diff = %v, want none", entries)
			}
		})
	}
}
