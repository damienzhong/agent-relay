package worktree

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrObjectsCorrupt means an object in the task's object directory failed
// verification: a loose object that does not hash to its name, or a pack
// git verify-pack rejects. Nothing was copied into the shared object store;
// the round is not done.
var ErrObjectsCorrupt = errors.New("worktree: task objects failed verification")

var (
	looseDirRE = regexp.MustCompile(`^[0-9a-f]{2}$`)
	hexRE      = regexp.MustCompile(`^[0-9a-f]+$`)
)

// stagePrefix names the private directory in the shared object store where
// MergeObjects stages copies. git reads only xx/, pack/ and info/ there;
// git prune deletes tmp_* entries (git gc only those two weeks old), which
// clears what a crash leaves behind.
const stagePrefix = "tmp_agentrelay_"

// MergeObjects verifies the objects in the task's object directory and
// copies them into the repository's shared object store, so the user's own
// git can read the branch. It first rewrites info/alternates (the AI can
// change it) and returns ErrBranchGone when the branch does not exist.
// Every loose object and every pack (a .pack with its .idx) is first
// copied, without following symlinks, into a private directory inside the
// shared store, and the copy is checked: a loose object must inflate to
// "<type> <size>\0<content>" whose hash is its name, a pack must pass a
// hardened git verify-pack. Only when every copy passes are they linked
// into place, packs .pack before .idx; objects already in the shared store
// are skipped, never replaced. Otherwise it returns ErrObjectsCorrupt and
// nothing is merged. Checking the copies, not the originals, means the AI
// cannot swap an object between the check and the copy.
//
// It reads only the task's objects, not the shared store (no git fsck).
// Call it after every run, after AutoCommit and before pushing.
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
	if _, err := c.tip(ctx); err != nil {
		return err
	}
	format, err := c.objectFormat(ctx)
	if err != nil {
		return err
	}
	objs, err := c.taskObjects(format.hexLen)
	if err != nil || len(objs) == 0 {
		return err
	}
	shared := filepath.Join(c.gitDir(), "objects")
	stage, err := os.MkdirTemp(shared, stagePrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	for i := range objs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.stageAndVerify(ctx, stage, &objs[i], format); err != nil {
			return err
		}
	}
	for _, o := range objs {
		for _, f := range o.files {
			if err := linkObject(f.staged, filepath.Join(shared, f.rel)); err != nil {
				return err
			}
		}
	}
	return nil
}

// objectGit runs a command for the task that needs no work tree, with the
// task's object directory, from the workspace directory; it works whether
// or not the worktree directory exists.
func (c Copy) objectGit(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	env := []string{"GIT_OBJECT_DIRECTORY=" + c.ObjectDir, "GIT_INDEX_FILE=" + noIndex}
	return c.Repo.run(ctx, timeout, c.Dir, env, args...)
}

// objectFormat is the repository's hash: the length of an object name in
// hex and the hash function.
type objectFormat struct {
	hexLen  int
	newHash func() hash.Hash
}

func (c Copy) objectFormat(ctx context.Context) (objectFormat, error) {
	out, err := c.Repo.repoGit(ctx, "rev-parse", "--show-object-format")
	switch {
	case err != nil:
		return objectFormat{}, err
	case out == "sha1":
		return objectFormat{40, sha1.New}, nil
	case out == "sha256":
		return objectFormat{64, sha256.New}, nil
	}
	return objectFormat{}, fmt.Errorf("worktree: unknown object format %q", out)
}

// taskObject is a loose object (one file) or a pack (.pack, then .idx).
type taskObject struct {
	name  string // loose: the object name; pack: "pack-<hash>"
	pack  bool
	files []objectFile
}

type objectFile struct {
	rel    string // relative to the object directory, the same in the shared store
	staged string // the checked copy, once staged
}

