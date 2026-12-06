package task

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
)

// Put back states (task.put_back_state, plain workspaces only).
const (
	PutBackNone       = "none"
	PutBackOffered    = "offered"
	PutBackRequested  = "requested"
	PutBackNotNow     = "not_now"
	PutBackDone       = "done"
	PutBackPartlyDone = "partly_done"
)

var (
	// ErrGitWorkspace: git workspaces merge on the computer; reply with the
	// merge command instead.
	ErrGitWorkspace = errors.New("task: git workspace has no put back")
	// ErrNotLatestRound: the button is on an older card ("到最新的卡片上放回").
	ErrNotLatestRound = errors.New("task: not the latest round's card")
	// ErrChoicePending: a conflict card still waits for a choice ("先在冲突卡片上选一下").
	ErrChoicePending = errors.New("task: conflict choice pending")
)

// PutBackInput is the owner's put back or "not now" decision on a task.
type PutBackInput struct {
	DedupKey  string
	BindingID int64
	TaskID    int64
	Source    string // "button" or "reply"
	// RoundID is the round of the card whose button was pressed; 0 for a
	// reply ("放回" on a quoted card, "#n 放回").
	RoundID int64
}

// PutBackResult reports a put back decision. Applied is true only for the
// one caller whose conditional update won; PutBackID is then the new
// put_back row in state writing for PutBack to carry out.
type PutBackResult struct {
	Duplicate bool
	Applied   bool
	PutBackID int64
	State     string // task.put_back_state after the call
}

// RequestPutBack decides a put back with the conditional update
// task.put_back_state IN ('offered','not_now') -> 'requested' and inserts
// the put_back row in the same transaction; the partial unique index
// put_back(task_id) WHERE state IN ('writing','waiting_choice') keeps one
// live put back per task. It is refused for removed workspaces, git
// workspaces, older cards, tasks with active or queued rounds, pending
// conflict choices and undos being written (ErrPutBackBusy).
func (s *Store) RequestPutBack(ctx context.Context, in PutBackInput) (PutBackResult, error) {
	if in.Source != "button" && in.Source != "reply" {
		return PutBackResult{}, errors.New("task: invalid put back source")
	}
	return s.putBackDecision(ctx, in, func(tx *sql.Tx, t taskRow, latest, now int64, out *PutBackResult) error {
		var busy, choice, writing bool
		if err := tx.QueryRowContext(ctx, `SELECT
			EXISTS (SELECT 1 FROM round WHERE task_id=? AND state IN ('queued', 'accepted', 'running', 'waiting_approval')),
			EXISTS (SELECT 1 FROM put_back WHERE task_id=? AND state='waiting_choice'),
			EXISTS (SELECT 1 FROM put_back WHERE task_id=? AND state='writing')`, t.id, t.id, t.id).Scan(&busy, &choice, &writing); err != nil {
			return err
		}
		if busy {
			return ErrRoundInProgress
		}
		if choice {
			return ErrChoicePending
		}
		// A put back being written leaves the task requested, which the
		// update below does not match; an undo being written leaves it as
		// it was.
		if writing && t.putBackState != PutBackRequested {
			return ErrPutBackBusy
		}
		res, err := tx.ExecContext(ctx, `UPDATE task SET put_back_state='requested', last_activity_at=?
			WHERE id=? AND put_back_state IN ('offered', 'not_now')`, now, t.id)
		if err := affectedOne(res, err); err != nil {
			if errors.Is(err, ErrConflict) {
				return nil // already requested, or nothing to put back
			}
			return err
		}
		res, err = tx.ExecContext(ctx, `INSERT INTO put_back (task_id, round_id, kind, source, state, decided_at)
			VALUES (?, NULLIF(?, 0), 'put_back', ?, 'writing', ?)`, t.id, latest, in.Source, now)
		if err != nil {
			return err
		}
		out.Applied = true
		out.PutBackID, _ = res.LastInsertId()
		return auditTask(ctx, tx, now, t.id, AuditEvent{Type: AuditPutBackRequested, RoundID: latest, DecisionSource: in.Source})
	})
}

