package task

import (
	"context"
	"database/sql"
	"errors"
)

// UndoInput is the owner's "撤回" on a task: a reply to its task card,
// completion reminder or continuation page, or "#n 撤回".
type UndoInput struct {
	DedupKey  string
	BindingID int64
	TaskID    int64
	Source    string // "button" or "reply"
	// RoundID is the round of the quoted card; 0 for "#n 撤回".
	RoundID int64
}

// UndoResult reports an undo request. Applied is true when an undo record
// was inserted; PutBackID is then that record (state writing) for PutBack to
// carry out, and UndoOf the put-back it undoes.
type UndoResult struct {
	Duplicate bool
	Applied   bool
	PutBackID int64
	UndoOf    int64
}

// RequestUndo decides an undo of the task's latest done put-back and
// inserts the undo record in the same transaction; the partial unique index
// on live put_back rows keeps it the only live record of the task. It is
// refused with the reason the owner is told: ErrNotFound (another chat's
// task), ErrWorkspaceRemoved, ErrGitWorkspace, ErrChoicePending or
// ErrPutBackBusy (another record is live), ErrNothingToUndo,
// ErrAlreadyUndone, ErrUndoSuperseded (the quoted card is older than the
// latest put-back) and ErrUndoExpired (more than UndoWindow after it). A put-
// back that was rolled back or failed changed nothing and does not count as
// a later put-back. Rounds in progress do not block an undo: it writes the
// workspace from backups, not from the copy.
func (s *Store) RequestUndo(ctx context.Context, in UndoInput) (UndoResult, error) {
	if in.Source != "button" && in.Source != "reply" {
		return UndoResult{}, errors.New("task: invalid undo source")
	}
	var out UndoResult
	var outcome error
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		ev, dup, err := claimEvent(ctx, tx, in.DedupKey, "put_back", now)
		if err != nil {
			return err
		}
		if dup {
			out.Duplicate = true
			return nil
		}
		outcome, err = undoTx(ctx, tx, in, now, &out)
		if err != nil {
			return err
		}
		result, taskID := ResultApplied, in.TaskID
		if outcome != nil {
			result = ResultRejected
		}
		if errors.Is(outcome, ErrNotFound) {
			taskID = 0
		}
		return finishEvent(ctx, tx, ev.id, result, taskID, 0, 0)
	})
	if err != nil {
		return UndoResult{}, err
	}
	return out, outcome
}

func undoTx(ctx context.Context, tx *sql.Tx, in UndoInput, now int64, out *UndoResult) (outcome, err error) {
	t, err := loadTask(ctx, tx, in.TaskID)
	if errors.Is(err, ErrNotFound) || err == nil && t.bindingID != in.BindingID {
		return ErrNotFound, nil
	}
	if err != nil {
		return nil, err
	}
	switch {
	case t.workspaceRemoved:
		return ErrWorkspaceRemoved, nil
	case t.kind == KindGit:
		return ErrGitWorkspace, nil
	}
	var live string
	err = tx.QueryRowContext(ctx, `SELECT state FROM put_back WHERE task_id=? AND state IN ('writing', 'waiting_choice')`, t.id).Scan(&live)
	switch {
	case err == nil && live == RecordWaitingChoice:
		return ErrChoicePending, nil
	case err == nil:
		return ErrPutBackBusy, nil
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	var target, targetRound int64
	var deadline sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT id, COALESCE(round_id, 0), undo_deadline FROM put_back
		WHERE task_id=? AND kind='put_back' AND state='done' ORDER BY id DESC LIMIT 1`, t.id).Scan(&target, &targetRound, &deadline)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNothingToUndo, nil
	}
	if err != nil {
		return nil, err
	}
	var undone bool
	var latest int64
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM put_back WHERE undo_of=? AND state='done'),
		(SELECT COALESCE(MAX(id), 0) FROM round WHERE task_id=?)`, target, t.id).Scan(&undone, &latest); err != nil {
		return nil, err
	}
	switch {
	case undone:
		return ErrAlreadyUndone, nil
	case in.RoundID != 0 && in.RoundID < targetRound:
		return ErrUndoSuperseded, nil
	case !deadline.Valid || now > deadline.Int64:
		return ErrUndoExpired, nil
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO put_back (task_id, round_id, kind, undo_of, source, state, decided_at)
		VALUES (?, NULLIF(?, 0), 'undo', ?, ?, 'writing', ?)`, t.id, latest, target, in.Source, now)
	if err != nil {
		return nil, err
	}
	out.Applied, out.UndoOf = true, target
	if out.PutBackID, err = res.LastInsertId(); err != nil {
		return nil, err
	}
	return nil, touch(ctx, tx, t.id, now)
}
