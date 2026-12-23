package task

import (
	"context"
	"time"
)

// Read-only queries for the console (控制台). Titles come from the task
// cards (the screened start of the owner's message the card shows); the
// rounds' prompts are cleared when they end.

// ConsoleRound is one round as the console lists it.
type ConsoleRound struct {
	TaskID    int64
	Number    int64
	RoundID   int64
	Title     string
	Workspace string
	Executor  Executor
	State     string // queued, running, waiting_approval, done, not_done, needs_owner (accepted is running)
	Reason    string // not_done: failed, timed_out, cancelled, interrupted, invalid_config
	// Stopping: the owner stopped the task and the round has not ended
	// yet (its run is still being cancelled).
	Stopping bool
	// Model, Effort and Route are what the round's last run ran with and
	// why (migration 0007); empty for the executor's defaults.
	Model, Effort, Route string
	CreatedAt            time.Time
	StartedAt            time.Time
	EndedAt              time.Time
	Active               time.Duration
	Credits              float64
}

// roundTitle is the title of round r from its task cards, "" when none
// has one.
const roundTitle = `COALESCE((SELECT json_extract(c.content, '$.task.title') FROM card c
	WHERE c.task_id = r.task_id AND c.kind = 'task' AND json_valid(c.content)
	AND json_extract(c.content, '$.task.round_id') = r.id AND json_extract(c.content, '$.task.title') IS NOT NULL
	ORDER BY c.id LIMIT 1), '')`

// ConsoleRounds returns rounds newest first: the active and queued ones
// when active, otherwise those that ended since since, at most limit,
// before round ID before (0: from the newest).
func (s *Store) ConsoleRounds(ctx context.Context, active bool, since time.Time, before int64, limit int) ([]ConsoleRound, error) {
	where := `r.state IN ('queued', 'accepted', 'running', 'waiting_approval')`
	args := []any{}
	if !active {
		where = `r.state IN ('done', 'not_done', 'needs_owner') AND r.ended_at >= ?`
		args = append(args, since.UnixMilli())
	}
	if before > 0 {
		where += ` AND r.id < ?`
		args = append(args, before)
	}
	args = append(args, limit)
	return s.consoleRounds(ctx, where+` ORDER BY r.id DESC LIMIT ?`, args...)
}

// FirstRound is the first round of bindingID's tasks created at or after
// since (the setup page's first task), nil when there is none yet.
func (s *Store) FirstRound(ctx context.Context, bindingID int64, since time.Time) (*ConsoleRound, error) {
	out, err := s.consoleRounds(ctx, `t.binding_id = ? AND r.created_at >= ? ORDER BY r.id LIMIT 1`, bindingID, since.UnixMilli())
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return &out[0], nil
}

