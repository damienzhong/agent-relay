package putback

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"agentrelay/internal/plaincopy"
	"agentrelay/internal/task"
)

// planPutBack compares the copy's changes with the workspace and backs up
// the three versions of each file put-back can write.
func (j *job) planPutBack() ([]*row, []Held, error) {
	entries, err := plaincopy.Diff(j.copy)
	if err != nil {
		return nil, nil, err
	}
	files, err := openRoot(plaincopy.FilesDir(j.copy))
	if err != nil {
		return nil, nil, err
	}
	defer files.Close()
	base, err := openRoot(plaincopy.BaseDir(j.copy))
	if err != nil {
		return nil, nil, err
	}
	defer base.Close()
	var rows []*row
	var held []Held
	for _, e := range entries {
		if !plaincopy.PutBackable(e) {
			held = append(held, Held{Path: e.Path, Reason: heldReason(e)})
			continue
		}
		r, h, err := j.planEntry(files, base, e)
		switch {
		case err != nil:
			return nil, nil, err
		case h != nil:
			held = append(held, *h)
		case r != nil:
			rows = append(rows, r)
		}
	}
	return rows, held, nil
}

// planEntry backs up the base/, copy and workspace versions of one change
// and classifies it. The copy may have changed since Diff: what is staged
// counts, and a change undone meanwhile is dropped.
func (j *job) planEntry(files, base *os.File, e plaincopy.Entry) (*row, *Held, error) {
	parts, err := split(e.Path)
	if err != nil {
		return nil, nil, err
	}
	baseHash, err := stage(base, parts, j.base)
	if err != nil {
		return heldEntry(e.Path, ReasonNotRegular, err)
	}
	afterHash, err := stage(files, parts, j.after)
	if err != nil {
		return heldEntry(e.Path, ReasonNotRegular, err)
	}
	if afterHash == baseHash {
		return nil, nil, nil
	}
	before, sn, err := j.backupWorkspace(parts)
	if err != nil {
		return heldEntry(e.Path, ReasonWorkspace, err)
	}
	r := &row{parts: parts, snap: sn, PutBackFile: task.PutBackFile{Path: e.Path, Change: changeOf(baseHash, afterHash),
		BaseHash: baseHash, BeforeHash: before, AfterHash: afterHash, State: task.FileSafe}}
	// The workspace as in base/, or already as in the copy: nothing of the
	// owner's is overwritten.
	if before != baseHash && before != afterHash {
		r.State = task.FileConflict
	}
	j.sources(r)
	return r, nil, nil
}

// heldEntry turns a path put-back must not follow or a file that is not regular
// into a Held entry; other errors stay errors.
func heldEntry(path, reason string, err error) (*row, *Held, error) {
	if unsafe(err) {
		return nil, &Held{Path: path, Reason: reason}, nil
	}
	return nil, nil, err
}

// planUndo compares the files the put-back wrote with the workspace. A file
// the workspace still has as the put-back wrote it is safe; the undo writes
// back the put-back's backup of the workspace and of base/. A file the owner
// kept is safe too and only gets base/ back, so its change is pending again.
func (j *job) planUndo(ctx context.Context) ([]*row, []Held, error) {
	_, ofiles, err := j.s.store.LoadPutBack(ctx, j.rec.UndoOf)
	if err != nil {
		return nil, nil, err
	}
	base, err := openRoot(plaincopy.BaseDir(j.copy))
	if err != nil {
		return nil, nil, err
	}
	defer base.Close()
	var rows []*row
	var held []Held
	for _, o := range ofiles {
		if o.State != task.FileWritten && o.State != task.FileKeptMine {
			continue
		}
		parts, err := split(o.Path)
		if err != nil {
			return nil, nil, err
		}
		// base/ as it is now, for a rollback of the undo.
		if _, err := stage(base, parts, j.base); unsafe(err) {
			held = append(held, Held{Path: o.Path, Reason: ReasonNotRegular})
			continue
		} else if err != nil {
			return nil, nil, err
		}
		cur, sn, err := j.backupWorkspace(parts)
		if unsafe(err) {
			held = append(held, Held{Path: o.Path, Reason: ReasonWorkspace})
			continue
		} else if err != nil {
			return nil, nil, err
		}
		r := &row{parts: parts, snap: sn, PutBackFile: task.PutBackFile{Path: o.Path, Change: changeOf(o.AfterHash, o.BeforeHash),
			BaseHash: o.AfterHash, BeforeHash: cur, AfterHash: o.BeforeHash, State: task.FileSafe}}
		switch {
		case o.State == task.FileKeptMine:
			r.Change, r.BaseHash, r.AfterHash = o.Change, cur, cur
		case cur != r.BaseHash && cur != r.AfterHash:
			r.State = task.FileConflict
		}
		j.sources(r)
		rows = append(rows, r)
	}
	return rows, held, nil
}