// taskObjects lists what git would read in the task's object directory:
// loose objects xx/<rest> and packs pack/pack-<hash>.idx with their .pack.
// Entries with those names that are symlinks or of the wrong type are
// ErrUnsafePath; other names, and a .pack or .idx without its partner
// (git ignores those), are skipped.
func (c Copy) taskObjects(hexLen int) ([]taskObject, error) {
	tops, err := os.ReadDir(c.ObjectDir)
	if err != nil {
		return nil, err
	}
	var out []taskObject
	for _, top := range tops {
		dir := top.Name()
		if !looseDirRE.MatchString(dir) && dir != "pack" {
			continue
		}
		if err := lstatType(filepath.Join(c.ObjectDir, dir), true); err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(filepath.Join(c.ObjectDir, dir))
		if err != nil {
			return nil, err
		}
		exts := map[string][]string{} // pack base -> extensions present
		for _, e := range entries {
			name := e.Name()
			rel := filepath.Join(dir, name)
			if dir != "pack" {
				if len(name) != hexLen-2 || !hexRE.MatchString(name) {
					continue
				}
				if err := lstatType(filepath.Join(c.ObjectDir, rel), false); err != nil {
					return nil, err
				}
				out = append(out, taskObject{name: dir + name, files: []objectFile{{rel: rel}}})
				continue
			}
			base, ext, ok := strings.Cut(name, ".")
			if !ok || (ext != "pack" && ext != "idx") || !strings.HasPrefix(base, "pack-") ||
				len(base) != len("pack-")+hexLen || !hexRE.MatchString(base[len("pack-"):]) {
				continue
			}
			if err := lstatType(filepath.Join(c.ObjectDir, rel), false); err != nil {
				return nil, err
			}
			exts[base] = append(exts[base], ext)
		}
		for _, base := range slices.Sorted(maps.Keys(exts)) {
			if len(exts[base]) == 2 {
				out = append(out, taskObject{name: base, pack: true, files: []objectFile{
					{rel: filepath.Join("pack", base+".pack")}, {rel: filepath.Join("pack", base+".idx")},
				}})
			}
		}
	}
	return out, nil
}

// stageAndVerify copies o's files into stage and checks the copies.
func (c Copy) stageAndVerify(ctx context.Context, stage string, o *taskObject, format objectFormat) error {
	for i := range o.files {
		f := &o.files[i]
		f.staged = filepath.Join(stage, filepath.Base(f.rel))
		if !o.pack {
			f.staged = filepath.Join(stage, o.name)
		}
		if err := stageFile(filepath.Join(c.ObjectDir, f.rel), f.staged); err != nil {
			return err
		}
	}
	if !o.pack {
		if err := verifyLoose(o.files[0].staged, o.name, format.newHash); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrObjectsCorrupt, o.files[0].rel, err)
		}
		return nil
	}
	env := []string{"GIT_INDEX_FILE=" + noIndex}
	if _, err := c.Repo.run(ctx, verifyTimeout, c.Dir, env, "verify-pack", o.files[1].staged); err != nil {
		if exitCode(err) > 0 {
			return fmt.Errorf("%w: pack/%s: %v", ErrObjectsCorrupt, o.name, err)
		}
		return err
	}
	return nil
}

// stageFile copies src, a regular file in the AI's range opened without
// following a symlink or blocking on a FIFO, to a new file dst.
func stageFile(src, dst string) error {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return unsafe("%s is a symlink", src)
		}
		return err
	}
	defer in.Close()
	if fi, err := in.Stat(); err != nil {
		return err
	} else if !fi.Mode().IsRegular() {
		return unsafe("%s has type %v", src, fi.Mode().Type())
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(dst, 0o444)
	}
	return err
}

// linkObject hard-links a checked copy to dst unless dst exists, so readers
// never see a partial file and an existing object is never replaced.
func linkObject(staged, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Link(staged, dst); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// maxHeader bounds a loose object header, as git's MAX_HEADER_LEN does.
const maxHeader = 32

var objectTypes = map[string]bool{"blob": true, "tree": true, "commit": true, "tag": true}

// verifyLoose checks the loose object file at path, as git fsck does: one
// zlib stream (checksum included) inflating to "<type> <size>\0" and
// exactly size bytes of content, nothing after the stream, and the hash of
// header and content equal to name.
func verifyLoose(path, name string, newHash func() hash.Hash) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	br := bufio.NewReader(f) // an io.ByteReader: zlib reads no further than its stream
	zr, err := zlib.NewReader(br)
	if err != nil {
		return fmt.Errorf("not a zlib stream: %v", err)
	}
	defer zr.Close()
	header := make([]byte, 0, maxHeader)
	one := make([]byte, 1)
	for len(header) < maxHeader {
		if _, err := io.ReadFull(zr, one); err != nil {
			return fmt.Errorf("header: %v", err)
		}
		header = append(header, one[0])
		if one[0] == 0 {
			break
		}
	}
	typ, sizeText, ok := bytes.Cut(bytes.TrimSuffix(header, []byte{0}), []byte{' '})
	size, err := strconv.ParseInt(string(sizeText), 10, 64)
	if header[len(header)-1] != 0 || !ok || !objectTypes[string(typ)] || err != nil || size < 0 ||
		strconv.FormatInt(size, 10) != string(sizeText) {
		return fmt.Errorf("bad header %q", header)
	}
	h := newHash()
	h.Write(header)
	n, err := io.Copy(h, io.LimitReader(zr, size+1)) // EOF only after the zlib checksum matched
	if err != nil {
		return fmt.Errorf("content: %v", err)
	}
	if n != size {
		return fmt.Errorf("content is %d bytes, header says %d", n, size)
	}
	if _, err := br.ReadByte(); err != io.EOF {
		return errors.New("garbage after the zlib stream")
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != name {
		return fmt.Errorf("content hashes to %s", got)
	}
	return nil
}
