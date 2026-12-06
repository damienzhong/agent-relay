package putback

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"

	"agentrelay/internal/plaincopy"
	"agentrelay/internal/task"
)

var (
	// errBecameConflict: a safe file changed on the computer after it was
	// backed up; it is now a conflict.
	errBecameConflict = errors.New("putback: the workspace file changed after it was compared")
	// errChanged: a chosen file keeps changing while it is backed up.
	errChanged = errors.New("putback: the workspace file keeps changing")
)

// job is one record being carried out, with its directories open.
type job struct {
	s      *Service
	rec    task.PutBackRecord
	copy   string // copies/<number>
	backup string // putbacks/<id>
	tmp    string // name of the record's temporary file in workspace directories
	ws     *os.File
	before *os.File // backup trees of the record
	base   *os.File
	after  *os.File // put-back only
	// An undo reads the put-back's backups: origin is its putbacks/<id>,
	// originBefore that tree's before/.
	origin       string
	originBefore *os.File
}

// row is a file of the record being carried out.
type row struct {
	task.PutBackFile
	parts []string
	snap  *snap // the workspace when this process backed it up; nil when not known
	// content is the absolute path of the version written into the
	// workspace, "" to remove the file; baseSrc is the version base/ gets,
	// "" to remove it from base/.
	content, baseSrc string
}

// snap is what the workspace had at a path when it was backed up.
type snap struct {
	exists bool
	st     unix.Stat_t
}

func (s *snap) same(exists bool, st *unix.Stat_t) bool {
	return s.exists == exists && (!exists || sameStat(&s.st, st))
}

func (s *Service) newJob(rec task.PutBackRecord) *job {
	return &job{
		s:      s,
		rec:    rec,
		copy:   plaincopy.Path(s.cfg.Copies, int(rec.TaskNumber)),
		backup: filepath.Join(s.cfg.PutBacks, strconv.FormatInt(rec.ID, 10)),
		tmp:    fmt.Sprintf(".agentrelay-putback-%d.tmp", rec.ID),
	}
}

func (j *job) close() {
	for _, f := range []*os.File{j.ws, j.before, j.base, j.after, j.originBefore} {
		if f != nil {
			f.Close()
		}
	}
}

func (j *job) hook(stage, path string) {
	if j.s.hook != nil {
		j.s.hook(stage, path)
	}
}

// create opens the workspace and makes the record's backup trees.
func (s *Service) create(ctx context.Context, rec task.PutBackRecord) (j *job, err error) {
	j = s.newJob(rec)
	defer func() {
		if err != nil {
			j.close()
		}
	}()
	if j.ws, err = openRoot(rec.Workspace); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.cfg.PutBacks, backupDirMode); err != nil {
		return nil, err
	}
	if err := os.Mkdir(j.backup, backupDirMode); err != nil {
		return nil, err
	}
	bk, err := openRoot(j.backup)
	if err != nil {
		return nil, err
	}
	defer bk.Close()
	trees := []**os.File{&j.before, &j.base}
	names := []string{"before", "base"}
	if rec.Kind == task.RecordPutBack {
		trees, names = append(trees, &j.after), append(names, "after")
	}
	for i, name := range names {
		if err := unix.Mkdirat(fdOf(bk), name, backupDirMode); err != nil {
			return nil, pathErr("mkdirat", filepath.Join(j.backup, name), err)
		}
		if *trees[i], err = openDirAt(bk, name); err != nil {
			return nil, err
		}
	}
	return j, s.openOrigin(ctx, j)
}