func unsafe(err error) bool { return errors.Is(err, errUnsafe) || errors.Is(err, errNotRegular) }

func changeOf(from, to string) string {
	switch {
	case from == "":
		return string(plaincopy.Added)
	case to == "":
		return string(plaincopy.Deleted)
	}
	return string(plaincopy.Modified)
}

// row rebuilds a registered file for writing.
func (j *job) row(f task.PutBackFile) (*row, error) {
	parts, err := split(f.Path)
	if err != nil {
		return nil, err
	}
	r := &row{PutBackFile: f, parts: parts}
	j.sources(r)
	return r, nil
}

// sources sets where r's versions come from: for a put-back, the staged
// copy version for both the workspace and base/; for an undo, the
// put-back's backups of the workspace and of base/.
func (j *job) sources(r *row) {
	if j.rec.Kind == task.RecordPutBack {
		if r.AfterHash != "" {
			r.content = filepath.Join(j.backup, "after", r.Path)
		}
		r.baseSrc = r.content
		return
	}
	if r.AfterHash != "" {
		r.content = filepath.Join(j.origin, "before", r.Path)
	}
	if b := filepath.Join(j.origin, "base", r.Path); isRegular(b) {
		r.baseSrc = b
	}
}

func isRegular(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular()
}

// stage copies the regular file at parts in src into the backup tree dst
// and returns its hash, or "" when src has no file there.
func stage(src *os.File, parts []string, dst *os.File) (string, error) {
	n := len(parts)
	parent, err := descend(src, parts[:n-1], false, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer parent.Close()
	f, st, ok, err := openRegular(parent, parts[n-1])
	if err != nil || !ok {
		return "", err
	}
	defer f.Close()
	d, err := descend(dst, parts[:n-1], true, backupDirMode)
	if err != nil {
		return "", err
	}
	defer d.Close()
	return backupFile(f, &st, d, parts[n-1])
}

// backupWorkspace copies the workspace file at parts into before/ and
// returns its hash ("" when there is none) and what the workspace had. The
// directories on the way that the workspace has are made in before/ too, so
// a restore knows which directories a write made.
func (j *job) backupWorkspace(parts []string) (string, *snap, error) {
	n := len(parts)
	d, err := openDirAt(j.ws, ".")
	if err != nil {
		return "", nil, err
	}
	defer func() { d.Close() }()
	b, err := openDirAt(j.before, ".")
	if err != nil {
		return "", nil, err
	}
	defer func() { b.Close() }()
	for _, p := range parts[:n-1] {
		next, err := openDirAt(d, p)
		switch {
		case errors.Is(err, unix.ENOENT):
			return "", &snap{}, nil
		case errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR):
			return "", nil, pathErr("open", filepath.Join(d.Name(), p), errUnsafe)
		case err != nil:
			return "", nil, err
		}
		d.Close()
		d = next
		if err := unix.Mkdirat(fdOf(b), p, backupDirMode); err != nil && !errors.Is(err, unix.EEXIST) {
			return "", nil, pathErr("mkdirat", filepath.Join(b.Name(), p), err)
		}
		nb, err := openDirAt(b, p)
		if err != nil {
			return "", nil, err
		}
		b.Close()
		b = nb
	}
	f, st, ok, err := openRegular(d, parts[n-1])
	if err != nil {
		return "", nil, err
	}
	if !ok {
		return "", &snap{}, nil
	}
	defer f.Close()
	h, err := backupFile(f, &st, b, parts[n-1])
	if err != nil {
		return "", nil, err
	}
	return h, &snap{exists: true, st: st}, nil
}

