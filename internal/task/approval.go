package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// NoExpiry is approval.expires_at since approvals stopped expiring: an
// approval waits until the owner answers, the task stops, or (Codex, a
// running Kiro run) the background restarts.
const NoExpiry int64 = 253402300799999 // 9999-12-31

// ReminderAfter is how long an approval waits before the one reminder
// (「#n 还在等你确认」, DueReminders).
const ReminderAfter = time.Hour

// Via says how an approval was decided beyond its source (approval.via).
const (
	ViaConsole   = "console"    // 同意 / 不同意 pressed in the console (source button)
	ViaOwnerRule = "owner_rule" // a push the owner allowed for the folder (source button, approved at once)
)

// RuleWorkSiteWrite is the rule of an approval for a write to a work site
// (internal/wt, 工作站点): the AI's command waits for it, and approving it
// lets only that request through, so it never becomes the round grant.
const RuleWorkSiteWrite = "ask.work-site-write"

// Decision is the final state of an approval.
type Decision string

const (
	Approved Decision = "approved"
	Declined Decision = "declined"
	Expired  Decision = "expired" // stop and restart end the round; source timeout (approvals from before they stopped expiring) counted as declined
)

// Source says who decided an approval.
type Source string

const (
	SourceButton Source = "button"
	SourceReply  Source = "reply"
	// SourceTimeout: no answer in time, counted as declined: approvals from
	// before they stopped expiring, and a work site write (RuleWorkSiteWrite)
	// the owner did not answer within its wait.
	SourceTimeout Source = "timeout"
	SourceStop    Source = "stop"
	SourceRestart Source = "restart"
)

// ApprovalInput is an "ask first" action reported by a running run.
type ApprovalInput struct {
	RunID   int64
	RuleID  string
	Summary string // redacted target description, shown on the approval card
	// AuditTarget is what approval_requested records: Summary with
	// programs outside the known list written as 其他程序 (design「审计」).
	// Empty records Summary.
	AuditTarget       string
	Proxied           bool   // push or PR that PushProxy runs after approval
	ExecutorRequestID string // Codex JSON-RPC id
	ExecutorItemID    string // Codex itemId
	// OwnerRule: the owner allowed this action for the folder in the
	// console. The approval is recorded as approved at once (via
	// owner_rule) without touching the round: no card, no waiting, no
	// round grant. PushProxy runs under it.
	OwnerRule bool
	// IgnoreGrant: the owner turned off 「同意一次后这一轮里别的也直接做」;
	// an existing round grant does not let this action through.
	IgnoreGrant bool
}

// Requested is the outcome of RequestApproval, in the order of design
// 「确认请求」.
type Requested struct {
	// Granted: the round already has a grant (round.grant_approval_id);
	// let the action through (push and PR go to PushProxy). ApprovalID is
	// the grant.
	Granted bool
	// Busy: the round already has a pending approval (ApprovalID). Codex
	// keeps the request in its wait queue; Kiro blocks and ends the round.
	Busy bool
	// Otherwise a new pending approval ApprovalID was created and the round
	// is waiting_approval.
	ApprovalID int64
	// OwnerRule: ApprovalID was recorded approved at once (ApprovalInput.OwnerRule).
	OwnerRule bool
}

// RequestApproval handles a Policy "ask first" on a running run in one
// transaction. At most one approval per round is pending: the partial unique
// index approval(round_id) WHERE state='pending' backs the Busy check.
// It returns ErrConflict when the run is not running or a stop was requested.
func (s *Store) RequestApproval(ctx context.Context, in ApprovalInput) (Requested, error) {
	var out Requested
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var taskID, roundID int64
		var grant sql.NullInt64
		var stopReason sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT r.task_id, r.id, r.grant_approval_id, r.reason FROM run x JOIN round r ON r.id = x.round_id
			WHERE x.id=? AND x.state='running' AND r.state IN ('running', 'waiting_approval')`, in.RunID).
			Scan(&taskID, &roundID, &grant, &stopReason)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if stopReason.Valid {
			return ErrConflict
		}
		if in.OwnerRule {
			res, err := tx.ExecContext(ctx, `INSERT INTO approval (task_id, round_id, run_id, executor_request_id, executor_item_id,
				proxied, rule_id, summary, state, decided_at, source, via, expires_at, created_at)
				VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, 'approved', ?, 'button', 'owner_rule', ?, ?)`,
				taskID, roundID, in.RunID, in.ExecutorRequestID, in.ExecutorItemID, in.Proxied, in.RuleID, in.Summary, now, now, now)
			if err != nil {
				return err
			}
			out.ApprovalID, _ = res.LastInsertId()
			out.OwnerRule = true
			return touch(ctx, tx, taskID, now)
		}
		if grant.Valid && !in.IgnoreGrant {
			out = Requested{Granted: true, ApprovalID: grant.Int64}
			return nil
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO approval (task_id, round_id, run_id, executor_request_id, executor_item_id,
			proxied, rule_id, summary, state, expires_at, created_at)
			VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, 'pending', ?, ?) ON CONFLICT DO NOTHING`,
			taskID, roundID, in.RunID, in.ExecutorRequestID, in.ExecutorItemID, in.Proxied, in.RuleID, in.Summary, NoExpiry, now)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			// The round already has a pending approval.
			out.Busy = true
			return tx.QueryRowContext(ctx, `SELECT id FROM approval WHERE round_id=? AND state='pending'`, roundID).Scan(&out.ApprovalID)
		}
		out.ApprovalID, _ = res.LastInsertId()
		res, err = tx.ExecContext(ctx, `UPDATE round SET state='waiting_approval' WHERE id=? AND state IN ('running', 'waiting_approval')`, roundID)
		if err := affectedOne(res, err); err != nil {
			return err
		}
		if err := touch(ctx, tx, taskID, now); err != nil {
			return err
		}
		target := in.AuditTarget
		if target == "" {
			target = in.Summary
		}
		return auditTask(ctx, tx, now, taskID, AuditEvent{Type: AuditApprovalRequested, RoundID: roundID, RunID: in.RunID,
			Level: "ask", RuleID: in.RuleID, Target: target})
	})
	return out, err
}

