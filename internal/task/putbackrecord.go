package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// UndoWindow is how long a done put-back can be undone. The backups of a
// put-back record (putbacks/<id>/) are kept as long after it ends.
const UndoWindow = 7 * 24 * time.Hour

// Put-back record kinds (put_back.kind).
const (
	RecordPutBack = "put_back"
	RecordUndo    = "undo"
)

// Put-back record states (put_back.state).
const (
	RecordWriting       = "writing"
	RecordWaitingChoice = "waiting_choice"
	RecordDone          = "done"
	RecordRolledBack    = "rolled_back" // a restart interrupted it; what it wrote was restored
	RecordFailed        = "failed"      // a write failed; what it wrote was restored
)

// File states (put_back_file.state).
const (
	FileSafe     = "safe"      // the workspace file is as expected; written without asking
	FileConflict = "conflict"  // changed on the computer; waits for the owner's choice
	FileWritten  = "written"   // the record wrote it (an undo: restored it)
	FileKeptMine = "kept_mine" // the owner kept the workspace version
	FileRestored = "restored"  // written, then put back as it was by a rollback
)

// Conflict choices (put_back.choice).
const (
	ChoiceAI   = "ai"   // 都用 AI 改的; for an undo 都恢复
	ChoiceMine = "mine" // 都保留我的; for an undo 都保留现在的
)

var (
	// ErrPutBackBusy: a put-back or undo of the task is being written.
	ErrPutBackBusy = errors.New("task: put back or undo in progress")
	// ErrNothingToUndo: the task has no done put-back.
	ErrNothingToUndo = errors.New("task: no put back to undo")
	// ErrAlreadyUndone: the task's latest put-back was undone already.
	ErrAlreadyUndone = errors.New("task: put back already undone")
	// ErrUndoSuperseded: the quoted card is older than the latest
	// put-back, which came after the one the owner means.
	ErrUndoSuperseded = errors.New("task: a later put back came after this one")
	// ErrUndoExpired: the latest put-back ended more than UndoWindow ago.
	ErrUndoExpired = errors.New("task: put back too old to undo")
)

// PutBackRecord is a put_back row with what PutBack needs of its task.
type PutBackRecord struct {
	ID               int64
	TaskID           int64
	TaskNumber       int64
	RoundID          int64  // the task's latest round when the record was decided
	Kind             string // RecordPutBack or RecordUndo
	UndoOf           int64  // the put-back an undo undoes; 0 for a put-back
	Source           string // "button" or "reply"
	State            string
	Choice           string // "" until the owner chooses
	BackupDir        string // "" until the files are registered
	Workspace        string // real path of the task's workspace
	WorkspaceKind    string
	WorkspaceRemoved bool
	DecidedAt        time.Time
	DoneAt           time.Time // zero while the record is live
	UndoDeadline     time.Time // zero unless a done put-back
}

// PutBackFile is a put_back_file row. Hashes are hex SHA-256 of the file's
// content; "" means there is no file. For a put-back, BaseHash is the
// version in base/, BeforeHash the workspace before the write and AfterHash
// what is written. For an undo, BaseHash is what the put-back left in the
// workspace (the expected state), BeforeHash the workspace before the undo
// and AfterHash what the undo writes back.
type PutBackFile struct {
	Path       string // slash-separated, relative to the workspace
	Change     string // plaincopy.Added, Modified or Deleted, as seen in the workspace
	BaseHash   string
	BeforeHash string
	AfterHash  string
	State      string
}