// reopen opens a registered record's workspace and backups, and with
// origin the backups an undo writes from (a rollback does not need them). A
// workspace folder that no longer exists leaves j.ws nil.
func (s *Service) reopen(ctx context.Context, rec task.PutBackRecord, origin bool) (j *job, err error) {
	j = s.newJob(rec)
	j.backup = rec.BackupDir
	defer func() {
		if err != nil {
			j.close()
		}
	}()
	if j.ws, err = openRoot(rec.Workspace); errors.Is(err, fs.ErrNotExist) {
		j.ws, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	if j.before, err = openRoot(filepath.Join(j.backup, "before")); err != nil || !origin {
		return j, err
	}
	return j, s.openOrigin(ctx, j)
}

// openOrigin opens, for an undo, the backups of the put-back it undoes.
func (s *Service) openOrigin(ctx context.Context, j *job) error {
	if j.rec.Kind != task.RecordUndo {
		return nil
	}
	o, _, err := s.store.LoadPutBack(ctx, j.rec.UndoOf)
	if err != nil {
		return err
	}
	if o.BackupDir == "" {
		return fmt.Errorf("putback: put back %d has no backups", o.ID)
	}
	j.origin = o.BackupDir
	j.originBefore, err = openRoot(filepath.Join(o.BackupDir, "before"))
	return err
}

// start compares, backs up and registers the files of a record just
// decided, then writes the safe ones.
func (s *Service) start(ctx context.Context, rec task.PutBackRecord) (Outcome, error) {
	out := Outcome{ID: rec.ID, TaskID: rec.TaskID, Kind: rec.Kind}
	switch {
	case rec.WorkspaceRemoved:
		return s.fail(ctx, nil, rec, out, task.ErrWorkspaceRemoved)
	case rec.WorkspaceKind != task.KindPlain:
		return s.fail(ctx, nil, rec, out, task.ErrGitWorkspace)
	}
	j, err := s.create(ctx, rec)
	if err != nil {
		return s.fail(ctx, nil, rec, out, err)
	}
	defer j.close()
	var rows []*row
	if rec.Kind == task.RecordPutBack {
		rows, out.Held, err = j.planPutBack()
	} else {
		rows, out.Held, err = j.planUndo(ctx)
	}
	if err == nil {
		files := make([]task.PutBackFile, len(rows))
		for i, r := range rows {
			files[i] = r.PutBackFile
		}
		err = s.store.RegisterPutBackFiles(ctx, rec.ID, j.backup, files)
	}
	if err != nil {
		// Nothing was written into the workspace yet.
		return s.fail(ctx, nil, rec, out, err)
	}
	j.hook("planned", "")
	conflicts := false
	for _, r := range rows {
		if r.State == task.FileConflict {
			conflicts = true
			continue
		}
		switch err := j.write(ctx, r); {
		case errors.Is(err, errBecameConflict):
			conflicts = true
		case err != nil:
			return s.fail(ctx, j, rec, out, err)
		}
	}
	if !conflicts {
		return s.finish(ctx, rec, out.Held)
	}
	if err := s.store.WaitPutBackChoice(ctx, rec.ID); err != nil {
		return out, err
	}
	rec, files, err := s.store.LoadPutBack(ctx, rec.ID)
	if err != nil {
		return out, err
	}
	report := s.report(rec, files)
	report.Held = out.Held
	return report, nil
}

// choose carries out the owner's choice on the conflicts.
func (s *Service) choose(ctx context.Context, rec task.PutBackRecord, files []task.PutBackFile) (Outcome, error) {
	out := Outcome{ID: rec.ID, TaskID: rec.TaskID, Kind: rec.Kind}
	j, err := s.reopen(ctx, rec, true)
	if err != nil {
		return out, err
	}
	defer j.close()
	if j.ws == nil {
		return s.fail(ctx, j, rec, out, pathErr("open", rec.Workspace, fs.ErrNotExist))
	}
	for _, f := range files {
		if f.State != task.FileConflict {
			continue
		}
		r, err := j.row(f)
		if err == nil && rec.Choice == task.ChoiceAI {
			err = j.writeChosen(ctx, r)
		} else if err == nil {
			err = j.keep(ctx, r)
		}
		if err != nil {
			return s.fail(ctx, j, rec, out, err)
		}
	}
	return s.finish(ctx, rec, nil)
}

// finish ends the record done and reports it.
func (s *Service) finish(ctx context.Context, rec task.PutBackRecord, held []Held) (Outcome, error) {
	taskState, err := s.store.FinishPutBack(ctx, rec.ID, task.RecordDone)
	if err != nil {
		return Outcome{}, err
	}
	rec, files, err := s.store.LoadPutBack(ctx, rec.ID)
	if err != nil {
		return Outcome{}, err
	}
	out := s.report(rec, files)
	out.TaskState, out.Held = taskState, held
	return out, nil
}

// fail restores what the record wrote (when j is not nil) and ends it
// failed. When the restore fails the record stays writing for Recover.
func (s *Service) fail(ctx context.Context, j *job, rec task.PutBackRecord, out Outcome, cause error) (Outcome, error) {
	if j != nil {
		_, files, err := s.store.LoadPutBack(ctx, rec.ID)
		if err == nil {
			out.Unrestored, err = j.rollback(ctx, files)
		}
		if err != nil {
			return out, errors.Join(cause, err)
		}
	}
	taskState, err := s.store.FinishPutBack(ctx, rec.ID, task.RecordFailed)
	if err != nil {
		return out, errors.Join(cause, err)
	}
	out.State, out.TaskState, out.Cause = task.RecordFailed, taskState, cause
	return out, nil
}
