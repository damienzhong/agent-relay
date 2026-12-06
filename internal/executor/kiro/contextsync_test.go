package kiro

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// files lists the regular files under dir with their contents.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[rel] = string(b)
		return nil
	})
	return out
}

func syncPairs(root string) []syncPair {
	return []syncPair{
		{name: "steering", src: filepath.Join(root, "src", "steering"), dst: filepath.Join(root, "kh", "steering")},
		{name: "skills", src: filepath.Join(root, "src", "skills"), dst: filepath.Join(root, "kh", "skills")},
	}
}

// Steering and skills are mirrored one way: regular files only, symlinks
// never followed, stale target files gone.
func TestContextSyncCopiesRegularFiles(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	write(t, filepath.Join(src, "steering", "style.md"), "Use tabs.")
	write(t, filepath.Join(src, "skills", "probe", "SKILL.md"), "---\nname: probe\n---\nSecret word.")
	secret := filepath.Join(root, "outside", "id_rsa")
	write(t, secret, "SYNTH-PRIVATE-KEY")
	os.Symlink(secret, filepath.Join(src, "steering", "key.md"))
	os.Symlink(filepath.Dir(secret), filepath.Join(src, "skills", "linked-dir"))
	if err := syscall.Mkfifo(filepath.Join(src, "steering", "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "kh", "steering", "stale.md"), "old")

	note, err := syncContext(syncPairs(root))
	if err != nil || note != "" {
		t.Fatalf("sync: %q, %v", note, err)
	}
	if got := files(t, filepath.Join(root, "kh", "steering")); !reflect.DeepEqual(got, map[string]string{"style.md": "Use tabs."}) {
		t.Fatalf("steering %v", got)
	}
	if got := files(t, filepath.Join(root, "kh", "skills")); !reflect.DeepEqual(got, map[string]string{"probe/SKILL.md": "---\nname: probe\n---\nSecret word."}) {
		t.Fatalf("skills %v", got)
	}
	fi, _ := os.Stat(filepath.Join(root, "kh", "steering", "style.md"))
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("copied file mode %v", fi.Mode())
	}
	entries, _ := os.ReadDir(filepath.Join(root, "kh"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, []string{"skills", "steering"}) {
		t.Fatalf("leftovers in KIRO_HOME: %v", names)
	}
}

// Over 500 files or 1MB together: nothing is synced this round, the
// previous copy stays, and the note says why.
func TestContextSyncLimits(t *testing.T) {
	for name, fill := range map[string]func(t *testing.T, src string){
		"files": func(t *testing.T, src string) {
			for i := 0; i <= SyncMaxFiles; i++ {
				write(t, filepath.Join(src, "skills", "s", "f"+strconv.Itoa(i)+".md"), "x")
			}
		},
		"bytes": func(t *testing.T, src string) {
			write(t, filepath.Join(src, "steering", "big.md"), strings.Repeat("x", SyncMaxBytes/2+1))
			write(t, filepath.Join(src, "skills", "big", "SKILL.md"), strings.Repeat("y", SyncMaxBytes/2+1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			write(t, filepath.Join(root, "kh", "steering", "previous.md"), "kept")
			fill(t, filepath.Join(root, "src"))
			note, err := syncContext(syncPairs(root))
			if err != nil || !strings.Contains(note, "这一轮没有同步") {
				t.Fatalf("sync: %q, %v", note, err)
			}
			if got := files(t, filepath.Join(root, "kh", "steering")); !reflect.DeepEqual(got, map[string]string{"previous.md": "kept"}) {
				t.Fatalf("previous copy changed: %v", got)
			}
		})
	}
}

// A missing source leaves no target; a symlinked source is not followed.
func TestContextSyncSources(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "kh", "steering", "old.md"), "old")
	write(t, filepath.Join(root, "kh", "skills", "old", "SKILL.md"), "old")
	real := filepath.Join(root, "elsewhere")
	write(t, filepath.Join(real, "x.md"), "followed")
	os.MkdirAll(filepath.Join(root, "src"), 0o700)
	os.Symlink(real, filepath.Join(root, "src", "skills"))

	note, err := syncContext(syncPairs(root))
	if err != nil || !strings.Contains(note, "符号链接") {
		t.Fatalf("sync: %q, %v", note, err)
	}
	if _, err := os.Stat(filepath.Join(root, "kh", "steering")); !os.IsNotExist(err) {
		t.Fatal("steering target left although the source is gone")
	}
	if got := files(t, filepath.Join(root, "kh", "skills")); !reflect.DeepEqual(got, map[string]string{"old/SKILL.md": "old"}) {
		t.Fatalf("symlinked source was followed: %v", got)
	}
}
