package plaincopy

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// past is an mtime older than anything a test writes.
var past = time.Date(2024, 3, 4, 5, 6, 7, 891011121, time.UTC)

// tempDir returns a symlink-resolved temp dir (macOS /var -> /private/var).
func tempDir(tb testing.TB) string {
	tb.Helper()
	d, err := filepath.EvalSymlinks(tb.TempDir())
	if err != nil {
		tb.Fatal(err)
	}
	return d
}

func write(tb testing.TB, path, content string) {
	tb.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		tb.Fatal(err)
	}
}

func read(tb testing.TB, path string) string {
	tb.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		tb.Fatal(err)
	}
	return string(b)
}

func symlink(tb testing.TB, target, path string) {
	tb.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		tb.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		tb.Fatal(err)
	}
}

func mkfifo(tb testing.TB, path string) {
	tb.Helper()
	if err := unix.Mkfifo(path, 0o644); err != nil {
		tb.Fatal(err)
	}
}

// setMtime sets the access and modification time of path itself, also for
// a symbolic link.
func setMtime(tb testing.TB, path string, tm time.Time) {
	tb.Helper()
	ts := unix.NsecToTimespec(tm.UnixNano())
	if err := unix.UtimesNanoAt(unix.AT_FDCWD, path, []unix.Timespec{ts, ts}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		tb.Fatal(err)
	}
}

// agePaths gives every entry under root, root included, the time past.
func agePaths(tb testing.TB, root string) {
	tb.Helper()
	err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		setMtime(tb, p, past)
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
}

// rmPath removes path, with everything below it. Tests only call it on
// paths inside their own temp dirs.
func rmPath(tb testing.TB, path string) {
	tb.Helper()
	if err := os.RemoveAll(path); err != nil {
		tb.Fatal(err)
	}
}

func mkdir(tb testing.TB, path string) {
	tb.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		tb.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// stub replaces *p with v for the rest of the test.
func stub[T any](tb testing.TB, p *T, v T) {
	tb.Helper()
	old := *p
	*p = v
	tb.Cleanup(func() { *p = old })
}

// newWorkspace builds a synthetic plain workspace: nested files, an empty
// directory and a relative symbolic link, all with old times.
func newWorkspace(tb testing.TB) string {
	tb.Helper()
	ws := filepath.Join(tempDir(tb), "ws")
	write(tb, ws+"/a.txt", "alpha\n")
	write(tb, ws+"/b.txt", "bravo\n")
	write(tb, ws+"/docs/c.md", "charlie\n")
	write(tb, ws+"/docs/deep/d.md", "delta\n")
	write(tb, ws+"/old/e.txt", "echo\n")
	if err := os.MkdirAll(ws+"/empty", 0o755); err != nil {
		tb.Fatal(err)
	}
	symlink(tb, "docs/c.md", ws+"/link-rel")
	agePaths(tb, ws)
	return ws
}

// snapshot records every entry under root: type and permissions, size and
// SHA-256 of regular files, link targets, and modification times. Directory
// times are left out unless dirTimes is set, because clonefile(2) does not
// keep them.
func snapshot(tb testing.TB, root string, dirTimes bool) map[string]string {
	tb.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		s := fi.Mode().String()
		switch {
		case fi.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			s += fmt.Sprintf(" size=%d sha256=%x", fi.Size(), sha256.Sum256(b))
		case fi.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			s += " -> " + target
		}
		if !fi.IsDir() || dirTimes {
			s += fmt.Sprintf(" mtime=%d", fi.ModTime().UnixNano())
		}
		m[rel] = s
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	return m
}

// sameTree fails the test when two snapshots differ, listing the paths.
func sameTree(tb testing.TB, what string, got, want map[string]string) {
	tb.Helper()
	if maps.Equal(got, want) {
		return
	}
	var lines []string
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if got[k] != want[k] {
			lines = append(lines, fmt.Sprintf("  %s: got %q, want %q", k, got[k], want[k]))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[k]; !ok {
			lines = append(lines, fmt.Sprintf("  %s: unexpected %q", k, got[k]))
		}
	}
	tb.Errorf("%s differs:\n%s", what, strings.Join(lines, "\n"))
}

// noDotGit fails the test when any path under root has a .git component.
func noDotGit(tb testing.TB, root string) {
	tb.Helper()
	err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if isDotGit(filepath.Base(p)) {
			tb.Errorf("%s exists", p)
		}
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
}

func mustCreate(tb testing.TB, ws, dir string, opt Options) Result {
	tb.Helper()
	res, err := Create(ws, dir, opt)
	if err != nil {
		tb.Fatal(err)
	}
	return res
}

func mustDiff(tb testing.TB, dir string) []Entry {
	tb.Helper()
	entries, err := Diff(dir)
	if err != nil {
		tb.Fatal(err)
	}
	return entries
}

// gitEnv isolates git from the user's and the system's configuration.
func gitEnv(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, []byte("[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL":   cfg,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "Relay Test",
		"GIT_AUTHOR_EMAIL":    "relay-test@example.invalid",
		"GIT_COMMITTER_NAME":  "Relay Test",
		"GIT_COMMITTER_EMAIL": "relay-test@example.invalid",
	} {
		t.Setenv(k, v)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}
