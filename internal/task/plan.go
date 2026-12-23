package task

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"agentrelay/internal/redact"
)

// 对话里判断活的大小 (v7 第 3 步, conv_plan): a round AgentRelay judged too
// big for a conversation ends without running, with a proposal to hand it
// to an AI team; the owner hands it over or keeps it in the conversation.

// Plan states.
const (
	PlanProposed = "proposed"
	PlanHanded   = "handed"
	PlanKept     = "kept"
)

// Plan is a proposal of a round.
type Plan struct {
	ID       int64
	TaskID   int64
	RoundID  int64
	State    string
	Reason   string
	Goal     string
	Carry    string
	TeamID   int64
	ModuleID int64
	WorkID   int64
	At       time.Time
}

// PlanInput is a proposal to record.
type PlanInput struct {
	Reason, Goal, Carry string
	TeamID, ModuleID    int64
}

// ProposePending ends a pending run that never got a process because the
// round was judged too big: the run succeeded, the round is done (its
// answer is the proposal), and the proposal is recorded. credits are what
// the judgment cost. ErrConflict when the run is not pending (stopped).
func (s *Store) ProposePending(ctx context.Context, runID int64, credits float64, p PlanInput) (Finished, error) {
	var out Finished
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var taskID int64
		var stopReason sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT r.id, r.task_id, r.reason FROM run x JOIN round r ON r.id = x.round_id
			WHERE x.id=? AND x.state='pending' AND r.state IN `+activeRound, runID).Scan(&out.RoundID, &taskID, &stopReason)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if stopReason.Valid {
			return ErrConflict // a stop is ending it
		}
		res, err := tx.ExecContext(ctx, `UPDATE run SET state='succeeded', started_at=?, ended_at=?, credits=? WHERE id=? AND state='pending'`,
			now, now, credits, runID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE round SET credits = credits + ?, started_at = COALESCE(started_at, ?) WHERE id=?`,
			credits, now, out.RoundID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO conv_plan (task_id, round_id, state, reason, goal, carry, team_id, module_id, created_at, updated_at)
			VALUES (?, ?, 'proposed', ?, ?, ?, ?, ?, ?, ?)`, taskID, out.RoundID, redact.Redact(p.Reason), redact.Redact(p.Goal),
			redact.Redact(p.Carry), p.TeamID, p.ModuleID, now, now); err != nil {
			return err
		}
		if err := touch(ctx, tx, taskID, now); err != nil {
			return err
		}
		out.RoundState = RoundDone
		out.Next, err = endRound(ctx, tx, out.RoundID, out.RoundState, "", now)
		return err
	})
	return out, err
}

// Plans returns a task's proposals, oldest first.
func (s *Store) Plans(ctx context.Context, taskID int64) ([]Plan, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, round_id, state, reason, goal, carry, team_id, module_id, work_id, created_at
		FROM conv_plan WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Plan
	for rows.Next() {
		var p Plan
		var at int64
		if err := rows.Scan(&p.ID, &p.TaskID, &p.RoundID, &p.State, &p.Reason, &p.Goal, &p.Carry, &p.TeamID, &p.ModuleID, &p.WorkID, &at); err != nil {
			return nil, err
		}
		p.At = time.UnixMilli(at)
		out = append(out, p)
	}
	return out, rows.Err()
}

// Plan returns the proposal of a round.
func (s *Store) Plan(ctx context.Context, roundID int64) (Plan, error) {
	var p Plan
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT id, task_id, round_id, state, reason, goal, carry, team_id, module_id, work_id, created_at
		FROM conv_plan WHERE round_id = ?`, roundID).Scan(&p.ID, &p.TaskID, &p.RoundID, &p.State, &p.Reason, &p.Goal, &p.Carry,
		&p.TeamID, &p.ModuleID, &p.WorkID, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	p.At = time.UnixMilli(at)
	return p, err
}

// Settled reports whether a task's conversation needs no more judging:
// one of its proposals was handed over or kept in the conversation.
func (s *Store) Settled(ctx context.Context, taskID int64) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM conv_plan WHERE task_id = ? AND state IN ('handed', 'kept')`, taskID).Scan(&n)
	return n > 0, err
}

// SettlePlan records the owner's choice on a proposal still open: kept
// (就在这里接着聊) or handed to the team's task workID. ErrConflict when
// it was settled before.
func (s *Store) SettlePlan(ctx context.Context, roundID int64, state string, workID int64) error {
	if state != PlanHanded && state != PlanKept {
		return errors.New("task: invalid plan state " + state)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE conv_plan SET state=?, work_id=?, updated_at=? WHERE round_id=? AND state='proposed'`,
		state, workID, s.nowMs(), roundID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

// RoundOwnerText is what the owner said in a round (conv_message).
func (s *Store) RoundOwnerText(ctx context.Context, roundID int64) (text, source string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT text, source FROM conv_message WHERE round_id = ? AND role = 'owner'`, roundID).Scan(&text, &source)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return text, source, err
}
