package putback

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// System calls tests replace to simulate volumes that cannot clone.
var (
	clonefileat  = unix.Clonefileat
	fclonefileat = unix.Fclonefileat
)

const (
	dirFlags  = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	readFlags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	newFlags  = unix.O_WRONLY | unix.O_CREAT | unix.O_EXCL | unix.O_NOFOLLOW | unix.O_CLOEXEC

	workspaceDirMode = 0o755 // directories put-back makes in the workspace
	backupDirMode    = 0o700 // directories of the backups
)

var (
	// errUnsafe: a component of the path is a symbolic link or not a
	// directory, so the path is not followed.
	errUnsafe = errors.New("putback: path goes through a symbolic link or a file")
	// errNotRegular: the entry is neither a regular file nor absent.
	errNotRegular = errors.New("putback: not a regular file")
)

func pathErr(op, path string, err error) error {
	return &fs.PathError{Op: op, Path: path, Err: err}
}

// split checks that rel is a clean, slash-separated relative path below a
// root and returns its components.
func split(rel string) ([]string, error) {
	if rel == "." || !fs.ValidPath(rel) {
		return nil, fmt.Errorf("putback: not a clean relative path: %q", rel)
	}
	return strings.Split(rel, "/"), nil
}

func fdOf(dir *os.File) int { return int(dir.Fd()) }

func openRoot(path string) (*os.File, error) {
	fd, err := unix.Open(path, dirFlags, 0)
	if err != nil {
		return nil, pathErr("open", path, err)
	}
	return os.NewFile(uintptr(fd), path), nil
}

func openDirAt(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(fdOf(dir), name, dirFlags, 0)
	if err != nil {
		return nil, pathErr("openat", filepath.Join(dir.Name(), name), err)
	}
	return os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name)), nil
}

// descend opens the directory parts below root one component at a time
// without following symbolic links. With create, missing components are
// made with mode. A component that is a link or not a directory fails with
// errUnsafe; a missing one, without create, with an error matching
// fs.ErrNotExist.
func descend(root *os.File, parts []string, create bool, mode uint32) (*os.File, error) {
	d, err := openDirAt(root, ".")
	if err != nil {
		return nil, err
	}
	for _, p := range parts {
		next, err := openDirAt(d, p)
		if create && errors.Is(err, unix.ENOENT) {
			if err = unix.Mkdirat(fdOf(d), p, mode); err == nil || errors.Is(err, unix.EEXIST) {
				next, err = openDirAt(d, p)
			}
		}
		d.Close()
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
			return nil, pathErr("open", filepath.Join(d.Name(), p), errUnsafe)
		}
		if err != nil {
			return nil, err
		}
		d = next
	}
	return d, nil
}

