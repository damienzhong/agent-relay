package task

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// RunInfo is a run with its round, task and workspace, loaded when the
// scheduler starts it.
type RunInfo struct {
	ID          int64
	Kind        string // RunKindStart, RunKindResume, RunKindApprovalContinue or RunKindReplay
	State       string
	ApprovalID  int64 // the decided approval an approval_continue run continues after
	RoundID     int64
	RoundKind   string // initial or follow_up
	RoundSeq    int    // 1 for the task's first round
	Prompt      string // round.prompt (with the restart note for a replay)
	Attachments string
	Task        TaskInfo
	Workspace   WorkspaceInfo
	Model       string // the executor profile's model and effort, empty for the defaults
	Effort      string
}

// Run loads run id for starting it.
func (s *Store) Run(ctx context.Context, id int64) (RunInfo, error) {
	r := RunInfo{ID: id}
	var taskID, wsID int64
	var approval sql.NullInt64
	var prompt sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT x.kind, x.state, x.approval_id, x.round_id, r.kind,
		(SELECT COUNT(*) FROM round p WHERE p.task_id = r.task_id AND p.id <= r.id), r.prompt, r.attachments, x.task_id, t.workspace_id
		FROM run x JOIN round r ON r.id = x.round_id JOIN task t ON t.id = x.task_id WHERE x.id=?`, id).
		Scan(&r.Kind, &r.State, &approval, &r.RoundID, &r.RoundKind, &r.RoundSeq, &prompt, &r.Attachments, &taskID, &wsID)
	if err != nil {
		return RunInfo{}, notFound(err)
	}
	r.ApprovalID, r.Prompt = approval.Int64, prompt.String
	if r.Task, err = s.Task(ctx, taskID); err != nil {
		return RunInfo{}, err
	}
	if r.Workspace, err = s.Workspace(ctx, wsID); err != nil {
		return RunInfo{}, err
	}
	// Every profile starts at config_version 1: among those with the
	// task's version, the line's own profile comes first (a draft for
	// another CLI must not lend its model).
	err = s.db.QueryRowContext(ctx, `SELECT e.model, e.effort FROM executor_profile e WHERE e.executor=? AND e.config_version=?
		ORDER BY EXISTS (SELECT 1 FROM setup_profile p WHERE p.binding_id=? AND p.effective=1 AND p.executor_profile_id=e.id) DESC,
		e.id DESC LIMIT 1`, string(r.Task.Executor), r.Task.ExecutorConfigVersion, r.Task.BindingID).Scan(&r.Model, &r.Effort)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RunInfo{}, err
	}
	if r.Task.Executor == Custom {
		// The task's own model, whatever the line uses now; the effort is
		// the model's own (custommodel.Model.Effort) unless a round sets one.
		r.Model, r.Effort = r.Task.ModelRef, ""
	}
	return r, nil
}

// LiveRun is a run recorded as running, with its process identity.
type LiveRun struct {
	RunID   int64
	PID     int
	Started time.Time // the process start time ps reported; zero when unknown
}

// RunningRuns lists the runs recorded as running. At startup they belong to
// the previous instance.
func (s *Store) RunningRuns(ctx context.Context) ([]LiveRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(pid, 0), COALESCE(proc_started_at, 0) FROM run WHERE state='running' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LiveRun
	for rows.Next() {
		var l LiveRun
		var started int64
		if err := rows.Scan(&l.RunID, &l.PID, &started); err != nil {
			return nil, err
		}
		if started > 0 {
			l.Started = time.UnixMilli(started)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ApprovalInfo is an approval request with its task.
type ApprovalInfo struct {
	ID        int64
	TaskID    int64
	Number    int64
	BindingID int64
	RoundID   int64
	RunID     int64
	CardID    int64
	State     Decision // "pending" while undecided
	Source    Source
	Via       string // ViaConsole, ViaOwnerRule or ""
	RuleID    string
	Summary   string
	Proxied   bool
	ExpiresAt time.Time
	DecidedAt time.Time // zero while pending
}

// Approval returns approval id.
func (s *Store) Approval(ctx context.Context, id int64) (ApprovalInfo, error) {
	a := ApprovalInfo{ID: id}
	var source, via sql.NullString
	var card, decided sql.NullInt64
	var expires int64
	err := s.db.QueryRowContext(ctx, `SELECT a.task_id, t.number, t.binding_id, a.round_id, a.run_id, a.card_id, a.state, a.source, a.via,
		a.rule_id, a.summary, a.proxied, a.expires_at, a.decided_at FROM approval a JOIN task t ON t.id = a.task_id WHERE a.id=?`, id).
		Scan(&a.TaskID, &a.Number, &a.BindingID, &a.RoundID, &a.RunID, &card, &a.State, &source, &via,
			&a.RuleID, &a.Summary, &a.Proxied, &expires, &decided)
	if err != nil {
		return ApprovalInfo{}, notFound(err)
	}
	a.Source, a.Via, a.CardID, a.ExpiresAt = Source(source.String), via.String, card.Int64, time.UnixMilli(expires)
	if decided.Valid {
		a.DecidedAt = time.UnixMilli(decided.Int64)
	}
	return a, nil
}

// PendingApprovalOf returns the task's pending approval ("同意 #n"), 0 when
// it has none. A task has at most one: only one round is active and the
// round has at most one.
func (s *Store) PendingApprovalOf(ctx context.Context, taskID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM approval WHERE task_id=? AND state='pending' ORDER BY id LIMIT 1`, taskID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// DueApprovals lists the pending approvals whose 30 minutes are up.
func (s *Store) DueApprovals(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM approval WHERE state='pending' AND expires_at <= ? ORDER BY id`, s.nowMs())
	if err != nil {
		return nil, err
	}
	return scanInts(rows)
}

// ProxyRecord is one push or PR AgentRelay performed in a round.
type ProxyRecord struct {
	Kind   string // push or pr
	Remote string
	Branch string
	State  string // running, succeeded, failed or unknown
	Result string // the PR or web link on success, the code on failure
}

// RoundSummary is what a task card shows about a round.
type RoundSummary struct {
	ID        int64
	TaskID    int64
	Kind      string // initial or follow_up
	State     string
	Reason    string
	CardID    int64
	StartedAt time.Time // zero before the first run started
	EndedAt   time.Time // zero while active
	Active    time.Duration
	Credits   float64
	// InputTokens and OutputTokens are the round's tokens (custom models):
	// the sum over its runs.
	InputTokens, OutputTokens int64
	// ContextPct is the session's context usage (0–100) the round's latest
	// run reported at its end (run.context_pct); ContextKnown is false when
	// none did.
	ContextPct   float64
	ContextKnown bool
	// Declined are the summaries of the round's approvals the owner
	// declined or let expire: the steps that were not done.
	Declined []string
	Proxies  []ProxyRecord
	// Files is the round's file list (AddRoundFiles).
	Files []FileChange
}

// Round returns the summary of round id.
func (s *Store) Round(ctx context.Context, id int64) (RoundSummary, error) {
	r := RoundSummary{ID: id}
	var reason sql.NullString
	var card, started, ended sql.NullInt64
	var active int64
	var files string
	err := s.db.QueryRowContext(ctx, `SELECT task_id, kind, state, reason, card_id, started_at, ended_at,
		active_ms + CASE WHEN last_output_at IS NULL THEN 0 ELSE MAX(0, ? - last_output_at) END, credits, files FROM round WHERE id=?`,
		s.nowMs(), id).Scan(&r.TaskID, &r.Kind, &r.State, &reason, &card, &started, &ended, &active, &r.Credits, &files)
	if err != nil {
		return RoundSummary{}, notFound(err)
	}
	if r.Files, err = decodeFiles(files); err != nil {
		return RoundSummary{}, err
	}
	r.Reason, r.CardID, r.Active = reason.String, card.Int64, time.Duration(active)*time.Millisecond
	if started.Valid {
		r.StartedAt = time.UnixMilli(started.Int64)
	}
	var pct sql.NullFloat64
	if err := s.db.QueryRowContext(ctx, `SELECT context_pct FROM run WHERE round_id=? AND context_pct IS NOT NULL ORDER BY id DESC LIMIT 1`, id).
		Scan(&pct); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RoundSummary{}, err
	}
	r.ContextPct, r.ContextKnown = pct.Float64, pct.Valid
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0) FROM run WHERE round_id=?`, id).
		Scan(&r.InputTokens, &r.OutputTokens); err != nil {
		return RoundSummary{}, err
	}
	if ended.Valid {
		r.EndedAt = time.UnixMilli(ended.Int64)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT summary FROM approval WHERE round_id=?
		AND (state='declined' OR (state='expired' AND source='timeout')) ORDER BY id`, id)
	if err != nil {
		return RoundSummary{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var sum string
		if err := rows.Scan(&sum); err != nil {
			return RoundSummary{}, err
		}
		r.Declined = append(r.Declined, sum)
	}
	if err := rows.Err(); err != nil {
		return RoundSummary{}, err
	}
	prows, err := s.db.QueryContext(ctx, `SELECT kind, remote, branch, state, result FROM proxy_action WHERE round_id=? ORDER BY id`, id)
	if err != nil {
		return RoundSummary{}, err
	}
	defer prows.Close()
	for prows.Next() {
		var p ProxyRecord
		if err := prows.Scan(&p.Kind, &p.Remote, &p.Branch, &p.State, &p.Result); err != nil {
			return RoundSummary{}, err
		}
		r.Proxies = append(r.Proxies, p)
	}
	return r, prows.Err()
}
