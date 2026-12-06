package plaincopy

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

// The benchmarks use a synthetic workspace of 10,000 files in 100
// directories, 4-60 KB each (about 320 MB), and are recorded in
// verification/task-5-v4.md:
//
//	go test -run '^$' -bench . -benchtime 5x ./internal/plaincopy/
const (
	benchDirs    = 100
	benchPerDir  = 100
	benchChanged = 100
)

func benchWorkspace(b *testing.B) string {
	b.Helper()
	ws := filepath.Join(tempDir(b), "ws")
	buf := make([]byte, 60<<10)
	rand.NewChaCha8([32]byte{}).Read(buf)
	for d := range benchDirs {
		dir := filepath.Join(ws, "d"+strconv.Itoa(d))
		mkdir(b, dir)
		for f := range benchPerDir {
			size := 4<<10 + (d*benchPerDir+f)%57<<10
			if err := os.WriteFile(filepath.Join(dir, "f"+strconv.Itoa(f)), buf[:size], 0o644); err != nil {
				b.Fatal(err)
			}
		}
	}
	return ws
}

func benchCreate(b *testing.B, cloned bool) {
	ws := benchWorkspace(b)
	root := tempDir(b)
	b.ResetTimer()
	for i := range b.N {
		dir := Path(root, i)
		res, err := Create(ws, dir, Options{})
		if err != nil || res.Cloned != cloned {
			b.Fatal(res, err)
		}
		b.StopTimer()
		rmPath(b, dir)
		b.StartTimer()
	}
}

// BenchmarkCreate makes files/ and base/ with two clonefile(2) calls.
func BenchmarkCreate(b *testing.B) { benchCreate(b, true) }

// BenchmarkCreateRegularCopy makes both trees with the regular copy, as on
// a volume that cannot clone.
func BenchmarkCreateRegularCopy(b *testing.B) {
	stub(b, &clonefile, func(string, string, int) error { return unix.ENOTSUP })
	benchCreate(b, false)
}

// BenchmarkDiff compares the trees of a fresh copy, then after the agent
// rewrote 100 files with other bytes of the same size, which Diff hashes.
func BenchmarkDiff(b *testing.B) {
	ws := benchWorkspace(b)
	dir := Path(tempDir(b), 1)
	mustCreate(b, ws, dir, Options{})
	b.Run("unchanged", func(b *testing.B) {
		for b.Loop() {
			if entries, err := Diff(dir); err != nil || len(entries) != 0 {
				b.Fatal(len(entries), err)
			}
		}
	})
	for d := range benchChanged {
		p := filepath.Join(FilesDir(dir), "d"+strconv.Itoa(d), "f0")
		data, err := os.ReadFile(p)
		if err != nil {
			b.Fatal(err)
		}
		for i := range data {
			data[i] ^= 0xff
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("100-modified", func(b *testing.B) {
		for b.Loop() {
			if entries, err := Diff(dir); err != nil || len(entries) != benchChanged {
				b.Fatal(len(entries), err)
			}
		}
	})
}

func BenchmarkMeasure(b *testing.B) {
	ws := benchWorkspace(b)
	for b.Loop() {
		if s, err := Measure(ws); err != nil || s.Files != benchDirs*benchPerDir {
			b.Fatal(s, err)
		}
	}
}
