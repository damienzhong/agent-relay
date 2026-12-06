// Package putback writes a plain task's changes back into its workspace and
// undoes them (design「放回（R5.10）」). It runs in the AgentRelay process,
// outside the agent's sandbox, and carries out the put_back records the task
// package decides: task.RequestPutBack (a put-back), task.RequestUndo (an
// undo) and task.ChoosePutBack (the owner's choice on a conflict card).
//
// A put-back compares, for each change put-back can write
// (plaincopy.PutBackable), the workspace file with the copy's base/ version:
// the same is safe, different is a conflict. It backs up the workspace
// versions to putbacks/<id>/before/, the base/ versions to
// putbacks/<id>/base/ and the copy's versions to putbacks/<id>/after/,
// registers the files, then writes the safe ones one at a time (a temporary
// file in the same directory renamed over the old one; a deletion removes
// the file), moving base/ forward and marking each written. Conflicts wait
// for the owner's one choice. An undo is the same from the put-back's
// backups. A record interrupted by a restart, or whose write failed, is
// rolled back: each file the workspace still has as the record wrote it
// returns to its backup, and base/ returns to its backup.
//
// Only the registered paths are written. Each is resolved below the
// workspace one component at a time without following symbolic links, and
// only regular files are read or written. Put-backs and undos of one
// workspace run one at a time, holding the workspace's lock from the
// comparison to the last write.
package putback

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"agentrelay/internal/plaincopy"
	"agentrelay/internal/task"
)

// Reasons a change is not put back (Held.Reason).
const (
	// ReasonNotRegular: in the copy it is a symbolic link, a special file,
	// or a directory that took the place of a file or the other way round.
	ReasonNotRegular = "not_regular"
	// ReasonProtected: it is under .git, .kiro/hooks, .kiro/settings,
	// .kiro/agents or .codex.
	ReasonProtected = "protected"
	// ReasonWorkspace: in the workspace the path goes through a symbolic
	// link or a file, or ends at something other than a regular file.
	ReasonWorkspace = "workspace"
)

// Config locates the directories PutBack works with, in the app data
// directory.
type Config struct {
	Copies   string // copies/: a task's copy is plaincopy.Path(Copies, number)
	PutBacks string // putbacks/: a record's backups are putbacks/<id>/
}

// Service carries out put-back records. It is safe for concurrent use.
type Service struct {
	store *task.Store
	cfg   Config
	locks locks
	// hook, set by tests, is called at the steps of a write: "planned"
	// (files compared and backed up), "placed" (the temporary file is in
	// the workspace), "renamed" (the workspace file changed) and "written"
	// (marked). It may panic to stop the process there.
	hook func(stage, path string)
}

// New returns a Service. Both directories must be absolute.
func New(store *task.Store, cfg Config) (*Service, error) {
	if !filepath.IsAbs(cfg.Copies) || !filepath.IsAbs(cfg.PutBacks) {
		return nil, errors.New("putback: Config.Copies and Config.PutBacks must be absolute paths")
	}
	return &Service{store: store, cfg: cfg}, nil
}

// Outcome is what a record did, for the cards.
type Outcome struct {
	ID     int64  // put_back.id
	TaskID int64  //
	Kind   string // task.RecordPutBack or task.RecordUndo
	State  string // put_back.state: waiting_choice, done, rolled_back or failed
	// TaskState is task.put_back_state after this call ended the record;
	// "" when the record did not end.
	TaskState string
	Written   []string   // paths written into the workspace (an undo: restored)
	Kept      []string   // left as they were in the workspace by ChoiceMine
	Conflicts []Conflict // waiting_choice: the conflict card's files
	// Held lists the changes not put back (an undo: not restored) and why.
	// It comes only from the call that compared the files.
	Held []Held
	// Unrestored lists, for a record rolled back or failed, the files
	// changed again after the record wrote them; they are left as they are.
	Unrestored []string
	// Cause is why a failed record failed; what it wrote was restored.
	Cause error
}

// Conflict is a file of the conflict card.
type Conflict struct {
	Path    string
	Change  string    // what the record writes: added, modified or deleted
	Exists  bool      // the workspace has the file now
	ModTime time.Time // when it was last changed on the computer; zero when it does not exist
}

// Held is a change not put back.
type Held struct {
	Path   string
	Reason string // ReasonNotRegular, ReasonProtected or ReasonWorkspace
}

// Run carries out the record id under its workspace's lock:
//
//   - a put-back or undo just decided: compare and back up the files,
//     register them and write the safe ones; the record is done, or waits
//     for a choice with Outcome.Conflicts for the conflict card;
//   - a record whose choice was just made: write the conflicts (ChoiceAI)
//     or leave them (ChoiceMine); the record is done.
//
// A record waiting for a choice or ended is reported as it is. When a write
// fails, what the record wrote is restored and it ends failed:
// Outcome.State is failed, Outcome.Cause says why and the error is nil. The
// error reports a record Run could not settle, such as a database error or
// a failed restore; Recover rolls it back at the next start.
func (s *Service) Run(ctx context.Context, id int64) (Outcome, error) {
	rec, _, err := s.store.LoadPutBack(ctx, id)
	if err != nil {
		return Outcome{}, err
	}
	defer s.locks.lock(rec.Workspace)()
	rec, files, err := s.store.LoadPutBack(ctx, id)
	if err != nil {
		return Outcome{}, err
	}
	switch {
	case rec.State != task.RecordWriting:
		return s.report(rec, files), nil
	case rec.BackupDir == "":
		return s.start(ctx, rec)
	case rec.Choice != "":
		return s.choose(ctx, rec, files)
	}
	return Outcome{}, fmt.Errorf("putback: record %d was interrupted; Recover rolls it back", id)
}

