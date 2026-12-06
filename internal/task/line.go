package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Line states and pause reason codes (setup_profile).
const (
	LineActive = "active"
	LinePaused = "paused"

	PauseLoginExpired         = "login_expired"
	PauseVersionUnverified    = "version_unverified"
	PauseGuardSelfcheckFailed = "guard_selfcheck_failed"
	PauseConfigCheckFailed    = "config_check_failed"
	PauseDependencyMissing    = "dependency_missing"
)

// Intake switch sources (intake_state.source).
const (
	IntakeFromSetup   = "setup"   // the setup page switch
	IntakeFromCommand = "command" // /pause, /resume
)

// line is the effective setup_profile of a binding.
type line struct {
	id                int64
	state             string
	pauseReason       string
	executorProfileID int64
}

func lineFor(ctx context.Context, tx *sql.Tx, bindingID int64) (line, error) {
	var l line
	err := tx.QueryRowContext(ctx, `SELECT id, line_state, COALESCE(pause_reason, ''), COALESCE(executor_profile_id, 0)
		FROM setup_profile WHERE binding_id=? AND effective=1`, bindingID).Scan(&l.id, &l.state, &l.pauseReason, &l.executorProfileID)
	return l, notFound(err)
}

// intakeGate checks the intake switch, then the line (design「入站路由」).
// A refusal comes back as the second value; the first error is a failure.
func intakeGate(ctx context.Context, tx *sql.Tx, bindingID int64) (line, error, error) {
	var state string
	if err := tx.QueryRowContext(ctx, `SELECT state FROM intake_state WHERE id=1`).Scan(&state); err != nil {
		return line{}, nil, err
	}
	if state == "paused" {
		return line{}, ErrIntakePaused, nil
	}
	l, err := lineFor(ctx, tx, bindingID)
	if errors.Is(err, ErrNotFound) {
		return l, ErrLinePaused, nil // no effective line: treat as not taking tasks
	}
	if err != nil {
		return l, nil, err
	}
	if l.state != LineActive {
		return l, ErrLinePaused, nil
	}
	return l, nil, nil
}

// lineActive reports whether the task's line takes work; queued rounds are
// promoted only then.
func lineActive(ctx context.Context, tx *sql.Tx, bindingID int64) (bool, error) {
	l, err := lineFor(ctx, tx, bindingID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil && l.state == LineActive, err
}

// verifiedExecutor returns the executor and config version of the profile
// when its real-run verification for kind passed, else ErrKindUnverified.
func verifiedExecutor(ctx context.Context, tx *sql.Tx, profileID int64, kind string) (Executor, int64, error) {
	var exec, gitCheck, plainCheck string
	var version int64
	err := tx.QueryRowContext(ctx, `SELECT executor, config_version, git_run_check, plain_run_check FROM executor_profile WHERE id=?`,
		profileID).Scan(&exec, &version, &gitCheck, &plainCheck)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrKindUnverified
	}
	if err != nil {
		return "", 0, err
	}
	check := plainCheck
	if kind == KindGit {
		check = gitCheck
	}
	if check != "passed" {
		return "", 0, ErrKindUnverified
	}
	return Executor(exec), version, nil
}

// SetRunCheck records the real-run verification of an executor profile for
// one workspace kind (design「验通」).
func (s *Store) SetRunCheck(ctx context.Context, profileID int64, kind string, passed bool) error {
	col := map[string]string{KindGit: "git_run", KindPlain: "plain_run"}[kind]
	if col == "" {
		return fmt.Errorf("task: invalid workspace kind %q", kind)
	}
	state := "failed"
	if passed {
		state = "passed"
	}
	now := s.nowMs()
	res, err := s.db.ExecContext(ctx, `UPDATE executor_profile SET `+col+`_check=?, `+col+`_checked_at=?, updated_at=? WHERE id=?`,
		state, now, now, profileID)
	return notFoundIfNone(res, err)
}

// IntakeInput switches intake (R10.1). DedupKey is required for /pause and
// /resume so a redelivered command does not flip the switch back.
type IntakeInput struct {
	DedupKey  string
	BindingID int64 // the chat that sent the command; 0 from the setup page
	Paused    bool
	Source    string // IntakeFromSetup or IntakeFromCommand
}

