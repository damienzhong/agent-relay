package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// ErrObjectsCorrupt means git fsck rejected the task's objects. Nothing was
// copied into the shared object store; the round is not done.
var ErrObjectsCorrupt = errors.New("worktree: task objects failed git fsck")

var (
	looseDirRE  = regexp.MustCompile(`^[0-9a-f]{2}$`)
	looseFileRE = regexp.MustCompile(`^(?:[0-9a-f]{38}|[0-9a-f]{62})$`)
	packFileRE  = regexp.MustCompile(`^pack-(?:[0-9a-f]{40}|[0-9a-f]{64})\.(?:pack|idx)$`)
)

// MergeObjects checks the task's object directory and copies its objects
// into the repository's shared object store, so the user's own git can read
// the branch. git fsck runs with the same GIT_OBJECT_DIRECTORY and the
// branch tip as its only head (the default heads would include other
// tasks' branches whose objects are not merged yet). When it fails,
// MergeObjects returns ErrObjectsCorrupt and copies nothing. Loose objects
// and packs (.pack, then .idx) already in the shared store are skipped.
//
// Call it after every run, and again after AutoCommit.
func (c Copy) MergeObjects(ctx context.Context) error {
	if err := c.check(); err != nil {
		return err
	}
	if err := c.checkPaths(); err != nil {
		return err
	}
	if err := c.prepareObjects(); err != nil {
		return err
	}
	tip, err := c.tip(ctx)
	if err != nil {
		return err
	}
	if err := c.walkObjects(nil); err != nil {
		return err
	}
	if _, err := c.objectGit(ctx, fsckTimeout, "fsck", "--no-dangling", "--no-progress", tip); err != nil {
		if exitCode(err) > 0 {
			return fmt.Errorf("%w: %v", ErrObjectsCorrupt, err)
		}
		return err
	}
	shared := filepath.Join(c.gitDir(), "objects")
	return c.walkObjects(func(rel string) error {
		return copyObject(filepath.Join(c.ObjectDir, rel), filepath.Join(shared, rel))
	})
}

// objectGit runs a command for the task that needs no work tree, with the
// task's object directory, from the workspace directory; it works whether
// or not the worktree directory exists.
func (c Copy) objectGit(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	env := []string{"GIT_OBJECT_DIRECTORY=" + c.ObjectDir, "GIT_INDEX_FILE=" + noIndex}
	return c.Repo.run(ctx, timeout, c.Dir, env, args...)
}

// walkObjects calls fn with the path, relative to the object directory, of
// every loose object and every pack's .pack and then .idx. Entries git would
// read that are symlinks or of the wrong type are ErrUnsafePath, so neither
// fsck nor the copy follows them; other names are ignored.
func (c Copy) walkObjects(fn func(rel string) error) error {
	visit := func(rel string, dir bool) error {
		if err := lstatType(filepath.Join(c.ObjectDir, rel), dir); err != nil {
			return err
		}
		if fn == nil || dir {
			return nil
		}
		return fn(rel)
	}
	tops, err := os.ReadDir(c.ObjectDir)
	if err != nil {
		return err
	}
	for _, top := range tops {
		name := top.Name()
		if !looseDirRE.MatchString(name) && name != "pack" {
			continue
		}
		if err := visit(name, true); err != nil {
			return err
		}
		entries, err := os.ReadDir(filepath.Join(c.ObjectDir, name))
		if err != nil {
			return err
		}
		var idx []string
		for _, e := range entries {
			rel := filepath.Join(name, e.Name())
			switch {
			case name != "pack" && looseFileRE.MatchString(e.Name()):
				err = visit(rel, false)
			case name == "pack" && packFileRE.MatchString(e.Name()) && strings.HasSuffix(e.Name(), ".idx"):
				idx = append(idx, rel) // after every .pack: git finds packs by .idx
			case name == "pack" && packFileRE.MatchString(e.Name()):
				err = visit(rel, false)
			}
			if err != nil {
				return err
			}
		}
		for _, rel := range idx {
			if err := visit(rel, false); err != nil {
				return err
			}
		}
	}
	return nil
}

// copyObject copies src to dst unless dst exists. The data goes to a
// temporary file in dst's directory that is hard-linked into place, so
// readers never see a partial file and an existing one is never replaced.
func copyObject(src, dst string) error {
	if _, err := os.Lstat(dst); err == nil {
		return nil
	}
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	if fi, err := in.Stat(); err != nil {
		return err
	} else if !fi.Mode().IsRegular() {
		return unsafe("%s has type %v", src, fi.Mode().Type())
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), "tmp_obj_")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, in)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o444)
	}
	if err == nil {
		if err = os.Link(tmp.Name(), dst); errors.Is(err, fs.ErrExist) {
			err = nil
		}
	}
	return err
}