// Recover rolls back the records a restart interrupted (state writing):
// each file the workspace has as the record wrote it returns to its backup,
// base/ returns to its backup, and the record ends rolled_back; a put-back's
// task returns to offered. Records waiting for a choice stay. Call it once
// at startup, before Run.
func (s *Service) Recover(ctx context.Context) ([]Outcome, error) {
	ids, err := s.store.WritingPutBacks(ctx)
	if err != nil {
		return nil, err
	}
	var outs []Outcome
	var errs []error
	for _, id := range ids {
		out, err := s.recover(ctx, id)
		if err != nil {
			errs = append(errs, fmt.Errorf("putback: recover record %d: %w", id, err))
			continue
		}
		outs = append(outs, out)
	}
	return outs, errors.Join(errs...)
}

func (s *Service) recover(ctx context.Context, id int64) (Outcome, error) {
	rec, _, err := s.store.LoadPutBack(ctx, id)
	if err != nil {
		return Outcome{}, err
	}
	defer s.locks.lock(rec.Workspace)()
	rec, files, err := s.store.LoadPutBack(ctx, id)
	if err != nil {
		return Outcome{}, err
	}
	if rec.State != task.RecordWriting {
		return s.report(rec, files), nil
	}
	out := Outcome{ID: rec.ID, TaskID: rec.TaskID, Kind: rec.Kind, State: task.RecordRolledBack}
	if rec.BackupDir != "" {
		j, err := s.reopen(ctx, rec, false)
		if err != nil {
			return Outcome{}, err
		}
		out.Unrestored, err = j.rollback(ctx, files)
		j.close()
		if err != nil {
			return Outcome{}, err
		}
	}
	if out.TaskState, err = s.store.FinishPutBack(ctx, rec.ID, task.RecordRolledBack); err != nil {
		return Outcome{}, err
	}
	return out, nil
}

// Cleanup removes the backups in putbacks/ that no record needs any more
// (task.PutBackBackupsInUse): those of records that ended more than
// task.UndoWindow ago, unless an undo still reads them, and directories of
// no record. Names that are not a record ID are left alone. It returns the
// record IDs whose backups it removed.
func (s *Service) Cleanup(ctx context.Context) ([]int64, error) {
	keep, maxID, err := s.store.PutBackBackupsInUse(ctx)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.cfg.PutBacks)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var removed []int64
	var errs []error
	for _, e := range entries {
		id, err := strconv.ParseInt(e.Name(), 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != e.Name() || id > maxID || keep[id] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(s.cfg.PutBacks, e.Name())); err != nil {
			errs = append(errs, err)
			continue
		}
		removed = append(removed, id)
	}
	return removed, errors.Join(errs...)
}

// report describes a record from its files.
func (s *Service) report(rec task.PutBackRecord, files []task.PutBackFile) Outcome {
	out := Outcome{ID: rec.ID, TaskID: rec.TaskID, Kind: rec.Kind, State: rec.State}
	var conflicts []task.PutBackFile
	for _, f := range files {
		switch f.State {
		case task.FileWritten:
			out.Written = append(out.Written, f.Path)
		case task.FileKeptMine:
			out.Kept = append(out.Kept, f.Path)
		case task.FileConflict:
			conflicts = append(conflicts, f)
		}
	}
	if rec.State == task.RecordWaitingChoice {
		out.Conflicts = conflictInfo(rec.Workspace, conflicts)
	}
	return out
}

// conflictInfo looks up the conflicting files in the workspace for the
// card: whether each exists and when it was last changed.
func conflictInfo(workspace string, files []task.PutBackFile) []Conflict {
	ws, err := openRoot(workspace)
	if err == nil {
		defer ws.Close()
	}
	out := make([]Conflict, 0, len(files))
	for _, f := range files {
		c := Conflict{Path: f.Path, Change: f.Change}
		if parts, perr := split(f.Path); err == nil && perr == nil {
			if parent, st, exists, err := probe(ws, parts); err == nil && parent != nil {
				parent.Close()
				if exists {
					c.Exists, c.ModTime = true, time.Unix(st.Mtim.Unix())
				}
			}
		}
		out = append(out, c)
	}
	return out
}

// heldReason says why plaincopy.PutBackable refused e.
func heldReason(e plaincopy.Entry) string {
	plain := func(k plaincopy.Kind) bool { return k == plaincopy.Regular || k == plaincopy.None }
	if plain(e.Kind) && plain(e.BaseKind) {
		return ReasonProtected
	}
	return ReasonNotRegular
}
