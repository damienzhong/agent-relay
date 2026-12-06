package task

import (
	"context"
	"database/sql"
	"errors"

	"agentrelay/internal/worktree"
)

// Workspace kinds.
const (
	KindGit   = "git"
	KindPlain = "plain"
)

const (
	sourceMessage       = "message"
	sourceSessionImport = "session_import"
)

// MessageInput is a private message (text or attachments) from a bound
// chat: "其他文本或附件", a quoted reply, "#n 内容" or "/new 内容".
type MessageInput struct {
	DedupKey    string
	BindingID   int64
	Prompt      string
	Attachments string // attachment references, stored on the round as is
	Slug        string // branch summary (worktree.Slug); used for git workspaces only
	// TaskID continues this task (quoted card or "#n") and makes it the
	// current task. 0 routes by chat state.
	TaskID int64
	// ForceNew is "/new 内容": open a new task with this message.
	ForceNew bool
}

// Intake is the outcome of a message. When Duplicate is set the event was
// delivered before; Result and the IDs describe that first outcome and the
// error is nil.
type Intake struct {
	Duplicate   bool
	Result      string
	TaskID      int64
	Number      int64
	Branch      string // empty for plain workspaces
	WorkspaceID int64
	NewTask     bool
	RoundID     int64
	RoundState  string // RoundAccepted or RoundQueued
	RunID       int64  // pending run of an accepted round; 0 when queued
	PauseReason string // with ErrLinePaused
	// WorkspaceMoved: the chat's current workspace was removed before this
	// message and the chat moved to the first remaining one; this
	// message's reply says so (once: the mark is consumed here).
	WorkspaceMoved bool
}

// Submit routes a message inside one transaction (design「入站路由」, last
// rows): it records the dedup key, checks the intake switch and then the
// line, and either opens a new task (no current task, the "next message
// opens a new task" flag, or ForceNew) or adds a round to the target task.
// A round on a task with an active or queued round is queued; otherwise it
// is accepted with a pending run. Refusals are committed with result
// refused and returned as ErrIntakePaused, ErrLinePaused or
// ErrKindUnverified; a redelivery returns the first outcome.
func (s *Store) Submit(ctx context.Context, in MessageInput) (Intake, error) {
	var out Intake
	var outcome error
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowMs()
		ev, dup, err := claimEvent(ctx, tx, in.DedupKey, "message", now)
		if err != nil {
			return err
		}
		if dup {
			out, err = duplicateIntake(ctx, tx, ev)
			return err
		}
		out, outcome, err = submitTx(ctx, tx, ev.id, in, now)
		if err != nil {
			return err
		}
		return finishEvent(ctx, tx, ev.id, out.Result, out.TaskID, out.RoundID, 0)
	})
	if err != nil {
		return Intake{}, err
	}
	return out, outcome
}

func submitTx(ctx context.Context, tx *sql.Tx, eventID int64, in MessageInput, now int64) (Intake, error, error) {
	chat, err := loadChat(ctx, tx, in.BindingID, now)
	if err != nil {
		return Intake{}, nil, err
	}
	moved := false
	if chat.workspaceMoved {
		if moved, err = consumeWorkspaceMoved(ctx, tx, in.BindingID, now); err != nil {
			return Intake{}, nil, err
		}
	}
	out, outcome, err := routeTx(ctx, tx, eventID, in, chat, now)
	out.WorkspaceMoved = moved
	return out, outcome, err
}

func routeTx(ctx context.Context, tx *sql.Tx, eventID int64, in MessageInput, chat chatState, now int64) (Intake, error, error) {
	ln, refusal, err := intakeGate(ctx, tx, in.BindingID)
	if err != nil || refusal != nil {
		return Intake{Result: ResultRefused, PauseReason: ln.pauseReason}, refusal, err
	}
	switch {
	case in.TaskID != 0:
		return followUpTx(ctx, tx, eventID, in, in.TaskID, now)
	case chat.newTaskNext || in.ForceNew || chat.currentTaskID == 0:
		return newTaskTx(ctx, tx, eventID, in, chat, ln, now)
	default:
		return followUpTx(ctx, tx, eventID, in, chat.currentTaskID, now)
	}
}

func newTaskTx(ctx context.Context, tx *sql.Tx, eventID int64, in MessageInput, chat chatState, ln line, now int64) (Intake, error, error) {
	if chat.workspaceID == 0 {
		return Intake{Result: ResultRejected}, ErrNoWorkspace, nil
	}
	ws, err := loadWorkspace(ctx, tx, chat.workspaceID)
	if err != nil {
		return Intake{}, nil, err
	}
	if ws.removed {
		return Intake{Result: ResultRejected, WorkspaceID: ws.id}, ErrWorkspaceRemoved, nil
	}
	exec, cfgVersion, err := verifiedExecutor(ctx, tx, ln.executorProfileID, ws.kind)
	if errors.Is(err, ErrKindUnverified) {
		return Intake{Result: ResultRefused, WorkspaceID: ws.id}, err, nil
	}
	if err != nil {
		return Intake{}, nil, err
	}
	if chat.newTaskNext {
		if err := consumeNewTaskFlag(ctx, tx, in.BindingID, now); err != nil {
			return Intake{}, nil, err
		}
	}
	out, err := createTask(ctx, tx, taskSpec{bindingID: in.BindingID, ws: ws, exec: exec, configVersion: cfgVersion,
		source: sourceMessage, slug: in.Slug, eventID: eventID, prompt: in.Prompt, attachments: in.Attachments, withRound: true}, now)
	out.Result = ResultCreated
	return out, nil, err
}