// LoadPutBack returns the record id and its files in path order.
func (s *Store) LoadPutBack(ctx context.Context, id int64) (PutBackRecord, []PutBackFile, error) {
	r := PutBackRecord{ID: id}
	var roundID, undoOf, doneAt, deadline sql.NullInt64
	var choice sql.NullString
	var decided int64
	err := s.db.QueryRowContext(ctx, `SELECT p.task_id, t.number, p.round_id, p.kind, p.undo_of, p.source, p.state, p.choice,
		p.backup_dir, p.decided_at, p.done_at, p.undo_deadline, w.real_path, w.kind, w.removed_at IS NOT NULL
		FROM put_back p JOIN task t ON t.id = p.task_id JOIN workspace w ON w.id = t.workspace_id WHERE p.id=?`, id).
		Scan(&r.TaskID, &r.TaskNumber, &roundID, &r.Kind, &undoOf, &r.Source, &r.State, &choice,
			&r.BackupDir, &decided, &doneAt, &deadline, &r.Workspace, &r.WorkspaceKind, &r.WorkspaceRemoved)
	if err != nil {
		return PutBackRecord{}, nil, notFound(err)
	}
	r.RoundID, r.UndoOf, r.Choice = roundID.Int64, undoOf.Int64, choice.String
	r.DecidedAt = time.UnixMilli(decided)
	if doneAt.Valid {
		r.DoneAt = time.UnixMilli(doneAt.Int64)
	}
	if deadline.Valid {
		r.UndoDeadline = time.UnixMilli(deadline.Int64)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT path, change, COALESCE(base_hash, ''), COALESCE(before_hash, ''),
		COALESCE(after_hash, ''), state FROM put_back_file WHERE put_back_id=? ORDER BY path`, id)
	if err != nil {
		return PutBackRecord{}, nil, err
	}
	defer rows.Close()
	var files []PutBackFile
	for rows.Next() {
		var f PutBackFile
		if err := rows.Scan(&f.Path, &f.Change, &f.BaseHash, &f.BeforeHash, &f.AfterHash, &f.State); err != nil {
			return PutBackRecord{}, nil, err
		}
		files = append(files, f)
	}
	return r, files, rows.Err()
}

// WritingPutBacks lists the records in state writing, oldest first. Called
// at startup before anything else runs, they are the put-backs and undos a
// restart interrupted.
func (s *Store) WritingPutBacks(ctx context.Context) ([]int64, error) {
	var ids []int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		ids, err = queryIDs(ctx, tx, `SELECT id FROM put_back WHERE state='writing' ORDER BY id`)
		return err
	})
	return ids, err
}

// RegisterPutBackFiles records the files a writing record will write, each
// safe or conflict, with the directory holding their backups. It succeeds
// once per record: nothing is written into the workspace before it.
func (s *Store) RegisterPutBackFiles(ctx context.Context, id int64, backupDir string, files []PutBackFile) error {
	if backupDir == "" {
		return errors.New("task: empty put back backup directory")
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE put_back SET backup_dir=? WHERE id=? AND state='writing' AND backup_dir=''`, backupDir, id)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		for _, f := range files {
			if f.State != FileSafe && f.State != FileConflict {
				return fmt.Errorf("task: a put back file cannot start as %s", f.State)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO put_back_file (put_back_id, path, change, base_hash, before_hash, after_hash, state)
				VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), ?)`,
				id, f.Path, f.Change, f.BaseHash, f.BeforeHash, f.AfterHash, f.State); err != nil {
				return err
			}
		}
		return nil
	})
}

// UpdatePutBackFile moves one file of a writing record from state from to
// state to. When before is not nil it also replaces the before hash ("" =
// no file), after a new backup of the workspace file.
func (s *Store) UpdatePutBackFile(ctx context.Context, id int64, path, from, to string, before *string) error {
	setBefore, hash := before != nil, ""
	if before != nil {
		hash = *before
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE put_back_file SET state=?,
			before_hash=CASE WHEN ? THEN NULLIF(?, '') ELSE before_hash END
			WHERE put_back_id=? AND path=? AND state=? AND EXISTS (SELECT 1 FROM put_back WHERE id=? AND state='writing')`,
			to, setBefore, hash, id, path, from, id)
		return affectedOne(res, err)
	})
}

// WaitPutBackChoice moves a writing record that has conflicts and no
// choice yet to waiting_choice; the caller sends the conflict card.
func (s *Store) WaitPutBackChoice(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE put_back SET state='waiting_choice' WHERE id=? AND state='writing' AND choice IS NULL
			AND EXISTS (SELECT 1 FROM put_back_file WHERE put_back_id=? AND state='conflict')`, id, id)
		return affectedOne(res, err)
	})
}
