package task

import (
	"context"
	"database/sql"
	"errors"
)

// Replay prompt prefixes (design「重启恢复」).
const (
	ReplayNote        = "上次执行被重启打断了，先看已经做到哪，再接着做完。"
	ReplayUnknownPush = "上次的推送结果不明。"
)

// PendingCheck describes a pending run found at restart. Recover asks the
// caller whether the round's binding and executor config are still valid.
type PendingCheck struct {
	RunID                 int64
	RoundID               int64
	TaskID                int64
	BindingID             int64
	BindingVersion        int64
	Executor              Executor
	ExecutorConfigVersion int64
}

// Recovered is the result of Recover.
type Recovered struct {
	Interrupted      []int64 // runs that were running, now interrupted
	Requeued         []int64 // rounds back in the queue for their one replay
	NotDone          []int64 // rounds already replayed once, now not_done(interrupted)
	Stopped          []int64 // rounds with a stop in progress, ended with its reason
	InvalidConfig    []int64 // rounds ended not_done(invalid_config)
	ExpiredApprovals []int64 // pending approvals, now expired(restart)
	UnknownProxies   []int64 // proxy actions that were running, now unknown
	// Runs are the pending runs to start, each once (Claim decides): valid
	// pending runs from before the restart and the promoted replays.
	Runs []int64
}