func followUpTx(ctx context.Context, tx *sql.Tx, eventID int64, in MessageInput, taskID, now int64) (Intake, error, error) {
	t, err := loadTask(ctx, tx, taskID)
	if errors.Is(err, ErrNotFound) || (err == nil && t.bindingID != in.BindingID) {
		// Other chats' tasks are invisible here.
		return Intake{Result: ResultRejected}, ErrNotFound, nil
	}
	if err != nil {
		return Intake{}, nil, err
	}
	out := Intake{TaskID: t.id, Number: t.number, Branch: t.branch, WorkspaceID: t.workspaceID}
	if t.workspaceRemoved {
		out.Result = ResultRejected
		return out, ErrWorkspaceRemoved, nil
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO round (task_id, kind, inbound_event_id, prompt, attachments, state, created_at)
		VALUES (?, 'follow_up', ?, ?, ?, 'queued', ?)`, t.id, eventID, in.Prompt, in.Attachments, now)
	if err != nil {
		return Intake{}, nil, err
	}
	out.RoundID, _ = res.LastInsertId()
	out.RoundState, out.Result = RoundQueued, ResultQueued
	p, err := promoteNext(ctx, tx, t.id, now)
	if err != nil {
		return Intake{}, nil, err
	}
	if p.RoundID == out.RoundID {
		out.RoundState, out.RunID, out.Result = RoundAccepted, p.RunID, ResultAccepted
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_state SET current_task_id=?, updated_at=? WHERE binding_id=?`,
		t.id, now, in.BindingID); err != nil {
		return Intake{}, nil, err
	}
	if err := touch(ctx, tx, t.id, now); err != nil {
		return Intake{}, nil, err
	}
	return out, nil, auditTask(ctx, tx, now, t.id, AuditEvent{Type: AuditFollowUp, RoundID: out.RoundID, Decision: out.RoundState})
}

type taskSpec struct {
	bindingID     int64
	ws            workspaceRow
	exec          Executor
	configVersion int64
	source        string
	slug          string
	sessionID     string
	eventID       int64
	prompt        string
	attachments   string
	withRound     bool
}

// consumeNewTaskFlag clears the "next message opens a new task" flag with a
// conditional update; only one message can consume it.
func consumeNewTaskFlag(ctx context.Context, tx *sql.Tx, bindingID, now int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE chat_state SET new_task_next=0, updated_at=? WHERE binding_id=? AND new_task_next=1`,
		now, bindingID)
	return affectedOne(res, err)
}

// createTask allocates the next number in the same transaction as the task
// insert, gives git workspaces their branch from worktree.BranchName, and
// makes the task the chat's current task.
func createTask(ctx context.Context, tx *sql.Tx, spec taskSpec, now int64) (Intake, error) {
	var channel string
	var bindingVersion int64
	if err := tx.QueryRowContext(ctx, `SELECT channel, identity_version FROM binding WHERE id=?`, spec.bindingID).
		Scan(&channel, &bindingVersion); err != nil {
		return Intake{}, notFound(err)
	}
	var number int64
	if err := tx.QueryRowContext(ctx, `UPDATE task_counter SET next_number = next_number + 1 WHERE id=1
		RETURNING next_number - 1`).Scan(&number); err != nil {
		return Intake{}, err
	}
	var branch sql.NullString
	if spec.ws.kind == KindGit {
		branch = sql.NullString{String: worktree.BranchName(int(number), spec.slug), Valid: true}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO task (number, channel, binding_id, binding_version, executor,
		executor_config_version, workspace_id, source, branch, session_id, last_activity_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?)`,
		number, channel, spec.bindingID, bindingVersion, string(spec.exec), spec.configVersion, spec.ws.id, spec.source,
		branch, spec.sessionID, now, now)
	if err != nil {
		return Intake{}, err
	}
	taskID, _ := res.LastInsertId()
	out := Intake{TaskID: taskID, Number: number, Branch: branch.String, WorkspaceID: spec.ws.id, NewTask: true}
	if spec.withRound {
		res, err := tx.ExecContext(ctx, `INSERT INTO round (task_id, kind, inbound_event_id, prompt, attachments, state, created_at)
			VALUES (?, 'initial', NULLIF(?, 0), ?, ?, 'accepted', ?)`, taskID, spec.eventID, spec.prompt, spec.attachments, now)
		if err != nil {
			return Intake{}, err
		}
		out.RoundID, _ = res.LastInsertId()
		if out.RunID, err = insertRun(ctx, tx, out.RoundID, taskID, RunKindStart, now); err != nil {
			return Intake{}, err
		}
		out.RoundState = RoundAccepted
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chat_state SET current_task_id=?, updated_at=? WHERE binding_id=?`,
		taskID, now, spec.bindingID); err != nil {
		return Intake{}, err
	}
	return out, auditTask(ctx, tx, now, taskID, AuditEvent{Type: AuditTaskCreated, RoundID: out.RoundID, Target: spec.ws.kind})
}

// duplicateIntake rebuilds the first outcome of a redelivered message.
func duplicateIntake(ctx context.Context, tx *sql.Tx, ev event) (Intake, error) {
	out := Intake{Duplicate: true, Result: ev.result, TaskID: ev.taskID, RoundID: ev.roundID}
	if ev.taskID != 0 {
		var branch sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT number, branch, workspace_id FROM task WHERE id=?`, ev.taskID).
			Scan(&out.Number, &branch, &out.WorkspaceID); err != nil {
			return Intake{}, err
		}
		out.Branch = branch.String
	}
	return out, nil
}
