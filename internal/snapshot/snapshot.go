// Package snapshot copies a read-only text view of the authorized workspace
// into a task directory that executors may read. The real workspace is never
// handed to an executor.
package snapshot

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// Limits bound one snapshot.
type Limits struct {
	MaxFileBytes  int64
	MaxTotalBytes int64
	MaxFiles      int
}

var DefaultLimits = Limits{MaxFileBytes: 512 << 10, MaxTotalBytes: 64 << 20, MaxFiles: 20000}

// Stats describes what a snapshot copied and skipped.
type Stats struct {
	Files, Skipped int
	Bytes          int64
	Truncated      bool // a total limit was reached
}

// Files that agents load automatically, or that commonly hold credentials.
var skipNames = map[string]bool{
	"agents.md": true, "claude.md": true, "gemini.md": true,
	"id_rsa": true, "id_ed25519": true, "id_ecdsa": true, "credentials": true,
}

var skipExts = map[string]bool{".pem": true, ".key": true, ".p12": true, ".pfx": true, ".keystore": true, ".jks": true}

func skipped(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasPrefix(name, ".") || skipNames[lower] || skipExts[path.Ext(lower)]
}

// Copy writes a text view of src into dst, which must not exist yet. It opens
// src through os.Root so paths cannot escape it, and copies only regular,
// single-link, non-binary files outside hidden directories.
func Copy(src, dst string, lim Limits) (Stats, error) {
	var st Stats
	root, err := os.OpenRoot(src)
	if err != nil {
		return st, fmt.Errorf("snapshot: open workspace: %w", err)
	}
	defer root.Close()
	if err := os.Mkdir(dst, 0o700); err != nil {
		return st, fmt.Errorf("snapshot: create view: %w", err)
	}
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if skipped(d.Name()) {
			st.Skipped++
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return os.Mkdir(filepath.Join(dst, filepath.FromSlash(p)), 0o700)
		}
		if !d.Type().IsRegular() {
			st.Skipped++
			return nil
		}
		if st.Files >= lim.MaxFiles {
			st.Truncated = true
			return fs.SkipAll
		}
		n, ok, err := copyFile(root, p, filepath.Join(dst, filepath.FromSlash(p)), lim, st.Bytes)
		if err != nil {
			return err
		}
		if !ok {
			st.Skipped++
			if st.Bytes+lim.MaxFileBytes > lim.MaxTotalBytes && n < 0 {
				st.Truncated = true
			}
			return nil
		}
		st.Files++
		st.Bytes += n
		return nil
	})
	if err != nil {
		return st, fmt.Errorf("snapshot: %w", err)
	}
	return st, nil
}

// copyFile copies one file. n < 0 with ok == false means the total limit was hit.
func copyFile(root *os.Root, p, dst string, lim Limits, used int64) (int64, bool, error) {
	f, err := root.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return 0, false, nil // replaced by a symlink after the walk saw it
		}
		return 0, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > lim.MaxFileBytes {
		return 0, false, nil
	}
	if sys, ok := info.Sys().(*syscall.Stat_t); ok && sys.Nlink > 1 {
		return 0, false, nil
	}
	if used+info.Size() > lim.MaxTotalBytes {
		return -1, false, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, lim.MaxFileBytes+1))
	if err != nil {
		return 0, false, err
	}
	if int64(len(data)) > lim.MaxFileBytes || bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0 {
		return 0, false, nil
	}
	if err := os.WriteFile(dst, data, 0o400); err != nil {
		return 0, false, err
	}
	return int64(len(data)), true, nil
}

// Remove deletes a view created by Copy, including its read-only files.
func Remove(dst string) error {
	_ = filepath.WalkDir(dst, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dst)
}