func (s *Store) consoleRounds(ctx context.Context, where string, args ...any) ([]ConsoleRound, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.task_id, t.number, r.id, `+roundTitle+`, w.name, t.executor, r.state,
		COALESCE(r.reason, ''), r.created_at, COALESCE(r.started_at, 0), COALESCE(r.ended_at, 0), r.active_ms, r.credits,
		t.cancel_requested_at IS NOT NULL AND r.state IN ('accepted', 'running', 'waiting_approval'),
		COALESCE(x.model, ''), COALESCE(x.effort, ''), COALESCE(x.route_reason, '')
		FROM round r JOIN task t ON t.id = r.task_id JOIN workspace w ON w.id = t.workspace_id
		LEFT JOIN run x ON x.id = (SELECT MAX(id) FROM run WHERE round_id = r.id)
		WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConsoleRound
	for rows.Next() {
		var c ConsoleRound
		var created, started, ended, active int64
		if err := rows.Scan(&c.TaskID, &c.Number, &c.RoundID, &c.Title, &c.Workspace, &c.Executor, &c.State,
			&c.Reason, &created, &started, &ended, &active, &c.Credits, &c.Stopping, &c.Model, &c.Effort, &c.Route); err != nil {
			return nil, err
		}
		if c.State == "accepted" {
			c.State = "running"
		}
		c.CreatedAt, c.Active = time.UnixMilli(created), time.Duration(active)*time.Millisecond
		if started > 0 {
			c.StartedAt = time.UnixMilli(started)
		}
		if ended > 0 {
			c.EndedAt = time.UnixMilli(ended)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ConsoleCounts are the overview's numbers.
type ConsoleCounts struct {
	Running      int // rounds accepted, running or waiting for an approval
	Queued       int
	Pending      int // approvals waiting for the owner
	DoneToday    int // rounds that ended since dayStart
	CreditsToday float64
}

// Counts returns the overview's numbers; dayStart is the start of today
// in the owner's time zone.
func (s *Store) Counts(ctx context.Context, dayStart time.Time) (ConsoleCounts, error) {
	var c ConsoleCounts
	err := s.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM round WHERE state IN ('accepted', 'running', 'waiting_approval')),
		(SELECT COUNT(*) FROM round WHERE state = 'queued'),
		(SELECT COUNT(*) FROM approval WHERE state = 'pending' AND card_id IS NOT NULL),
		(SELECT COUNT(*) FROM round WHERE state IN ('done', 'not_done', 'needs_owner') AND ended_at >= ?1),
		(SELECT COALESCE(SUM(credits), 0) FROM run WHERE ended_at >= ?1)`, dayStart.UnixMilli()).
		Scan(&c.Running, &c.Queued, &c.Pending, &c.DoneToday, &c.CreditsToday)
	return c, err
}

// LocalToday is how many of the owner's events since dayStart AgentRelay
// answered by itself, without a model: commands (/status, /list, /new…),
// confirmations and stops.
func (s *Store) LocalToday(ctx context.Context, dayStart time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM inbound_event WHERE kind IN ('command', 'decision', 'stop') AND received_at >= ?`,
		dayStart.UnixMilli()).Scan(&n)
	return n, err
}

// ConsolePending is an approval waiting for the owner, as the console
// shows it.
type ConsolePending struct {
	ApprovalID int64
	TaskID     int64
	Number     int64
	RoundID    int64
	Title      string
	Workspace  string
	Summary    string // redacted: rule title and target
	RuleID     string
	Proxied    bool
	Since      time.Time // when the approval was sent
}

// PendingApprovals returns the approvals waiting for the owner whose card
// is registered (announced), oldest first.
func (s *Store) PendingApprovals(ctx context.Context) ([]ConsolePending, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.id, a.task_id, t.number, a.round_id, `+roundTitle+`,
		w.name, a.summary, a.rule_id, a.proxied, a.created_at
		FROM approval a JOIN round r ON r.id = a.round_id JOIN task t ON t.id = a.task_id JOIN workspace w ON w.id = t.workspace_id
		WHERE a.state = 'pending' AND a.card_id IS NOT NULL ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConsolePending
	for rows.Next() {
		var p ConsolePending
		var since int64
		if err := rows.Scan(&p.ApprovalID, &p.TaskID, &p.Number, &p.RoundID, &p.Title, &p.Workspace, &p.Summary,
			&p.RuleID, &p.Proxied, &since); err != nil {
			return nil, err
		}
		p.Since = time.UnixMilli(since)
		out = append(out, p)
	}
	return out, rows.Err()
}

// AuditRow is one audit record as the console lists it. Workspace is the
// name of the task's workspace, "" for records without a task.
type AuditRow struct {
	ID             int64
	At             time.Time
	Type           string
	TaskNumber     int64
	Workspace      string
	Level          string
	RuleID         string
	Target         string
	Decision       string
	DecisionSource string
}

// Audit filters of the console's 「记录」.
const (
	AuditFilterAll      = "all"
	AuditFilterDenied   = "denied"   // 被拦下的
	AuditFilterAsked    = "asked"    // 问过你的
	AuditFilterSettings = "settings" // 改了设置
)

// AuditRows returns audit records newest first, before ID before (0: from
// the newest), at most limit. Only the audit's own redacted fields.
func (s *Store) AuditRows(ctx context.Context, filter string, before int64, limit int) ([]AuditRow, error) {
	where := `1`
	switch filter {
	case AuditFilterDenied:
		where = `e.level = 'deny'`
	case AuditFilterAsked:
		where = `e.event_type IN ('approval_requested', 'approval_decided')`
	case AuditFilterSettings:
		where = `e.event_type = 'setting_changed'`
	}
	args := []any{}
	if before > 0 {
		where += ` AND e.id < ?`
		args = append(args, before)
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `SELECT e.id, e.at, e.event_type, COALESCE(e.task_number, 0), COALESCE(w.name, ''),
		COALESCE(e.level, ''), COALESCE(e.rule_id, ''), COALESCE(e.target, ''), COALESCE(e.decision, ''), COALESCE(e.decision_source, '')
		FROM audit_event e LEFT JOIN task t ON t.number = e.task_number LEFT JOIN workspace w ON w.id = t.workspace_id
		WHERE `+where+` ORDER BY e.id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditRow
	for rows.Next() {
		var r AuditRow
		var at int64
		if err := rows.Scan(&r.ID, &at, &r.Type, &r.TaskNumber, &r.Workspace, &r.Level, &r.RuleID, &r.Target,
			&r.Decision, &r.DecisionSource); err != nil {
			return nil, err
		}
		r.At = time.UnixMilli(at)
		out = append(out, r)
	}
	return out, rows.Err()
}