// RoundGrant returns the grant of the run's round: the approval that
// approved this round (0 when none). It is valid for the rest of this round
// only; the next round and a replayed round have none.
func (s *Store) RoundGrant(ctx context.Context, runID int64) (int64, error) {
	var grant sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT r.grant_approval_id FROM run x JOIN round r ON r.id = x.round_id WHERE x.id=?`, runID).Scan(&grant)
	return grant.Int64, notFound(err)
}

// DecideInput is a button or reply decision. DedupKey is the
// platform callback or message id when there is one.
type DecideInput struct {
	ApprovalID int64
	Decision   Decision
	Source     Source
	DedupKey   string
	// Via is ViaConsole for a decision made in the console (Source is then
	// SourceButton); "" otherwise.
	Via string
}

// Decided reports the approval after a decision attempt. Applied is true
// only for the one caller whose conditional update won; everyone else sees
// the winner's State and Source.
type Decided struct {
	Applied       bool
	Duplicate     bool
	State         Decision
	Source        Source
	ContinueRunID int64 // Kiro continuation run inserted by this call
}

// Decide applies the first decision on a pending approval. The winner, in
// the same transaction, writes the round grant when approving, marks the
// decision for the Codex reply, or inserts the Kiro continuation run
// (run.approval_id is unique).
func (s *Store) Decide(ctx context.Context, in DecideInput) (Decided, error) {
	switch {
	case in.Via == ViaConsole && in.Source == SourceButton && (in.Decision == Approved || in.Decision == Declined):
	case in.Via != "":
		return Decided{}, fmt.Errorf("task: invalid decision via %q", in.Via)
	case (in.Source == SourceButton || in.Source == SourceReply) && (in.Decision == Approved || in.Decision == Declined):
	case in.Source == SourceTimeout && in.Decision == Declined:
	default:
		return Decided{}, fmt.Errorf("task: invalid decision %q from %q", in.Decision, in.Source)
	}
	var out Decided
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		var evID int64
		if in.DedupKey != "" {
			ev, dup, err := claimEvent(ctx, tx, in.DedupKey, "decision", now)
			if err != nil {
				return err
			}
			if dup {
				out.Duplicate = true
				return loadDecision(ctx, tx, in.ApprovalID, &out)
			}
			evID = ev.id
		}
		var err error
		out.Applied, out.ContinueRunID, err = decideTx(ctx, tx, in.ApprovalID, in.Decision, in.Source, in.Via, now)
		if err != nil {
			return err
		}
		if err := loadDecision(ctx, tx, in.ApprovalID, &out); err != nil {
			return err
		}
		if evID == 0 {
			return nil
		}
		result := ResultStale
		if out.Applied {
			result = ResultDecided
		}
		var taskID int64
		if err := tx.QueryRowContext(ctx, `SELECT task_id FROM approval WHERE id=?`, in.ApprovalID).Scan(&taskID); err != nil {
			return err
		}
		return finishEvent(ctx, tx, evID, result, taskID, 0, in.ApprovalID)
	})
	return out, err
}

func loadDecision(ctx context.Context, tx *sql.Tx, approvalID int64, out *Decided) error {
	var state string
	var source sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT state, source FROM approval WHERE id=?`, approvalID).Scan(&state, &source); err != nil {
		return notFound(err)
	}
	out.State, out.Source = Decision(state), Source(source.String)
	return nil
}

