package snapshot

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCopyFilters(t *testing.T) {
	base := t.TempDir()
	src, outside := filepath.Join(base, "ws"), filepath.Join(base, "outside")
	write(t, filepath.Join(src, "main.go"), "package main")
	write(t, filepath.Join(src, "pkg", "a.txt"), "hello")
	write(t, filepath.Join(src, "AGENTS.md"), "instructions")
	write(t, filepath.Join(src, ".env"), "TOKEN=x")
	write(t, filepath.Join(src, ".git", "config"), "x")
	write(t, filepath.Join(src, ".kiro", "steering", "s.md"), "x")
	write(t, filepath.Join(src, "server.pem"), "x")
	write(t, filepath.Join(src, "bin.dat"), "a\x00b")
	write(t, filepath.Join(src, "big.txt"), string(make([]byte, 0, 0))+string(bytesOf('x', 2000)))
	write(t, filepath.Join(outside, "secret.txt"), "secret")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(src, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(outside, "secret.txt"), filepath.Join(src, "hard.txt")); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(base, "view")
	st, err := Copy(src, dst, Limits{MaxFileBytes: 1000, MaxTotalBytes: 1 << 20, MaxFiles: 100})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	filepath.WalkDir(dst, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dst, p)
			got = append(got, rel)
		}
		return nil
	})
	want := map[string]bool{"main.go": true, filepath.Join("pkg", "a.txt"): true}
	if len(got) != len(want) {
		t.Fatalf("copied %v, want %v", got, want)
	}
	for _, g := range got {
		if !want[g] {
			t.Errorf("unexpected file %s", g)
		}
	}
	if st.Files != 2 || st.Truncated {
		t.Errorf("stats = %+v", st)
	}
	if err := Remove(dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Errorf("view not removed: %v", err)
	}
}

func TestCopyTotalLimit(t *testing.T) {
	src := t.TempDir()
	for _, n := range []string{"a.txt", "b.txt", "c.txt"} {
		write(t, filepath.Join(src, n), string(bytesOf('x', 400)))
	}
	st, err := Copy(src, filepath.Join(t.TempDir(), "view"), Limits{MaxFileBytes: 1000, MaxTotalBytes: 900, MaxFiles: 100})
	if err != nil {
		t.Fatal(err)
	}
	if st.Files != 2 || !st.Truncated {
		t.Errorf("stats = %+v", st)
	}
}

func bytesOf(b byte, n int) []byte {
	s := make([]byte, n)
	for i := range s {
		s[i] = b
	}
	return s
}
