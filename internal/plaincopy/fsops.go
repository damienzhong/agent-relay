package plaincopy

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

// System calls that tests replace to simulate volumes without clone support
// or without free space.
var (
	clonefile   = unix.Clonefile
	clonefileat = unix.Clonefileat
	statfs      = unix.Statfs
)

const (
	dirFlags  = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	readFlags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	newFlags  = unix.O_WRONLY | unix.O_CREAT | unix.O_EXCL | unix.O_NOFOLLOW | unix.O_CLOEXEC
)

var errChanged = errors.New("file changed while it was being read")

func pathErr(op, path string, err error) error {
	return &fs.PathError{Op: op, Path: path, Err: err}
}

// fdOf returns the descriptor of dir; a nil dir stands for the current
// directory, used with absolute names.
func fdOf(dir *os.File) int {
	if dir == nil {
		return unix.AT_FDCWD
	}
	return int(dir.Fd())
}

func nameAt(dir *os.File, name string) string {
	if dir == nil {
		return name
	}
	return filepath.Join(dir.Name(), name)
}

// openRoot opens the directory at path, which must not be a symbolic link.
func openRoot(path string) (*os.File, error) {
	fd, err := unix.Open(path, dirFlags, 0)
	if err != nil {
		return nil, pathErr("open", path, err)
	}
	return os.NewFile(uintptr(fd), path), nil
}

// openDirAt opens the directory name in dir. A symbolic link fails with
// ELOOP and a non-directory with ENOTDIR.
func openDirAt(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(fdOf(dir), name, dirFlags, 0)
	if err != nil {
		return nil, pathErr("openat", nameAt(dir, name), err)
	}
	return os.NewFile(uintptr(fd), nameAt(dir, name)), nil
}

// lstatAt stats name in dir without following a symbolic link. ok is false
// when there is no such entry.
func lstatAt(dir *os.File, name string) (st unix.Stat_t, ok bool, err error) {
	err = unix.Fstatat(fdOf(dir), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	switch {
	case err == nil:
		return st, true, nil
	case errors.Is(err, unix.ENOENT):
		return st, false, nil
	}
	return st, false, pathErr("lstat", nameAt(dir, name), err)
}

// Kind is the type of a directory entry, as lstat reports it.
type Kind string

const (
	None    Kind = ""        // nothing at the path
	Regular Kind = "file"    // regular file
	Symlink Kind = "symlink" // symbolic link, never followed
	Dir     Kind = "dir"     // only where a directory and a non-directory swapped places
	Other   Kind = "other"   // FIFO, socket or device
)

func kindOf(st *unix.Stat_t) Kind {
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		return Regular
	case unix.S_IFDIR:
		return Dir
	case unix.S_IFLNK:
		return Symlink
	}
	return Other
}

// readNames lists dir in byte order.
func readNames(dir *os.File) ([]string, error) {
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	return names, nil
}

// descend opens the directory parts (path components) below root, one
// component at a time and without following symbolic links. With create,
// missing components are made. A component that is a symbolic link or not a
// directory fails with ErrUnsafePath; a missing one, without create, with an
// error matching fs.ErrNotExist.
func descend(root *os.File, parts []string, create bool) (*os.File, error) {
	d, err := openDirAt(root, ".")
	if err != nil {
		return nil, err
	}
	for _, p := range parts {
		next, err := openDirAt(d, p)
		if create && errors.Is(err, unix.ENOENT) {
			if err = unix.Mkdirat(int(d.Fd()), p, 0o755); err == nil || errors.Is(err, unix.EEXIST) {
				next, err = openDirAt(d, p)
			}
		}
		d.Close()
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
			return nil, pathErr("open", nameAt(d, p), ErrUnsafePath)
		}
		if err != nil {
			return nil, err
		}
		d = next
	}
	return d, nil
}

