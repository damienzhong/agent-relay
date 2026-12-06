// Package plaincopy manages the copies AgentRelay makes of plain (non-git)
// workspaces. A task's copy is copies/<number>/ with two trees: files/, which
// the agent changes, and base/, the content as of the copy. The difference
// between the two is the list of changes not yet put back; put-back moves
// base/ forward one file at a time (UpdateBase).
//
// Nothing here writes the workspace or runs git. Paths inside a copy are
// resolved one component at a time with O_NOFOLLOW, so no operation follows
// a symbolic link, whether it points inside the copy or out of it. Callers
// serialise the operations on one copy.
package plaincopy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// MaxFiles and MaxBytes bound a plain workspace (verification/task-1-v4.md
	// P22). Bytes are decimal, as Finder shows folder sizes.
	MaxFiles = 100_000
	MaxBytes = 5_000_000_000

	// RetentionPeriod is how long a copy is kept after the task's last
	// activity.
	RetentionPeriod = 7 * 24 * time.Hour
)

const (
	filesName = "files"
	baseName  = "base"
)

var (
	// ErrExists means Create found something at the copy path.
	ErrExists = errors.New("plaincopy: copy already exists")
	// ErrIncomplete means the copy path exists but lacks files/ or base/.
	ErrIncomplete = errors.New("plaincopy: copy has no files/ or base/")
	// ErrNoSpace means the volume of the copy lacks room for a regular copy,
	// or ran out of space while copying.
	ErrNoSpace = errors.New("plaincopy: not enough free space")
	// ErrBadPath means a relative path is empty, absolute or not clean.
	ErrBadPath = errors.New("plaincopy: not a clean relative path")
	// ErrUnsafePath means a path inside a copy goes through a symbolic link
	// or a file.
	ErrUnsafePath = errors.New("plaincopy: path goes through a symbolic link or a file")
	// ErrNotRegular means an operation that handles only regular files met
	// something else.
	ErrNotRegular = errors.New("plaincopy: not a regular file")
)

// Path returns the copy directory for a task number under root (copies/).
func Path(root string, number int) string {
	return filepath.Join(root, strconv.Itoa(number))
}

// FilesDir is the tree the agent works in.
func FilesDir(dir string) string { return filepath.Join(dir, filesName) }

// BaseDir is the tree changes are measured against.
func BaseDir(dir string) string { return filepath.Join(dir, baseName) }

// Stats describes a directory tree.
type Stats struct {
	Files int   // entries other than directories
	Dirs  int   // directories below the root
	Bytes int64 // total size of regular files
}

// OverLimit reports whether a workspace this size is too big to add as a
// plain workspace.
func (s Stats) OverLimit() bool {
	return s.Files > MaxFiles || s.Bytes > MaxBytes
}

// Measure counts the tree at path without following symbolic links.
func Measure(path string) (Stats, error) {
	var s Stats
	d, err := openRoot(path)
	if err != nil {
		return s, err
	}
	defer d.Close()
	err = s.add(d)
	return s, err
}

func (s *Stats) add(d *os.File) error {
	names, err := d.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, name := range names {
		st, ok, err := lstatAt(d, name)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		switch kindOf(&st) {
		case Dir:
			s.Dirs++
			sub, err := openDirAt(d, name)
			if err != nil {
				return err
			}
			err = s.add(sub)
			sub.Close()
			if err != nil {
				return err
			}
		case Regular:
			s.Files++
			s.Bytes += st.Size
		default:
			s.Files++
		}
	}
	return nil
}

// Options adjusts Create and Restore.
type Options struct {
	// Skip lists slash-separated paths relative to the workspace that
	// neither copy contains, such as the IDE completion hook file. A path
	// whose parent is a symbolic link names nothing inside the copy and is
	// ignored.
	Skip []string
}

// Result describes how a copy was made.
type Result struct {
	// Cloned is true when files/ and base/ were both made with clonefile(2).
	// False means at least one regular copy (the copy is on another volume,
	// or the volume cannot clone), which the task card mentions.
	Cloned bool
	// Skipped lists the FIFOs, sockets and devices a regular copy left out,
	// as slash-separated paths relative to the workspace.
	Skipped []string
	// Rebuilt is set by Restore when the copy was missing and was made again
	// from the workspace's current content.
	Rebuilt bool
}