// probe opens the parent of parts in the workspace (nil when a parent is
// missing) and lstats the entry. A parent that is a link or a file fails
// with errUnsafe, an entry other than a regular file with errNotRegular.
func probe(ws *os.File, parts []string) (parent *os.File, st unix.Stat_t, exists bool, err error) {
	if ws == nil {
		return nil, st, false, errUnsafe
	}
	parent, err = descend(ws, parts[:len(parts)-1], false, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, st, false, nil
	}
	if err != nil {
		return nil, st, false, err
	}
	st, exists, err = lstatAt(parent, parts[len(parts)-1])
	if err == nil && exists && !regular(&st) {
		err = pathErr("lstat", filepath.Join(parent.Name(), parts[len(parts)-1]), errNotRegular)
	}
	if err != nil {
		parent.Close()
		return nil, st, false, err
	}
	return parent, st, exists, nil
}

// write puts r's version into the workspace, gives base/ its version and
// marks r written. A file that changed since this process backed it up is
// not written: a safe one becomes a conflict (errBecameConflict), a chosen
// one is reported with errChanged to be backed up again.
func (j *job) write(ctx context.Context, r *row) error {
	name := r.parts[len(r.parts)-1]
	parent, st, exists, err := probe(j.ws, r.parts)
	if err != nil {
		return err
	}
	defer func() {
		if parent != nil {
			parent.Close()
		}
	}()
	if r.snap != nil && !r.snap.same(exists, &st) {
		h := ""
		if exists {
			if h, err = hashAt(parent, name); err != nil {
				return err
			}
		}
		if h != r.BeforeHash {
			if r.State != task.FileSafe {
				return errChanged
			}
			if err := j.s.store.UpdatePutBackFile(ctx, j.rec.ID, r.Path, task.FileSafe, task.FileConflict, &h); err != nil {
				return err
			}
			r.State, r.BeforeHash = task.FileConflict, h
			return errBecameConflict
		}
	}
	if r.BeforeHash != r.AfterHash {
		switch {
		case r.content != "":
			if parent == nil {
				if parent, err = descend(j.ws, r.parts[:len(r.parts)-1], true, workspaceDirMode); err != nil {
					return err
				}
			}
			var mode uint32 // a restore keeps the backup's mode
			if j.rec.Kind == task.RecordPutBack {
				// Put-back carries content, not permission changes.
				if !exists {
					if err := unix.Lstat(r.content, &st); err != nil {
						return pathErr("lstat", r.content, err)
					}
				}
				mode = uint32(st.Mode & 0o777)
			}
			if err := place(r.content, parent, name, j.tmp, mode, func() { j.hook("placed", r.Path) }); err != nil {
				return err
			}
		case exists:
			if err := unix.Unlinkat(fdOf(parent), name, 0); err != nil {
				return pathErr("unlinkat", filepath.Join(parent.Name(), name), err)
			}
			if j.originBefore != nil {
				prune(j.ws, j.originBefore, r.parts)
			}
		}
		j.hook("renamed", r.Path)
	}
	if err := plaincopy.RestoreBase(j.copy, r.Path, r.baseSrc); err != nil {
		return err
	}
	if err := j.s.store.UpdatePutBackFile(ctx, j.rec.ID, r.Path, r.State, task.FileWritten, nil); err != nil {
		return err
	}
	r.State = task.FileWritten
	j.hook("written", r.Path)
	return nil
}