// NotNow is "先不放": offered -> not_now. A later put back still works.
func (s *Store) NotNow(ctx context.Context, in PutBackInput) (PutBackResult, error) {
	return s.putBackDecision(ctx, in, func(tx *sql.Tx, t taskRow, _, now int64, out *PutBackResult) error {
		res, err := tx.ExecContext(ctx, `UPDATE task SET put_back_state='not_now', last_activity_at=?
			WHERE id=? AND put_back_state='offered'`, now, t.id)
		if err := affectedOne(res, err); err != nil {
			if errors.Is(err, ErrConflict) {
				return nil
			}
			return err
		}
		out.Applied = true
		return nil
	})
}

func (s *Store) putBackDecision(ctx context.Context, in PutBackInput,
	fn func(tx *sql.Tx, t taskRow, latestRound, now int64, out *PutBackResult) error) (PutBackResult, error) {
	var out PutBackResult
	var outcome error
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		ev, dup, err := claimEvent(ctx, tx, in.DedupKey, "put_back", now)
		if err != nil {
			return err
		}
		if dup {
			out.Duplicate = true
			return tx.QueryRowContext(ctx, `SELECT put_back_state FROM task WHERE id=?`, in.TaskID).Scan(&out.State)
		}
		outcome, err = func() (error, error) {
			t, err := loadTask(ctx, tx, in.TaskID)
			if errors.Is(err, ErrNotFound) || (err == nil && t.bindingID != in.BindingID) {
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
			var latest int64
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM round WHERE task_id=?`, t.id).Scan(&latest); err != nil {
				return nil, err
			}
			if in.RoundID != 0 && in.RoundID != latest {
				return ErrNotLatestRound, nil
			}
			if err := fn(tx, t, latest, now, &out); err != nil {
				if errors.Is(err, ErrRoundInProgress) || errors.Is(err, ErrChoicePending) || errors.Is(err, ErrPutBackBusy) {
					return err, nil
				}
				return nil, err
			}
			return nil, nil
		}()
		if err != nil {
			return err
		}
		if out.State == "" {
			if err := tx.QueryRowContext(ctx, `SELECT put_back_state FROM task WHERE id=?`, in.TaskID).Scan(&out.State); err != nil &&
				!errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		result, taskID := ResultApplied, in.TaskID
		if outcome != nil || !out.Applied {
			result = ResultRejected
		}
		if errors.Is(outcome, ErrNotFound) {
			taskID = 0
		}
		return finishEvent(ctx, tx, ev.id, result, taskID, 0, 0)
	})
	if err != nil {
		return PutBackResult{}, err
	}
	return out, outcome
}

// IDEReply is an IDE completion push (R9.3).
type IDEReply struct {
	SessionID   string
	Reply       string // the last assistant reply; only its SHA-256 is stored
	WorkspaceID int64  // 0 when unknown
}

// NoteIDEReply records the push once per session and reply content
// (ide_notice.dedup_key is unique). first is false for a repeat, which the
// caller does not send.
func (s *Store) NoteIDEReply(ctx context.Context, in IDEReply) (id int64, first bool, err error) {
	if in.SessionID == "" {
		return 0, false, errors.New("task: empty IDE session id")
	}
	sum := sha256.Sum256([]byte(in.Reply))
	key := in.SessionID + ":" + hex.EncodeToString(sum[:])
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO ide_notice (dedup_key, session_id, workspace_id, created_at)
			VALUES (?, ?, NULLIF(?, 0), ?) ON CONFLICT(dedup_key) DO NOTHING`, key, in.SessionID, in.WorkspaceID, s.nowMs())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		first = n == 1
		return tx.QueryRowContext(ctx, `SELECT id FROM ide_notice WHERE dedup_key=?`, key).Scan(&id)
	})
	return id, first, err
}