// Create makes the copy at dir (copies/<number>) of workspace: files/ is
// cloned from the workspace with one clonefile(2) call for the whole tree,
// opt.Skip is removed from it, and base/ is cloned from files/, so the two
// start out identical even if the workspace changes in between. When the
// volume of dir cannot clone the workspace, the tree is copied instead,
// after checking the volume has room. The copy is assembled under a
// temporary name and renamed into place, so an existing copy is complete.
func Create(workspace, dir string, opt Options) (Result, error) {
	fi, err := os.Lstat(workspace)
	if err != nil {
		return Result{}, err
	}
	if !fi.IsDir() {
		return Result{}, fmt.Errorf("plaincopy: workspace %s is not a directory", workspace)
	}
	if rel, err := filepath.Rel(workspace, dir); err == nil && filepath.IsLocal(rel) {
		return Result{}, fmt.Errorf("plaincopy: copy %s is inside workspace %s", dir, workspace)
	}
	for _, p := range opt.Skip {
		if _, err := splitRel(p); err != nil {
			return Result{}, err
		}
	}
	if _, err := os.Lstat(dir); err == nil {
		return Result{}, fmt.Errorf("%w: %s", ErrExists, dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Result{}, err
	}

	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return Result{}, err
	}
	// A leftover from an interrupted Create is removed first.
	tmp := filepath.Join(parent, "."+filepath.Base(dir)+".partial")
	if err := os.RemoveAll(tmp); err != nil {
		return Result{}, err
	}
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return Result{}, err
	}
	done := false
	defer func() {
		if !done {
			os.RemoveAll(tmp)
		}
	}()

	files, base := FilesDir(tmp), BaseDir(tmp)
	// Room for two regular copies: base/ may not be clonable either.
	clonedFiles, skipped, err := cloneTree(workspace, files, 2)
	if err != nil {
		return Result{}, err
	}
	for _, p := range opt.Skip {
		if err := removePath(files, p); err != nil {
			return Result{}, err
		}
	}
	clonedBase, _, err := cloneTree(files, base, 1)
	if err != nil {
		return Result{}, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return Result{}, err
	}
	done = true
	return Result{Cloned: clonedFiles && clonedBase, Skipped: skipped}, nil
}

// Restore makes sure the copy at dir exists before a follow-up round. An
// existing copy is used as it is; a missing one (cleaned up) is created
// again from the workspace's current content and Result.Rebuilt is set. A
// copy without files/ or base/ is reported as ErrIncomplete rather than
// rebuilt, because rebuilding would drop the changes in files/.
func Restore(workspace, dir string, opt Options) (Result, error) {
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		res, err := Create(workspace, dir, opt)
		if err != nil {
			return Result{}, err
		}
		res.Rebuilt = true
		return res, nil
	case err != nil:
		return Result{}, err
	case !fi.IsDir():
		return Result{}, fmt.Errorf("%w: %s", ErrIncomplete, dir)
	}
	for _, sub := range []string{FilesDir(dir), BaseDir(dir)} {
		if fi, err := os.Lstat(sub); err != nil || !fi.IsDir() {
			return Result{}, fmt.Errorf("%w: %s", ErrIncomplete, dir)
		}
	}
	return Result{}, nil
}

// cloneTree makes dst a copy of the directory tree src: one clonefile(2)
// call for the whole tree, or a regular copy when the volume of dst cannot
// clone src (EXDEV, ENOTSUP). Before a regular copy it checks the volume
// has room for copies regular copies of src. It reports whether clonefile
// was used and what the regular copy left out.
func cloneTree(src, dst string, copies int64) (cloned bool, skipped []string, err error) {
	err = clonefile(src, dst, unix.CLONE_NOFOLLOW)
	if err == nil {
		return true, nil, nil
	}
	// A failed clone of a tree may leave part of it behind.
	if rmErr := os.RemoveAll(dst); rmErr != nil {
		return false, nil, rmErr
	}
	if !cloneUnsupported(err) {
		return false, nil, noSpace(pathErr("clonefile", src, err))
	}
	if err := checkSpace(src, filepath.Dir(dst), copies); err != nil {
		return false, nil, err
	}
	skipped, err = copyTree(src, dst)
	return false, skipped, noSpace(err)
}

func cloneUnsupported(err error) bool {
	return errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EXDEV)
}

// noSpace marks running out of space with ErrNoSpace.
func noSpace(err error) error {
	if errors.Is(err, unix.ENOSPC) {
		return fmt.Errorf("%w: %w", ErrNoSpace, err)
	}
	return err
}

// checkSpace fails with ErrNoSpace when the volume holding dir has less
// free space than copies regular copies of src need. Each entry is counted
// one block larger than its size, so small files are not undercounted.
func checkSpace(src, dir string, copies int64) error {
	s, err := Measure(src)
	if err != nil {
		return err
	}
	var st unix.Statfs_t
	if err := statfs(dir, &st); err != nil {
		return pathErr("statfs", dir, err)
	}
	block := int64(st.Bsize)
	need := copies * (s.Bytes + int64(s.Files+s.Dirs+1)*block)
	free := int64(st.Bavail) * block
	if free < need {
		return fmt.Errorf("%w: copying %s needs %d bytes, %d free", ErrNoSpace, src, need, free)
	}
	return nil
}

// splitRel checks that rel is a clean, slash-separated relative path below
// the root and returns its components.
func splitRel(rel string) ([]string, error) {
	if rel == "." || !fs.ValidPath(rel) {
		return nil, fmt.Errorf("%w: %q", ErrBadPath, rel)
	}
	return strings.Split(rel, "/"), nil
}

// removePath removes rel from the tree at root, with everything below it
// when it is a directory. When a parent component is missing, a symbolic
// link or a file, rel names nothing inside the tree and nothing is removed.
func removePath(root, rel string) error {
	parts, err := splitRel(rel)
	if err != nil {
		return err
	}
	r, err := openRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	parent, err := descend(r, parts[:len(parts)-1], false)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrUnsafePath) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	return removeAllAt(parent, parts[len(parts)-1])
}