// writeChosen writes a conflict the owner chose to overwrite (ChoiceAI),
// after backing up the workspace file again as it is now.
func (j *job) writeChosen(ctx context.Context, r *row) error {
	for attempt := 1; ; attempt++ {
		h, sn, err := j.backupWorkspace(r.parts)
		if err != nil {
			return err
		}
		if err := j.s.store.UpdatePutBackFile(ctx, j.rec.ID, r.Path, task.FileConflict, task.FileConflict, &h); err != nil {
			return err
		}
		r.BeforeHash, r.snap = h, sn
		if err := j.write(ctx, r); !errors.Is(err, errChanged) || attempt == 3 {
			return err
		}
	}
}

// keep leaves a conflict as it is in the workspace (ChoiceMine). For a
// put-back base/ gets the copy's version, so the change is no longer
// pending; for an undo base/ stays.
func (j *job) keep(ctx context.Context, r *row) error {
	if j.rec.Kind == task.RecordPutBack {
		if err := plaincopy.RestoreBase(j.copy, r.Path, r.baseSrc); err != nil {
			return err
		}
	}
	return j.s.store.UpdatePutBackFile(ctx, j.rec.ID, r.Path, task.FileConflict, task.FileKeptMine, nil)
}

// rollback undoes a writing record, deepest path first: each file the
// workspace has as the record wrote it returns to the record's backup
// (removed, with the directories the write made, when there was none),
// base/ returns to the record's backup, and written files are marked
// restored. Files changed again since the write are left and returned.
func (j *job) rollback(ctx context.Context, files []task.PutBackFile) ([]string, error) {
	var unrestored []string
	for i := len(files) - 1; i >= 0; i-- {
		f := files[i]
		parts, err := split(f.Path)
		if err != nil {
			return unrestored, err
		}
		if f.State != task.FileKeptMine && f.State != task.FileRestored {
			res, err := j.restore(parts, f)
			if err != nil {
				return unrestored, err
			}
			switch {
			case res == changedSince && f.State == task.FileWritten:
				unrestored = append(unrestored, f.Path)
			case res == restored || res == asBefore && f.State == task.FileWritten:
				if err := j.s.store.UpdatePutBackFile(ctx, j.rec.ID, f.Path, f.State, task.FileRestored, nil); err != nil {
					return unrestored, err
				}
			}
		}
		src := filepath.Join(j.backup, "base", f.Path)
		if !isRegular(src) {
			src = ""
		}
		if err := plaincopy.RestoreBase(j.copy, f.Path, src); err != nil {
			return unrestored, err
		}
	}
	return unrestored, nil
}

// restoreResult is what restore found and did.
type restoreResult int

const (
	asBefore     restoreResult = iota // the workspace already has the before version
	restored                          // it had the after version and now has the before version
	changedSince                      // it has neither; left as it is
)

// restore returns the workspace file at parts to f's before version when it
// is f's after version.
func (j *job) restore(parts []string, f task.PutBackFile) (restoreResult, error) {
	name := parts[len(parts)-1]
	parent, _, exists, err := probe(j.ws, parts)
	if unsafe(err) {
		return changedSince, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() {
		if parent != nil {
			parent.Close()
		}
	}()
	cur := ""
	if parent != nil {
		unix.Unlinkat(fdOf(parent), j.tmp, 0) // left by an interrupted write
		if exists {
			if cur, err = hashAt(parent, name); err != nil {
				return 0, err
			}
		}
	}
	switch {
	case cur == f.BeforeHash:
		if cur == "" && parent != nil {
			prune(j.ws, j.before, parts) // directories an interrupted write made
		}
		return asBefore, nil
	case cur != f.AfterHash:
		return changedSince, nil
	case f.BeforeHash == "":
		if err := unix.Unlinkat(fdOf(parent), name, 0); err != nil {
			return 0, pathErr("unlinkat", filepath.Join(parent.Name(), name), err)
		}
		prune(j.ws, j.before, parts)
		return restored, nil
	}
	if parent == nil {
		if parent, err = descend(j.ws, parts[:len(parts)-1], true, workspaceDirMode); err != nil {
			return 0, err
		}
	}
	if err := place(filepath.Join(j.backup, "before", f.Path), parent, name, j.tmp, 0, func() {}); err != nil {
		return 0, err
	}
	return restored, nil
}
