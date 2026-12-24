package kiro

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Limits of the steering and skills sync (verification/task-1-v4.md P7),
// for both trees together.
const (
	SyncMaxBytes = 1 << 20
	SyncMaxFiles = 500
	syncMaxDepth = 32
)

// syncPair is one tree to mirror: ~/.kiro/steering to KIRO_HOME/steering.
type syncPair struct {
	name     string // "steering" or "skills"
	src, dst string
	// files, when set, replace what is in src (「技能」: strictSkills).
	files []syncFile
}

type syncFile struct {
	rel  string
	src  string // absolute; "" is rel below the pair's src
	size int64
}

// syncContext mirrors each source into its target one way (R2.7): the
// target is replaced by a fresh copy of the source's regular files.
// Sources are walked with lstat; symlinks and other non-regular files are
// skipped, never followed, and a source that is itself a symlink is not
// synced. A source that does not exist leaves no target. When the sources
// together exceed SyncMaxBytes or SyncMaxFiles nothing is synced this round
// and the returned note says why; it is also returned for a symlinked
// source. Errors mean a target could not be written.
func syncContext(pairs []syncPair) (note string, err error) {
	plans := make([][]syncFile, len(pairs))
	var files int
	var bytes int64
	for i, p := range pairs {
		if p.files != nil {
			plans[i] = p.files
			for _, f := range p.files {
				files++
				bytes += f.size
			}
			continue
		}
		fi, err := os.Lstat(p.src)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return "", fmt.Errorf("kiro: %s: %w", p.name, err)
		case fi.Mode()&fs.ModeSymlink != 0:
			note = "~/.kiro/" + p.name + " 是符号链接，没有同步"
			plans[i] = nil
			continue
		case !fi.IsDir():
			continue
		}
		list, err := listRegular(p.src)
		if err != nil {
			return "", fmt.Errorf("kiro: %s: %w", p.name, err)
		}
		plans[i] = list
		for _, f := range list {
			files++
			bytes += f.size
		}
	}
	if files > SyncMaxFiles || bytes > SyncMaxBytes {
		return fmt.Sprintf("~/.kiro/steering 和 ~/.kiro/skills 共 %d 个文件、%d 字节，超过 %d 个文件或 1MB，这一轮没有同步",
			files, bytes, SyncMaxFiles), nil
	}
	for i, p := range pairs {
		if fi, err := os.Lstat(p.src); p.files == nil && err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			continue // keep the previous copy; the note says why
		}
		if err := replaceTree(p.dst, p.src, plans[i]); err != nil {
			return note, fmt.Errorf("kiro: sync %s: %w", p.name, err)
		}
	}
	return note, nil
}

// listRegular lists the regular files under root without following
// symlinks.
func listRegular(root string) ([]syncFile, error) {
	var out []syncFile
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if depth(rel) > syncMaxDepth {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // symlink, FIFO, socket, device
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, syncFile{rel: rel, size: info.Size()})
		if len(out) > SyncMaxFiles {
			return fs.SkipAll // over the limit anyway
		}
		return nil
	})
	return out, err
}

func depth(rel string) int {
	if rel == "." {
		return 0
	}
	n := 1
	for _, c := range rel {
		if c == filepath.Separator {
			n++
		}
	}
	return n
}

// replaceTree copies files from src into a new directory next to dst and
// swaps it in, so a kiro-cli starting meanwhile sees the old or the new
// copy. With files nil (no source) dst is removed.
func replaceTree(dst, src string, files []syncFile) error {
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	suffix := randSuffix()
	if files == nil {
		return removeTree(dst, dst+".old-"+suffix)
	}
	tmp := dst + ".new-" + suffix
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return err
	}
	for _, f := range files {
		from := f.src
		if from == "" {
			from = filepath.Join(src, f.rel)
		}
		if err := copyRegular(from, filepath.Join(tmp, f.rel), f.size); err != nil {
			if errors.Is(err, errNotRegular) {
				continue // changed into a symlink or the like since the walk
			}
			os.RemoveAll(tmp)
			return err
		}
	}
	old := dst + ".old-" + suffix
	if err := os.Rename(dst, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		os.RemoveAll(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	return os.RemoveAll(old)
}

func removeTree(dst, old string) error {
	if err := os.Rename(dst, old); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return os.RemoveAll(old)
}

var errNotRegular = errors.New("kiro: not a regular file")

// copyRegular copies one regular file, opened without following a symlink,
// and at most size bytes of it (the size listed), readable only by the
// owner.
func copyRegular(src, dst string, size int64) error {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return errNotRegular
		}
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errNotRegular
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, in, size)
	if errors.Is(err, io.EOF) {
		err = nil // shrank since the walk
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

func randSuffix() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}