// Recover runs once at startup, after leftover processes are reaped, in one
// transaction: running runs become interrupted; pending approvals expire
// with source restart, except those of Kiro runs paused for them, which
// keep waiting (their rounds are left as they are); running proxy actions become unknown; an in-progress
// round left without a live run goes back to the queue once (replay_count
// 0 -> 1, grant cleared, prompt prefixed with ReplayNote) and, having the
// lowest ID, is promoted ahead of the task's other queued rounds; a round
// that was already replayed ends not_done(interrupted). Every pending run,
// including the promoted replays, is checked with valid; an invalid one is
// cancelled and its round ends not_done(invalid_config). Nothing is started
// here.
func (s *Store) Recover(ctx context.Context, valid func(PendingCheck) bool) (Recovered, error) {
	var out Recovered
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var err error
		if out.Interrupted, err = queryIDs(ctx, tx, `SELECT id FROM run WHERE state='running' ORDER BY id`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE run SET state='interrupted', ended_at=? WHERE state='running'`, now); err != nil {
			return err
		}
		// A Kiro run paused for its approval holds no process: the
		// approval keeps waiting, and the owner's answer inserts the
		// continuation as before the restart. Other pending approvals
		// (Codex, whose process held the request, and a Kiro run killed
		// before it paused) expire.
		pending, err := queryIDs(ctx, tx, `SELECT a.id FROM approval a JOIN run x ON x.id = a.run_id
			WHERE a.state='pending' AND x.state <> 'paused_for_approval' ORDER BY a.id`)
		if err != nil {
			return err
		}
		for _, id := range pending {
			applied, _, err := decideTx(ctx, tx, id, Expired, SourceRestart, "", now)
			if err != nil {
				return err
			}
			if applied {
				out.ExpiredApprovals = append(out.ExpiredApprovals, id)
			}
		}
		if out.UnknownProxies, err = queryIDs(ctx, tx, `SELECT id FROM proxy_action WHERE state='running' ORDER BY id`); err != nil {
			return err
		}
		for _, id := range out.UnknownProxies {
			if _, err := tx.ExecContext(ctx, `UPDATE proxy_action SET state='unknown', ended_at=? WHERE id=?`, now, id); err != nil {
				return err
			}
			if err := auditProxy(ctx, tx, now, id, ProxyUnknown); err != nil {
				return err
			}
		}
		// The time since the last output before the restart is unknown: drop it.
		if _, err := tx.ExecContext(ctx, `UPDATE round SET last_output_at=NULL WHERE last_output_at IS NOT NULL`); err != nil {
			return err
		}
		orphans, err := queryIDs(ctx, tx, `SELECT id FROM round WHERE state IN `+activeRound+`
			AND NOT EXISTS (SELECT 1 FROM run WHERE run.round_id = round.id AND run.state='pending')
			AND NOT EXISTS (SELECT 1 FROM approval a WHERE a.round_id = round.id AND a.state='pending') ORDER BY id`)
		if err != nil {
			return err
		}
		for _, id := range orphans {
			if err := recoverRound(ctx, tx, id, now, &out); err != nil {
				return err
			}
		}
		return checkPending(ctx, tx, valid, now, &out)
	})
	return out, err
}

// recoverRound handles an in-progress round whose run died with the old
// process.
func recoverRound(ctx context.Context, tx *sql.Tx, roundID, now int64, out *Recovered) error {
	var taskID int64
	var replays int
	var stopReason sql.NullString
	var unknownPush bool
	if err := tx.QueryRowContext(ctx, `SELECT task_id, replay_count, reason,
		EXISTS (SELECT 1 FROM proxy_action p WHERE p.round_id = round.id AND p.state='unknown') FROM round WHERE id=?`, roundID).
		Scan(&taskID, &replays, &stopReason, &unknownPush); err != nil {
		return err
	}
	switch {
	case stopReason.Valid: // the owner's stop (or a timeout) was in progress: finish it
		out.Stopped = append(out.Stopped, roundID)
		_, err := endRound(ctx, tx, roundID, RoundNotDone, stopReason.String, now)
		return err
	case replays > 0:
		out.NotDone = append(out.NotDone, roundID)
		_, err := endRound(ctx, tx, roundID, RoundNotDone, ReasonInterrupted, now)
		return err
	}
	note := ReplayNote
	if unknownPush {
		note += ReplayUnknownPush
	}
	res, err := tx.ExecContext(ctx, `UPDATE round SET state='queued', replay_count=1, grant_approval_id=NULL,
		prompt=? || CASE WHEN COALESCE(prompt, '') = '' THEN '' ELSE char(10) || char(10) || prompt END
		WHERE id=? AND state IN `+activeRound+` AND replay_count=0`, note, roundID)
	if err := affectedOne(res, err); err != nil {
		return err
	}
	out.Requeued = append(out.Requeued, roundID)
	return auditTask(ctx, tx, now, taskID, AuditEvent{Type: AuditRoundRequeued, RoundID: roundID})
}

// checkPending promotes the earliest queued round of every idle task, then
// checks every pending run with valid until none is left unchecked; an
// invalid one ends its round, which may promote the next queued round, and
// that run is checked too.
func checkPending(ctx context.Context, tx *sql.Tx, valid func(PendingCheck) bool, now int64, out *Recovered) error {
	idle, err := queryIDs(ctx, tx, `SELECT DISTINCT task_id FROM round r WHERE state='queued'
		AND NOT EXISTS (SELECT 1 FROM round a WHERE a.task_id = r.task_id AND a.state IN `+activeRound+`) ORDER BY task_id`)
	if err != nil {
		return err
	}
	for _, taskID := range idle {
		if _, err := promoteNext(ctx, tx, taskID, now); err != nil {
			return err
		}
	}
	// A promoted run always gets a higher ID than the runs already there,
	// so one pass in ID order also sees the runs promoted on the way.
	var last int64
	for {
		var c PendingCheck
		err := tx.QueryRowContext(ctx, `SELECT x.id, x.round_id, x.task_id, t.binding_id, t.binding_version, t.executor,
			t.executor_config_version FROM run x JOIN task t ON t.id = x.task_id WHERE x.state='pending' AND x.id > ?
			ORDER BY x.id LIMIT 1`, last).
			Scan(&c.RunID, &c.RoundID, &c.TaskID, &c.BindingID, &c.BindingVersion, &c.Executor, &c.ExecutorConfigVersion)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		last = c.RunID
		if valid == nil || valid(c) {
			out.Runs = append(out.Runs, c.RunID)
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE run SET state='cancelled', ended_at=? WHERE id=? AND state='pending'`, now, c.RunID); err != nil {
			return err
		}
		out.InvalidConfig = append(out.InvalidConfig, c.RoundID)
		if _, err := endRound(ctx, tx, c.RoundID, RoundNotDone, ReasonInvalidConfig, now); err != nil {
			return err
		}
	}
}
