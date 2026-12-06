package plaincopy

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// UpdateBase makes base/<rel> match files/<rel> once put-back has handled
// the file (written it back, or the owner kept their own version), so it
// leaves the list of changes until files/ changes again. A regular file in
// files/ is cloned (or copied, keeping its times) over base/<rel>; when
// files/ has nothing at rel, base/<rel> is removed, with the directories
// this leaves empty that files/ does not have. rel is an Entry.Path.
//
// Neither tree is followed through a symbolic link: a parent component that
// is a link or a file fails with ErrUnsafePath, and anything at rel other
// than a regular file or nothing fails with ErrNotRegular.
func UpdateBase(dir, rel string) error {
	parts, err := splitRel(rel)
	if err != nil {
		return err
	}
	c, err := openCopy(dir)
	if err != nil {
		return err
	}
	defer c.close()

	name := parts[len(parts)-1]
	fparent, err := descend(c.files, parts[:len(parts)-1], false)
	if errors.Is(err, fs.ErrNotExist) {
		return c.removeBase(parts)
	}
	if err != nil {
		return err
	}
	defer fparent.Close()
	st, ok, err := lstatAt(fparent, name)
	switch {
	case err != nil:
		return err
	case !ok:
		return c.removeBase(parts)
	case kindOf(&st) != Regular:
		return pathErr("update base", rel, ErrNotRegular)
	}
	return c.replaceBase(parts, fparent, name, &st)
}

// RestoreBase sets base/<rel> back to an earlier version when a put-back is
// undone or rolled back. backup is the absolute path of a regular file with
// that version (the put-back's copy of base/<rel>), or "" when base/ had
// nothing at rel, in which case base/<rel> is removed as in UpdateBase.
func RestoreBase(dir, rel, backup string) error {
	parts, err := splitRel(rel)
	if err != nil {
		return err
	}
	c, err := openCopy(dir)
	if err != nil {
		return err
	}
	defer c.close()
	if backup == "" {
		return c.removeBase(parts)
	}
	if !filepath.IsAbs(backup) {
		return pathErr("restore base", backup, ErrBadPath)
	}
	st, ok, err := lstatAt(nil, backup)
	if err != nil {
		return err
	}
	if !ok {
		return pathErr("restore base", backup, fs.ErrNotExist)
	}
	if kindOf(&st) != Regular {
		return pathErr("restore base", backup, ErrNotRegular)
	}
	return c.replaceBase(parts, nil, backup, &st)
}

// copyDirs holds the copy root (for temporary files) and its two trees.
type copyDirs struct {
	root, files, base *os.File
}

func openCopy(dir string) (*copyDirs, error) {
	root, err := openRoot(dir)
	if err != nil {
		return nil, err
	}
	files, err := openDirAt(root, filesName)
	if err != nil {
		root.Close()
		return nil, err
	}
	base, err := openDirAt(root, baseName)
	if err != nil {
		files.Close()
		root.Close()
		return nil, err
	}
	return &copyDirs{root, files, base}, nil
}

func (c *copyDirs) close() {
	c.base.Close()
	c.files.Close()
	c.root.Close()
}

// replaceBase puts the regular file sname in src (described by st) at
// base/<parts>: it is cloned or copied to a temporary name in the copy root,
// outside both trees, then renamed over the old entry.
func (c *copyDirs) replaceBase(parts []string, src *os.File, sname string, st *unix.Stat_t) error {
	bparent, err := descend(c.base, parts[:len(parts)-1], true)
	if err != nil {
		return err
	}
	defer bparent.Close()
	tmp := tempName()
	err = clonefileat(fdOf(src), sname, int(c.root.Fd()), tmp, unix.CLONE_NOFOLLOW)
	if err != nil && cloneUnsupported(err) {
		err = copyFileAt(src, sname, st, c.root, tmp)
	} else if err != nil {
		err = pathErr("clonefileat", nameAt(src, sname), err)
	}
	if err == nil {
		// The source may have been swapped for a link since it was checked.
		var got unix.Stat_t
		if got, _, err = lstatAt(c.root, tmp); err == nil && kindOf(&got) != Regular {
			err = pathErr("update base", nameAt(src, sname), ErrNotRegular)
		}
	}
	if err == nil {
		name := parts[len(parts)-1]
		if err = unix.Renameat(int(c.root.Fd()), tmp, int(bparent.Fd()), name); err != nil {
			err = pathErr("renameat", nameAt(bparent, name), err)
		}
	}
	if err != nil {
		unix.Unlinkat(int(c.root.Fd()), tmp, 0)
	}
	return noSpace(err)
}

// removeBase removes the non-directory base/<parts>, then each parent that
// is left empty and that files/ does not have, deepest first.
func (c *copyDirs) removeBase(parts []string) error {
	n := len(parts)
	bparent, err := descend(c.base, parts[:n-1], false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	err = unix.Unlinkat(int(bparent.Fd()), parts[n-1], 0)
	if err != nil && !errors.Is(err, unix.ENOENT) {
		err = pathErr("unlinkat", nameAt(bparent, parts[n-1]), err)
		bparent.Close()
		return err
	}
	bparent.Close()
	for i := n - 1; i > 0; i-- {
		if d, err := descend(c.files, parts[:i], false); err == nil {
			d.Close()
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			break
		}
		p, err := descend(c.base, parts[:i-1], false)
		if err != nil {
			break
		}
		err = unix.Unlinkat(int(p.Fd()), parts[i-1], unix.AT_REMOVEDIR)
		p.Close()
		if err != nil {
			break // not empty
		}
	}
	return nil
}

// tempName is a name for a file being made in the copy root before it is
// renamed into base/.
func tempName() string {
	return ".agentrelay-" + rand.Text() + ".tmp"
}
