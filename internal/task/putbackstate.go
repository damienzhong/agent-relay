package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"agentrelay/internal/plaincopy"
)

// SetPutBackOffer is called when a round of a plain task ends, with the
// copy's changes (plaincopy.Diff): the task's put-back state becomes offered
// when put-back can write at least one of them (plaincopy.PutBackable) and
// none otherwise, so the newest card shows the put-back buttons only when
// there is something to put back. While a put-back or undo of the task is
// being written or waits for a choice the state is left alone, and
// FinishPutBack settles it. It returns the state after the call.
func (s *Store) SetPutBackOffer(ctx context.Context, taskID int64, changes []plaincopy.Entry) (string, error) {
	next := PutBackNone
	if slices.ContainsFunc(changes, plaincopy.PutBackable) {
		next = PutBackOffered
	}
	var state string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		t, err := loadTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if t.kind != KindPlain {
			return ErrGitWorkspace
		}
		res, err := tx.ExecContext(ctx, `UPDATE task SET put_back_state=? WHERE id=?
			AND NOT EXISTS (SELECT 1 FROM put_back WHERE task_id=? AND state IN ('writing', 'waiting_choice'))`, next, taskID, taskID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		state = t.putBackState
		if n == 1 {
			state = next
		}
		return err
	})
	return state, err
}

// ChoiceInput is the owner's one choice on a conflict card.
type ChoiceInput struct {
	DedupKey  string
	BindingID int64
	PutBackID int64
	Choice    string // ChoiceAI or ChoiceMine
	Source    string // "button" or "reply"
}

// ChoiceResult reports a choice. Applied is true only for the caller whose
// conditional update won; the record is then writing again with the choice
// set, for PutBack to carry out.
type ChoiceResult struct {
	Duplicate bool
	Applied   bool
	State     string // put_back.state after the call
}

// ChoosePutBack applies the first choice on a record waiting for one, with
// the conditional update state='waiting_choice' -> 'writing'; later
// choices, from the other button or a reply, change nothing. Choices on
// another chat's record are ErrNotFound; on a removed workspace,
// ErrWorkspaceRemoved, and the record keeps waiting.
func (s *Store) ChoosePutBack(ctx context.Context, in ChoiceInput) (ChoiceResult, error) {
	if in.Choice != ChoiceAI && in.Choice != ChoiceMine {
		return ChoiceResult{}, errors.New("task: invalid put back choice")
	}
	if in.Source != "button" && in.Source != "reply" {
		return ChoiceResult{}, errors.New("task: invalid put back source")
	}
	var out ChoiceResult
	var outcome error
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		ev, dup, err := claimEvent(ctx, tx, in.DedupKey, "put_back", now)
		if err != nil {
			return err
		}
		if dup {
			out.Duplicate = true
			err := tx.QueryRowContext(ctx, `SELECT state FROM put_back WHERE id=?`, in.PutBackID).Scan(&out.State)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		var taskID, binding, roundID int64
		var removed bool
		var kind string
		err = tx.QueryRowContext(ctx, `SELECT p.task_id, t.binding_id, w.removed_at IS NOT NULL, p.state, p.kind, COALESCE(p.round_id, 0)
			FROM put_back p JOIN task t ON t.id = p.task_id JOIN workspace w ON w.id = t.workspace_id WHERE p.id=?`, in.PutBackID).
			Scan(&taskID, &binding, &removed, &out.State, &kind, &roundID)
		result := ResultStale
		switch {
		case errors.Is(err, sql.ErrNoRows) || err == nil && binding != in.BindingID:
			out.State, taskID, result, outcome = "", 0, ResultRejected, ErrNotFound
		case err != nil:
			return err
		case removed:
			result, outcome = ResultRejected, ErrWorkspaceRemoved
		default:
			res, err := tx.ExecContext(ctx, `UPDATE put_back SET state='writing', choice=? WHERE id=? AND state='waiting_choice' AND choice IS NULL`,
				in.Choice, in.PutBackID)
			if err := affectedOne(res, err); errors.Is(err, ErrConflict) {
				break
			} else if err != nil {
				return err
			}
			out.Applied, out.State, result = true, RecordWriting, ResultDecided
			c, err := countFiles(ctx, tx, in.PutBackID)
			if err != nil {
				return err
			}
			if err := touch(ctx, tx, taskID, now); err != nil {
				return err
			}
			if err := auditTask(ctx, tx, now, taskID, AuditEvent{Type: AuditPutBackChoice, RoundID: roundID,
				Target: c.target(kind), Decision: in.Choice, DecisionSource: in.Source}); err != nil {
				return err
			}
		}
		return finishEvent(ctx, tx, ev.id, result, taskID, 0, 0)
	})
	if err != nil {
		return ChoiceResult{}, err
	}
	return out, outcome
}