// decideTx is the single conditional update shared by buttons, replies,
// stop, round ends and restart. Stop and restart only expire the
// approval; their callers end the round.
func decideTx(ctx context.Context, tx *sql.Tx, approvalID int64, d Decision, src Source, via string, now int64) (applied bool, continueRunID int64, err error) {
	res, err := tx.ExecContext(ctx, `UPDATE approval SET state=?, decided_at=?, source=?, via=NULLIF(?, '') WHERE id=? AND state='pending'`,
		string(d), now, string(src), via, approvalID)
	if err := affectedOne(res, err); err != nil {
		if errors.Is(err, ErrConflict) {
			return false, 0, nil
		}
		return false, 0, err
	}
	var executor, runState, rule string
	var roundID, taskID, runID int64
	if err := tx.QueryRowContext(ctx, `SELECT t.executor, x.state, a.round_id, a.task_id, a.run_id, a.rule_id FROM approval a
		JOIN task t ON t.id = a.task_id JOIN run x ON x.id = a.run_id WHERE a.id=?`, approvalID).
		Scan(&executor, &runState, &roundID, &taskID, &runID, &rule); err != nil {
		return false, 0, err
	}
	if err := auditTask(ctx, tx, now, taskID, AuditEvent{Type: AuditApprovalDecided, RoundID: roundID, RunID: runID,
		RuleID: rule, Decision: string(d), DecisionSource: auditSource(src, via)}); err != nil {
		return false, 0, err
	}
	if src == SourceStop || src == SourceRestart {
		return true, 0, nil
	}
	if d == Approved && rule != RuleWorkSiteWrite {
		// The round grant: the rest of this round's "ask first" actions go
		// through. A later approval of the same round (the owner turned the
		// round grant off) becomes the grant, so PushProxy accepts it.
		if _, err := tx.ExecContext(ctx, `UPDATE round SET grant_approval_id=? WHERE id=?`,
			approvalID, roundID); err != nil {
			return false, 0, err
		}
	}
	switch {
	case Executor(executor).WaitsInProcess() && runState == "running":
		if _, err := tx.ExecContext(ctx, `UPDATE approval SET reply_pending=1 WHERE id=?`, approvalID); err != nil {
			return false, 0, err
		}
	case Executor(executor) == Kiro && runState == string(RunPausedForApproval):
		if continueRunID, err = insertContinuation(ctx, tx, approvalID, now); err != nil {
			return false, 0, err
		}
		// Kiro still running: only the decision is stored; FinishRun with
		// paused_for_approval inserts the continuation run.
	}
	if _, err := tx.ExecContext(ctx, `UPDATE round SET state='running' WHERE id=? AND state='waiting_approval'`, roundID); err != nil {
		return false, 0, err
	}
	return true, continueRunID, touch(ctx, tx, taskID, now)
}

// TakeReply hands a Codex decision to the executor exactly once. ok is false
// when there is nothing to send or another caller already took it.
func (s *Store) TakeReply(ctx context.Context, approvalID int64) (d Decision, ok bool, err error) {
	var state string
	err = s.db.QueryRowContext(ctx, `UPDATE approval SET reply_pending=0 WHERE id=? AND reply_pending=1 RETURNING state`, approvalID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return Decision(state), true, nil
}

// auditSource is the decision_source written for a decision: via when set
// (console), otherwise the source.
func auditSource(src Source, via string) string {
	if via != "" {
		return via
	}
	return string(src)
}

// Reminder is a pending approval due for its reminder (DueReminders).
type Reminder struct {
	ApprovalID int64
	TaskID     int64
	Number     int64
	BindingID  int64
	Summary    string
	// CardPlatformID is the approval card's message (Lark message_id,
	// DingTalk card id), "" when unknown; the reminder replies to it.
	CardPlatformID string
	Since          time.Time // when the approval was sent
}

// DueReminders claims the pending approvals sent ReminderAfter ago or
// more that were not reminded yet: each is marked reminded in the same
// statement, so it is returned once.
func (s *Store) DueReminders(ctx context.Context) ([]Reminder, error) {
	now := s.nowMs()
	rows, err := s.db.QueryContext(ctx, `UPDATE approval SET reminded_at=? WHERE state='pending' AND reminded_at IS NULL AND created_at <= ?
		RETURNING id`, now, now-ReminderAfter.Milliseconds())
	if err != nil {
		return nil, err
	}
	ids, err := scanInts(rows)
	if err != nil {
		return nil, err
	}
	var out []Reminder
	for _, id := range ids {
		var r Reminder
		var platform sql.NullString
		var created int64
		err := s.db.QueryRowContext(ctx, `SELECT a.id, a.task_id, t.number, t.binding_id, a.summary, c.platform_id, a.created_at
			FROM approval a JOIN task t ON t.id = a.task_id LEFT JOIN card c ON c.id = a.card_id WHERE a.id=?`, id).
			Scan(&r.ApprovalID, &r.TaskID, &r.Number, &r.BindingID, &r.Summary, &platform, &created)
		if err != nil {
			return nil, err
		}
		r.CardPlatformID, r.Since = platform.String, time.UnixMilli(created)
		out = append(out, r)
	}
	return out, nil
}