// SetIntake writes the single intake_state row and audits a change.
// changed is false when the switch already had that state.
func (s *Store) SetIntake(ctx context.Context, in IntakeInput) (changed bool, err error) {
	if in.Source != IntakeFromSetup && in.Source != IntakeFromCommand {
		return false, fmt.Errorf("task: invalid intake source %q", in.Source)
	}
	state, typ := "open", AuditIntakeResumed
	if in.Paused {
		state, typ = "paused", AuditIntakePaused
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var evID int64
		if in.DedupKey != "" {
			ev, dup, err := claimEvent(ctx, tx, in.DedupKey, "command", now)
			if err != nil || dup {
				return err
			}
			evID = ev.id
		}
		res, err := tx.ExecContext(ctx, `UPDATE intake_state SET state=?, source=?, updated_at=? WHERE id=1 AND state<>?`,
			state, in.Source, now, state)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		changed = n == 1
		if evID != 0 {
			if err := finishEvent(ctx, tx, evID, ResultApplied, 0, 0, 0); err != nil {
				return err
			}
		}
		if !changed {
			return nil
		}
		ev := AuditEvent{Type: typ, DecisionSource: in.Source, BindingID: in.BindingID}
		if in.BindingID != 0 {
			if err := tx.QueryRowContext(ctx, `SELECT channel FROM binding WHERE id=?`, in.BindingID).Scan(&ev.Channel); err != nil {
				return notFound(err)
			}
		}
		return appendAudit(ctx, tx, now, ev)
	})
	return changed, err
}

// PauseLine moves an active line to paused with a reason code and audits
// line_paused. It returns false when the line was not active (a paused line
// keeps its first reason).
func (s *Store) PauseLine(ctx context.Context, profileID int64, reason string) (bool, error) {
	if reason == "" {
		return false, errors.New("task: empty pause reason")
	}
	var changed bool
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		res, err := tx.ExecContext(ctx, `UPDATE setup_profile SET line_state='paused', pause_reason=?, paused_at=?, updated_at=?
			WHERE id=? AND line_state='active'`, reason, now, now, profileID)
		if err := affectedOne(res, err); err != nil {
			if errors.Is(err, ErrConflict) {
				return nil
			}
			return err
		}
		changed = true
		return auditLine(ctx, tx, now, profileID, AuditLinePaused, reason)
	})
	return changed, err
}

// Resumed is the result of ResumeLine.
type Resumed struct {
	Changed bool
	// Runs are the pending runs of queued rounds promoted now, one per task,
	// in task order; the scheduler claims and starts them.
	Runs []int64
}

// ResumeLine moves a paused line back to active, audits line_resumed and, in
// the same transaction, promotes the earliest queued round of every task on
// the line that has no active round.
func (s *Store) ResumeLine(ctx context.Context, profileID int64) (Resumed, error) {
	var out Resumed
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var reason sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT pause_reason FROM setup_profile WHERE id=?`, profileID).Scan(&reason); err != nil {
			return notFound(err)
		}
		res, err := tx.ExecContext(ctx, `UPDATE setup_profile SET line_state='active', pause_reason=NULL, paused_at=NULL, updated_at=?
			WHERE id=? AND line_state='paused'`, now, profileID)
		if err := affectedOne(res, err); err != nil {
			if errors.Is(err, ErrConflict) {
				return nil
			}
			return err
		}
		out.Changed = true
		if err := auditLine(ctx, tx, now, profileID, AuditLineResumed, reason.String); err != nil {
			return err
		}
		tasks, err := queryIDs(ctx, tx, `SELECT DISTINCT r.task_id FROM round r JOIN task t ON t.id = r.task_id
			JOIN setup_profile p ON p.binding_id = t.binding_id WHERE p.id=? AND r.state='queued' ORDER BY r.task_id`, profileID)
		if err != nil {
			return err
		}
		for _, taskID := range tasks {
			p, err := promoteNext(ctx, tx, taskID, now)
			if err != nil {
				return err
			}
			if p.RunID != 0 {
				out.Runs = append(out.Runs, p.RunID)
			}
		}
		return nil
	})
	return out, err
}

func auditLine(ctx context.Context, tx *sql.Tx, now, profileID int64, typ, reason string) error {
	ev := AuditEvent{Type: typ, Target: reason}
	var bindingID sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT binding_id FROM setup_profile WHERE id=?`, profileID).Scan(&bindingID); err != nil {
		return err
	}
	if bindingID.Valid {
		ev.BindingID = bindingID.Int64
		if err := tx.QueryRowContext(ctx, `SELECT channel FROM binding WHERE id=?`, bindingID.Int64).Scan(&ev.Channel); err != nil {
			return err
		}
	}
	return appendAudit(ctx, tx, now, ev)
}

func notFoundIfNone(res sql.Result, err error) error {
	if err := affectedOne(res, err); errors.Is(err, ErrConflict) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	return nil
}