// FinishPutBack ends a writing record as done, rolled_back or failed, sets
// its end time (and, for a done put-back, the undo deadline), writes the
// audit event and settles the task's put-back state:
//
//   - a done put-back: done, or partly_done when the owner kept some files;
//   - a put-back rolled back or failed: offered, so it can be put back again;
//   - a done undo that restored files: offered, the changes are pending again;
//   - otherwise unchanged.
//
// When a round newer than the record ended meanwhile, SetPutBackOffer left
// the state alone, so it becomes offered. It returns the task's state.
func (s *Store) FinishPutBack(ctx context.Context, id int64, state string) (string, error) {
	if state != RecordDone && state != RecordRolledBack && state != RecordFailed {
		return "", fmt.Errorf("task: a put back cannot end as %q", state)
	}
	var taskState string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var taskID, roundID int64
		var kind, cur string
		err := tx.QueryRowContext(ctx, `SELECT task_id, COALESCE(round_id, 0), kind, state FROM put_back WHERE id=?`, id).
			Scan(&taskID, &roundID, &kind, &cur)
		if err != nil {
			return notFound(err)
		}
		if cur != RecordWriting {
			return ErrConflict
		}
		c, err := countFiles(ctx, tx, id)
		if err != nil {
			return err
		}
		var deadline sql.NullInt64
		if kind == RecordPutBack && state == RecordDone {
			deadline = sql.NullInt64{Int64: now + UndoWindow.Milliseconds(), Valid: true}
		}
		res, err := tx.ExecContext(ctx, `UPDATE put_back SET state=?, done_at=?, undo_deadline=? WHERE id=? AND state='writing'`,
			state, now, deadline, id)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		var newer bool
		if err := tx.QueryRowContext(ctx, `SELECT t.put_back_state, EXISTS (SELECT 1 FROM round r WHERE r.task_id = t.id AND r.id > ?
			AND r.state IN ('done', 'not_done', 'needs_owner')) FROM task t WHERE t.id=?`, roundID, taskID).Scan(&taskState, &newer); err != nil {
			return err
		}
		ev := AuditEvent{RoundID: roundID, Target: c.target(kind), Decision: state}
		switch {
		case state != RecordDone:
			ev.Type = AuditPutBackRolledBack
			if kind == RecordPutBack {
				taskState = PutBackOffered
			}
		case kind == RecordUndo:
			ev.Type = AuditUndoDone
			if c.written > 0 {
				taskState = PutBackOffered
			}
		default:
			ev.Type, taskState = AuditPutBackDone, PutBackDone
			if c.kept > 0 {
				taskState = PutBackPartlyDone
			}
			ev.Decision = taskState
		}
		if newer {
			taskState = PutBackOffered
		}
		if _, err := tx.ExecContext(ctx, `UPDATE task SET put_back_state=?, last_activity_at=? WHERE id=?`, taskState, now, taskID); err != nil {
			return err
		}
		return auditTask(ctx, tx, now, taskID, ev)
	})
	return taskState, err
}

// PutBackBackupsInUse returns the IDs of the records whose backups
// (putbacks/<id>/) must stay: records being written or waiting for a
// choice, records that ended less than UndoWindow ago (exactly UndoWindow
// counts as less), and put-backs that an undo being written or waiting for
// a choice reads from. maxID is the highest record ID at the time; backups
// with a higher ID belong to records decided after the call.
func (s *Store) PutBackBackupsInUse(ctx context.Context) (keep map[int64]bool, maxID int64, err error) {
	keep = map[int64]bool{}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		cutoff := s.now().Add(-UndoWindow).UnixMilli()
		ids, err := queryIDs(ctx, tx, `SELECT id FROM put_back WHERE state IN ('writing', 'waiting_choice') OR COALESCE(done_at, decided_at) >= ?
			UNION SELECT undo_of FROM put_back WHERE kind='undo' AND state IN ('writing', 'waiting_choice')`, cutoff)
		if err != nil {
			return err
		}
		for _, id := range ids {
			keep[id] = true
		}
		return tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM put_back`).Scan(&maxID)
	})
	return keep, maxID, err
}

type fileCounts struct {
	files, conflicts, kept, written int
}

// countFiles counts the files of a record. A conflict is a file waiting
// for the choice or kept, or one whose workspace version at the backup
// matched neither the expected nor the written version (written after the
// owner chose).
func countFiles(ctx context.Context, tx *sql.Tx, id int64) (fileCounts, error) {
	var c fileCounts
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*),
		COUNT(CASE WHEN state IN ('conflict', 'kept_mine') OR (before_hash IS NOT base_hash AND before_hash IS NOT after_hash) THEN 1 END),
		COUNT(CASE WHEN state='kept_mine' THEN 1 END), COUNT(CASE WHEN state='written' THEN 1 END)
		FROM put_back_file WHERE put_back_id=?`, id).Scan(&c.files, &c.conflicts, &c.kept, &c.written)
	return c, err
}

// target is the audit target of a put-back event: the record kind and the
// counts, never file names.
func (c fileCounts) target(kind string) string {
	return fmt.Sprintf("%s files=%d conflicts=%d", kind, c.files, c.conflicts)
}
