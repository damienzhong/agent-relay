package plaincopy

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// Change is how an entry differs between files/ and base/. The values match
// put_back_file.change.
type Change string

const (
	Added    Change = "added"    // only in files/
	Modified Change = "modified" // in both, with a different type or content
	Deleted  Change = "deleted"  // only in base/
)

// Entry is one change not yet put back.
type Entry struct {
	Path     string // slash-separated, relative to files/ and base/
	Change   Change
	Kind     Kind // what files/ has at Path; None when deleted
	BaseKind Kind // what base/ has at Path; None when added
}

// Diff lists the changes between files/ and base/ of the copy at dir, sorted
// by path. Entries are compared with lstat and never followed: first type,
// size and modification time, then the SHA-256 of regular files and the
// target of symbolic links when the times differ. A file whose content is
// unchanged is not listed, whatever its times.
//
// Directories are not listed: they are compared only by whether they exist,
// and show up through the entries below them. Where a directory and a
// non-directory swapped places, the path is one Modified entry with Kind
// or BaseKind Dir, and the directory's contents are not listed. Renames
// show up as a deletion and an addition, except on a file system that folds
// case or Unicode normalization, where two spellings of one name are
// compared as one entry under either spelling.
func Diff(dir string) ([]Entry, error) {
	var out []Entry
	err := diff(dir, func(e Entry) error {
		out = append(out, e)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

var errFound = errors.New("change found")

// Dirty reports whether the copy at dir has changes not yet put back: an
// entry Diff would list that PutBackable accepts. Differences put-back never
// writes (symbolic links, special files, anything under .git and the other
// protected paths) do not count, so they do not keep a copy from being
// cleaned up. It stops at the first such change.
func Dirty(dir string) (bool, error) {
	err := diff(dir, func(e Entry) error {
		if PutBackable(e) {
			return errFound
		}
		return nil
	})
	if errors.Is(err, errFound) {
		return true, nil
	}
	return false, err
}

// PutBackable reports whether put-back may write e into the workspace: e is
// a regular file, or absent, on both sides, and its path is not protected.
// A path is protected when a component is .git or .codex, or a component
// .kiro is followed by hooks, settings or agents: git, Kiro and Codex run
// what those directories hold, outside the agent's sandbox. Components are
// compared ignoring case and the code points HFS+ ignores in names, because
// the workspace volume may treat such a name as the protected one.
func PutBackable(e Entry) bool {
	if protected(e.Path) {
		return false
	}
	plain := func(k Kind) bool { return k == Regular || k == None }
	return plain(e.Kind) && plain(e.BaseKind) && (e.Kind == Regular || e.BaseKind == Regular)
}

func protected(path string) bool {
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		switch {
		case sameName(seg, ".git"), sameName(seg, ".codex"):
			return true
		case sameName(seg, ".kiro") && i+1 < len(segs):
			next := segs[i+1]
			if sameName(next, "hooks") || sameName(next, "settings") || sameName(next, "agents") {
				return true
			}
		}
	}
	return false
}

func isDotGit(name string) bool { return sameName(name, ".git") }

// sameName reports whether name is want, ignoring case and the code points
// HFS+ ignores.
func sameName(name, want string) bool {
	if !strings.ContainsFunc(name, hfsIgnorable) {
		return strings.EqualFold(name, want)
	}
	var b strings.Builder
	for _, r := range name {
		if !hfsIgnorable(r) {
			b.WriteRune(r)
		}
	}
	return strings.EqualFold(b.String(), want)
}

// hfsIgnorable reports the zero-width and direction code points HFS+
// leaves out when it compares names.
func hfsIgnorable(r rune) bool {
	return r >= 0x200c && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x206a && r <= 0x206f || r == 0xfeff
}

func diff(dir string, emit func(Entry) error) error {
	f, err := openRoot(FilesDir(dir))
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := openRoot(BaseDir(dir))
	if err != nil {
		return err
	}
	defer b.Close()
	return differ{emit}.dirs(f, b, "")
}

type differ struct {
	emit func(Entry) error
}

// dirs compares two directories present on both sides, walking their names
// in byte order.
func (d differ) dirs(f, b *os.File, rel string) error {
	fnames, err := readNames(f)
	if err != nil {
		return err
	}
	bnames, err := readNames(b)
	if err != nil {
		return err
	}
	// Entries already compared under another spelling of their name.
	var doneF, doneB map[uint64]bool
	for i, j := 0, 0; i < len(fnames) || j < len(bnames); {
		var name string
		var sf, sb unix.Stat_t
		var okF, okB bool
		var err error
		switch {
		case j == len(bnames) || i < len(fnames) && fnames[i] < bnames[j]:
			name = fnames[i]
			i++
			if sf, okF, err = lstatAt(f, name); err != nil {
				return err
			}
			if !okF || doneF[sf.Ino] {
				continue
			}
			// A file system that folds case or normalization may find the
			// name in base/ under another spelling.
			if sb, okB, err = lstatAt(b, name); err != nil {
				return err
			}
			if okB {
				doneB = mark(doneB, sb.Ino)
			}
		case i == len(fnames) || bnames[j] < fnames[i]:
			name = bnames[j]
			j++
			if sb, okB, err = lstatAt(b, name); err != nil {
				return err
			}
			if !okB || doneB[sb.Ino] {
				continue
			}
			if sf, okF, err = lstatAt(f, name); err != nil {
				return err
			}
			if okF {
				doneF = mark(doneF, sf.Ino)
			}
		default:
			name = fnames[i]
			i++
			j++
			if sf, okF, err = lstatAt(f, name); err != nil {
				return err
			}
			if sb, okB, err = lstatAt(b, name); err != nil {
				return err
			}
		}
		if err := d.entry(f, b, name, joinRel(rel, name), &sf, okF, &sb, okB); err != nil {
			return err
		}
	}
	return nil
}

func mark(m map[uint64]bool, ino uint64) map[uint64]bool {
	if m == nil {
		m = make(map[uint64]bool)
	}
	m[ino] = true
	return m
}

// entry compares name in f and b; okF and okB tell whether each side has it.
func (d differ) entry(f, b *os.File, name, p string, sf *unix.Stat_t, okF bool, sb *unix.Stat_t, okB bool) error {
	kf, kb := None, None
	if okF {
		kf = kindOf(sf)
	}
	if okB {
		kb = kindOf(sb)
	}
	switch {
	case kf == None && kb == None:
		return nil
	case kf == Dir && kb == Dir:
		return d.subdirs(f, b, name, p)
	case kf == Dir && kb == None:
		return d.only(f, name, p, Added)
	case kf == None && kb == Dir:
		return d.only(b, name, p, Deleted)
	case kb == None:
		return d.emit(Entry{Path: p, Change: Added, Kind: kf})
	case kf == None:
		return d.emit(Entry{Path: p, Change: Deleted, BaseKind: kb})
	case kf != kb:
		return d.emit(Entry{Path: p, Change: Modified, Kind: kf, BaseKind: kb})
	}
	same, err := sameContent(f, b, name, sf, sb, kf)
	if err != nil || same {
		return err
	}
	return d.emit(Entry{Path: p, Change: Modified, Kind: kf, BaseKind: kb})
}

func (d differ) subdirs(f, b *os.File, name, p string) error {
	sf, err := openDirAt(f, name)
	if err != nil {
		return err
	}
	defer sf.Close()
	sb, err := openDirAt(b, name)
	if err != nil {
		return err
	}
	defer sb.Close()
	return d.dirs(sf, sb, p)
}

// only reports every non-directory below the directory name in parent, which
// the other side does not have, as ch.
func (d differ) only(parent *os.File, name, p string, ch Change) error {
	sub, err := openDirAt(parent, name)
	if err != nil {
		return err
	}
	defer sub.Close()
	names, err := readNames(sub)
	if err != nil {
		return err
	}
	for _, n := range names {
		st, ok, err := lstatAt(sub, n)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		k := kindOf(&st)
		if k == Dir {
			if err := d.only(sub, n, p+"/"+n, ch); err != nil {
				return err
			}
			continue
		}
		e := Entry{Path: p + "/" + n, Change: ch, Kind: k}
		if ch == Deleted {
			e.Kind, e.BaseKind = None, k
		}
		if err := d.emit(e); err != nil {
			return err
		}
	}
	return nil
}

// sameContent compares two entries of kind k that lstat could not tell
// apart by type alone.
func sameContent(f, b *os.File, name string, sf, sb *unix.Stat_t, k Kind) (bool, error) {
	switch k {
	case Regular:
		if sf.Size != sb.Size {
			return false, nil
		}
		if sf.Mtim == sb.Mtim {
			return true, nil
		}
		hf, err := hashAt(f, name, sf)
		if err != nil {
			return false, err
		}
		hb, err := hashAt(b, name, sb)
		if err != nil {
			return false, err
		}
		return hf == hb, nil
	case Symlink:
		tf, err := readlinkAt(f, name, sf.Size)
		if err != nil {
			return false, err
		}
		tb, err := readlinkAt(b, name, sb.Size)
		if err != nil {
			return false, err
		}
		return tf == tb, nil
	}
	// FIFOs and sockets have no content; devices differ by number.
	return sf.Mode&unix.S_IFMT == sb.Mode&unix.S_IFMT && sf.Rdev == sb.Rdev, nil
}

// hashAt returns the SHA-256 of the regular file name in dir.
func hashAt(dir *os.File, name string, st *unix.Stat_t) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	f, err := openFileAt(dir, name, st)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return sum, err
	}
	h.Sum(sum[:0])
	return sum, nil
}