func lstatAt(dir *os.File, name string) (st unix.Stat_t, ok bool, err error) {
	err = unix.Fstatat(fdOf(dir), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	switch {
	case err == nil:
		return st, true, nil
	case errors.Is(err, unix.ENOENT):
		return st, false, nil
	}
	return st, false, pathErr("lstat", filepath.Join(dir.Name(), name), err)
}

func regular(st *unix.Stat_t) bool { return st.Mode&unix.S_IFMT == unix.S_IFREG }

// openRegular opens name in dir for reading when it is a regular file. ok
// is false when there is nothing at name; anything other than a regular
// file fails with errNotRegular. The file is opened without following a
// link or blocking on a FIFO and must be the one lstat saw. st is its fstat.
func openRegular(dir *os.File, name string) (f *os.File, st unix.Stat_t, ok bool, err error) {
	st, ok, err = lstatAt(dir, name)
	if err != nil || !ok {
		return nil, st, ok, err
	}
	p := filepath.Join(dir.Name(), name)
	if !regular(&st) {
		return nil, st, true, pathErr("open", p, errNotRegular)
	}
	fd, err := unix.Openat(fdOf(dir), name, readFlags, 0)
	if errors.Is(err, unix.ELOOP) {
		return nil, st, true, pathErr("open", p, errNotRegular)
	}
	if err != nil {
		return nil, st, true, pathErr("openat", p, err)
	}
	var got unix.Stat_t
	if err := unix.Fstat(fd, &got); err != nil {
		unix.Close(fd)
		return nil, st, true, pathErr("fstat", p, err)
	}
	if !regular(&got) || got.Dev != st.Dev || got.Ino != st.Ino {
		unix.Close(fd)
		return nil, st, true, pathErr("open", p, errNotRegular)
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		unix.Close(fd)
		return nil, st, true, pathErr("fcntl", p, err)
	}
	return os.NewFile(uintptr(fd), p), got, true, nil
}

// hashAt returns the hex SHA-256 of the regular file name in dir, or "" when
// there is nothing at name.
func hashAt(dir *os.File, name string) (string, error) {
	f, _, ok, err := openRegular(dir, name)
	if err != nil || !ok {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func cloneUnsupported(err error) bool {
	return errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EXDEV)
}

// backupFile makes name in dst a copy of the open regular file f, which st
// describes, replacing an earlier backup there: a clone of f when the
// volumes allow, else a copy with the same permissions and times. It
// returns the SHA-256 of the copy.
func backupFile(f *os.File, st *unix.Stat_t, dst *os.File, name string) (string, error) {
	if err := unix.Unlinkat(fdOf(dst), name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return "", pathErr("unlinkat", filepath.Join(dst.Name(), name), err)
	}
	err := fclonefileat(fdOf(f), fdOf(dst), name, 0)
	if err == nil {
		return hashAt(dst, name)
	}
	if !cloneUnsupported(err) {
		return "", pathErr("fclonefileat", f.Name(), err)
	}
	fd, err := unix.Openat(fdOf(dst), name, newFlags, 0o600)
	if err != nil {
		return "", pathErr("openat", filepath.Join(dst.Name(), name), err)
	}
	out := os.NewFile(uintptr(fd), filepath.Join(dst.Name(), name))
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), f)
	if err == nil {
		err = unix.Fchmod(fd, uint32(st.Mode&0o7777))
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = setTimes(dst, name, st)
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func setTimes(dir *os.File, name string, st *unix.Stat_t) error {
	ts := []unix.Timespec{st.Atim, st.Mtim}
	if err := unix.UtimesNanoAt(fdOf(dir), name, ts, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return pathErr("utimensat", filepath.Join(dir.Name(), name), err)
	}
	return nil
}

// place makes name in dir a copy of the regular file src, an absolute path
// in a backup: the copy is made as tmp in dir, cloned when the volumes allow,
// given the permission bits mode unless mode is 0, and renamed over name.
// renameat replaces the entry name itself; it never writes through a link.
// placed runs between the copy and the rename.
func place(src string, dir *os.File, name, tmp string, mode uint32, placed func()) error {
	if err := unix.Unlinkat(fdOf(dir), tmp, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return pathErr("unlinkat", filepath.Join(dir.Name(), tmp), err)
	}
	err := clonefileat(unix.AT_FDCWD, src, fdOf(dir), tmp, unix.CLONE_NOFOLLOW)
	if err != nil && cloneUnsupported(err) {
		err = copyFile(src, dir, tmp)
	} else if err != nil {
		err = pathErr("clonefileat", src, err)
	}
	if err == nil {
		var st unix.Stat_t
		if st, _, err = lstatAt(dir, tmp); err == nil && !regular(&st) {
			err = pathErr("place", src, errNotRegular)
		}
	}
	if err == nil && mode != 0 {
		if err = unix.Fchmodat(fdOf(dir), tmp, mode, 0); err != nil {
			err = pathErr("fchmodat", filepath.Join(dir.Name(), tmp), err)
		}
	}
	if err == nil {
		placed()
		if err = unix.Renameat(fdOf(dir), tmp, fdOf(dir), name); err != nil {
			err = pathErr("renameat", filepath.Join(dir.Name(), name), err)
		}
	}
	if err != nil {
		unix.Unlinkat(fdOf(dir), tmp, 0)
	}
	return err
}

// copyFile copies the regular file src to the new file name in dir with the
// same permissions and times.
func copyFile(src string, dir *os.File, name string) error {
	parent, err := openRoot(filepath.Dir(src))
	if err != nil {
		return err
	}
	defer parent.Close()
	in, st, ok, err := openRegular(parent, filepath.Base(src))
	if err == nil && !ok {
		err = pathErr("open", src, fs.ErrNotExist)
	}
	if err != nil {
		return err
	}
	defer in.Close()
	fd, err := unix.Openat(fdOf(dir), name, newFlags, 0o600)
	if err != nil {
		return pathErr("openat", filepath.Join(dir.Name(), name), err)
	}
	out := os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name))
	_, err = io.Copy(out, in)
	if err == nil {
		err = unix.Fchmod(fd, uint32(st.Mode&0o7777))
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return setTimes(dir, name, &st)
}

// prune removes, deepest first, the directories on the way to parts in ws
// that are empty and that mirror (a backup tree of the same paths) does
// not have: the write being undone made them. It stops at the first
// directory that mirror has or that is not empty.
func prune(ws, mirror *os.File, parts []string) {
	for i := len(parts) - 1; i > 0; i-- {
		if d, err := descend(mirror, parts[:i], false, 0); err == nil {
			d.Close()
			return
		}
		parent, err := descend(ws, parts[:i-1], false, 0)
		if err != nil {
			return
		}
		err = unix.Unlinkat(fdOf(parent), parts[i-1], unix.AT_REMOVEDIR)
		parent.Close()
		if err != nil {
			return
		}
	}
}

// sameStat reports whether two stats describe the same, unchanged file:
// any write or metadata change moves ctime.
func sameStat(a, b *unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode && a.Size == b.Size && a.Mtim == b.Mtim && a.Ctim == b.Ctim
}