// openFileAt opens the regular file name in dir for reading. It does not
// follow a symbolic link, does not block on a FIFO, and fails unless the
// file is a regular file and, when want is not nil, the one want describes.
func openFileAt(dir *os.File, name string, want *unix.Stat_t) (*os.File, error) {
	p := nameAt(dir, name)
	fd, err := unix.Openat(fdOf(dir), name, readFlags, 0)
	if err != nil {
		return nil, pathErr("openat", p, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, pathErr("fstat", p, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || want != nil && (st.Dev != want.Dev || st.Ino != want.Ino) {
		unix.Close(fd)
		return nil, pathErr("open", p, errChanged)
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		unix.Close(fd)
		return nil, pathErr("fcntl", p, err)
	}
	return os.NewFile(uintptr(fd), p), nil
}

// readlinkAt returns the target of the symbolic link name in dir; size is
// its length from lstat.
func readlinkAt(dir *os.File, name string, size int64) (string, error) {
	for n := max(int(size)+1, 64); ; n *= 2 {
		buf := make([]byte, n)
		k, err := unix.Readlinkat(fdOf(dir), name, buf)
		if err != nil {
			return "", pathErr("readlinkat", nameAt(dir, name), err)
		}
		if k < n {
			return string(buf[:k]), nil
		}
	}
}

// setTimes gives name in dir the access and modification times in st,
// without following a symbolic link.
func setTimes(dir *os.File, name string, st *unix.Stat_t) error {
	ts := []unix.Timespec{st.Atim, st.Mtim}
	if err := unix.UtimesNanoAt(fdOf(dir), name, ts, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return pathErr("utimensat", nameAt(dir, name), err)
	}
	return nil
}

// copyFileAt copies the regular file sname in src, described by st, to the
// new file dname in dst with the same permissions and times.
func copyFileAt(src *os.File, sname string, st *unix.Stat_t, dst *os.File, dname string) error {
	in, err := openFileAt(src, sname, st)
	if err != nil {
		return err
	}
	defer in.Close()
	fd, err := unix.Openat(fdOf(dst), dname, newFlags, 0o600)
	if err != nil {
		return pathErr("openat", nameAt(dst, dname), err)
	}
	out := os.NewFile(uintptr(fd), nameAt(dst, dname))
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(fs.FileMode(st.Mode & 0o777))
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return setTimes(dst, dname, st)
}

// copier makes a regular copy of a tree: directories, regular files and
// symbolic links (as links, not followed). FIFOs, sockets and devices are
// left out and listed.
type copier struct {
	skipped []string
}

// copyTree copies the directory src to dst, which must not exist.
func copyTree(src, dst string) ([]string, error) {
	s, err := openRoot(src)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(s.Fd()), &st); err != nil {
		return nil, pathErr("fstat", src, err)
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return nil, err
	}
	d, err := openRoot(dst)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	var c copier
	if err := c.dir(s, d, ""); err != nil {
		return nil, err
	}
	if err := unix.Fchmod(int(d.Fd()), uint32(st.Mode)&0o7777); err != nil {
		return nil, pathErr("fchmod", dst, err)
	}
	return c.skipped, nil
}

func (c *copier) dir(src, dst *os.File, rel string) error {
	names, err := readNames(src)
	if err != nil {
		return err
	}
	for _, name := range names {
		st, ok, err := lstatAt(src, name)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		p := joinRel(rel, name)
		switch kindOf(&st) {
		case Dir:
			// Writable while it is filled; the source mode is applied after.
			if err := unix.Mkdirat(int(dst.Fd()), name, 0o700); err != nil {
				return pathErr("mkdirat", nameAt(dst, name), err)
			}
			if err := c.subdir(src, dst, name, p, &st); err != nil {
				return err
			}
		case Regular:
			if err := copyFileAt(src, name, &st, dst, name); err != nil {
				return err
			}
		case Symlink:
			target, err := readlinkAt(src, name, st.Size)
			if err != nil {
				return err
			}
			if err := unix.Symlinkat(target, int(dst.Fd()), name); err != nil {
				return pathErr("symlinkat", nameAt(dst, name), err)
			}
			if err := setTimes(dst, name, &st); err != nil {
				return err
			}
		default:
			c.skipped = append(c.skipped, p)
		}
	}
	return nil
}

func (c *copier) subdir(src, dst *os.File, name, rel string, st *unix.Stat_t) error {
	s, err := openDirAt(src, name)
	if err != nil {
		return err
	}
	defer s.Close()
	d, err := openDirAt(dst, name)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := c.dir(s, d, rel); err != nil {
		return err
	}
	if err := unix.Fchmod(int(d.Fd()), uint32(st.Mode)&0o7777); err != nil {
		return pathErr("fchmod", d.Name(), err)
	}
	return nil
}

// removeAllAt removes name in dir and, when it is a directory, everything
// below it, without following symbolic links.
func removeAllAt(dir *os.File, name string) error {
	st, ok, err := lstatAt(dir, name)
	if err != nil || !ok {
		return err
	}
	if kindOf(&st) != Dir {
		if err := unix.Unlinkat(int(dir.Fd()), name, 0); err != nil {
			return pathErr("unlinkat", nameAt(dir, name), err)
		}
		return nil
	}
	sub, err := openDirAt(dir, name)
	if err != nil {
		return err
	}
	names, err := readNames(sub)
	for _, n := range names {
		if err != nil {
			break
		}
		err = removeAllAt(sub, n)
	}
	sub.Close()
	if err != nil {
		return err
	}
	if err := unix.Unlinkat(int(dir.Fd()), name, unix.AT_REMOVEDIR); err != nil {
		return pathErr("rmdir", nameAt(dir, name), err)
	}
	return nil
}

func joinRel(rel, name string) string {
	if rel == "" {
		return name
	}
	return rel + "/" + name
}
