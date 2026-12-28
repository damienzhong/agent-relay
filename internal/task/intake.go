package task

import (
	"context"
	"database/sql"
	"errors"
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
	// TaskID continues this task (quoted card or "#n") and makes it the
	// current task. 0 routes by chat state.
	TaskID int64
	// ForceNew is "/new 内容": open a new task with this message.
	ForceNew bool
	// Executor is "/codex 内容", "/claude 内容", "/kiro 内容": open a new
	// task (as ForceNew) run by this executor, on its workspace of the
	// chat's current folder. "" is the line's executor; a follow-up always
	// keeps its task's executor.
	Executor Executor
	// Console: the message came from the console's 对话. A new task opens
	// in WorkspaceID (0: the chat's current workspace) and neither the
	// chat's current task nor its 「下一条开新任务」 changes, so the phone
	// goes on as before.
	Console     bool
	WorkspaceID int64
}

// Intake is the outcome of a message. When Duplicate is set the event was
// delivered before; Result and the IDs describe that first outcome and the
// error is nil.
type Intake struct {
	Duplicate   bool
	Result      string
	TaskID      int64
	Number      int64
	WorkspaceID int64
	NewTask     bool
	RoundID     int64
	RoundState  string // RoundAccepted or RoundQueued
	RunID       int64  // pending run of an accepted round; 0 when queued
	PauseReason string // with ErrLinePaused
	// Executor is the executor of the new task, or the one asked for with
	// ErrKindUnverified, ErrNoWorkspaceFor and ErrExecutorLogin.
	Executor Executor
	// Folder is the chat's current folder (its name) with ErrNoWorkspaceFor.
	Folder string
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
	if err != nil {
		return Intake{Result: ResultRefused, PauseReason: ln.pauseReason}, refusal, err
	}
	if in.Executor != "" {
		lineExec, err := lineExecutor(ctx, tx, in.BindingID)
		if err != nil {
			return Intake{}, nil, err
		}
		if in.Executor == lineExec {
			in.Executor = "" // the line's own: as /new
		} else if errors.Is(refusal, ErrLinePaused) && executorPause(ln) {
			refusal = nil // what is paused is the line's executor, not this one
		}
		in.ForceNew = true
	}
	if refusal != nil {
		return Intake{Result: ResultRefused, PauseReason: ln.pauseReason}, refusal, nil
	}
	switch {
	case in.TaskID != 0 && in.Executor == "":
		return followUpTx(ctx, tx, eventID, in, in.TaskID, now)
	case in.Console:
		return consoleTaskTx(ctx, tx, eventID, in, chat, ln, now)
	case chat.newTaskNext || in.ForceNew || chat.currentTaskID == 0:
		return newTaskTx(ctx, tx, eventID, in, chat, ln, now)
	default:
		return followUpTx(ctx, tx, eventID, in, chat.currentTaskID, now)
	}
}

// executorPause reports whether the line is paused for its own executor
// (its login, version or config), so a new task of another executor may
// still start. Follow-ups keep waiting for the line, as before.
func executorPause(ln line) bool {
	if ln.id == 0 {
		return false
	}
	switch ln.pauseReason {
	case PauseLoginExpired, PauseVersionUnverified, PauseConfigCheckFailed:
		return true
	}
	return false
}

func newTaskTx(ctx context.Context, tx *sql.Tx, eventID int64, in MessageInput, chat chatState, ln line, now int64) (Intake, error, error) {
	if in.Executor != "" {
		return otherExecutorTaskTx(ctx, tx, eventID, in, chat, now)
	}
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
		source: sourceMessage, eventID: eventID, prompt: in.Prompt, attachments: in.Attachments, withRound: true}, now)
	out.Result, out.Executor = ResultCreated, exec
	return out, nil, err
}

// primaryPath is the SQL for the real path of workspace w's primary folder
// (its live folder with the lowest ordinal).
const primaryPath = `(SELECT r.real_path FROM workspace_root r WHERE r.workspace_id = w.id AND r.removed_at IS NULL
	ORDER BY r.ordinal LIMIT 1)`

// otherExecutorTaskTx opens a new task run by in.Executor, not the line's
// executor: on that executor's live workspace whose primary folder is the
// chat's current folder (the first live one of it when the chat has none),
// with its newest profile that passed the real-run verification. The
// chat's current workspace stays; the new task becomes the current task,
// so the messages after it go on with the same executor.
func otherExecutorTaskTx(ctx context.Context, tx *sql.Tx, eventID int64, in MessageInput, chat chatState, now int64) (Intake, error, error) {
	refused := Intake{Result: ResultRefused, Executor: in.Executor, WorkspaceID: chat.workspaceID}
	var wsID sql.NullInt64
	var err error
	if chat.workspaceID == 0 {
		err = tx.QueryRowContext(ctx, `SELECT `+firstWorkspaceOf("?"), string(in.Executor)).Scan(&wsID)
	} else {
		var name, path sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT w.name, `+primaryPath+` FROM workspace w WHERE w.id=?`, chat.workspaceID).
			Scan(&name, &path); err != nil {
			return Intake{}, nil, notFound(err)
		}
		refused.Folder = name.String
		err = tx.QueryRowContext(ctx, `SELECT MIN(w.id) FROM workspace w WHERE w.removed_at IS NULL AND w.executor=?
			AND `+primaryPath+` = ?`, string(in.Executor), path.String).Scan(&wsID)
	}
	if err != nil {
		return Intake{}, nil, err
	}
	if !wsID.Valid {
		refused.Result = ResultRejected
		return refused, ErrNoWorkspaceFor, nil
	}
	ws, err := loadWorkspace(ctx, tx, wsID.Int64)
	if err != nil {
		return Intake{}, nil, err
	}
	var version int64
	var login string
	err = tx.QueryRowContext(ctx, `SELECT config_version, login_state FROM executor_profile
		WHERE executor=? AND git_run_check='passed' ORDER BY (login_state='passed') DESC, id DESC LIMIT 1`,
		string(in.Executor)).Scan(&version, &login)
	if errors.Is(err, sql.ErrNoRows) {
		return refused, ErrKindUnverified, nil
	}
	if err != nil {
		return Intake{}, nil, err
	}
	if login == "failed" {
		return refused, ErrExecutorLogin, nil
	}
	if chat.newTaskNext {
		if err := consumeNewTaskFlag(ctx, tx, in.BindingID, now); err != nil {
			return Intake{}, nil, err
		}
	}
	out, err := createTask(ctx, tx, taskSpec{bindingID: in.BindingID, ws: ws, exec: in.Executor, configVersion: version,
		source: sourceMessage, eventID: eventID, prompt: in.Prompt, attachments: in.Attachments, withRound: true}, now)
	out.Result, out.Executor = ResultCreated, in.Executor
	return out, nil, err
}

// consoleTaskTx opens a task the console's 对话 started, in the
// workspace the owner picked there (the chat's current one when none). A
// workspace of another executor than the line's runs with that executor's
// newest profile that passed the real-run check.
func consoleTaskTx(ctx context.Context, tx *sql.Tx, eventID int64, in MessageInput, chat chatState, ln line, now int64) (Intake, error, error) {
	wsID := in.WorkspaceID
	if wsID == 0 {
		wsID = chat.workspaceID
	}
	if wsID == 0 {
		return Intake{Result: ResultRejected}, ErrNoWorkspace, nil
	}
	ws, err := loadWorkspace(ctx, tx, wsID)
	if err != nil {
		return Intake{}, nil, notFound(err)
	}
	if ws.removed {
		return Intake{Result: ResultRejected, WorkspaceID: ws.id}, ErrWorkspaceRemoved, nil
	}
	exec, version, err := verifiedExecutor(ctx, tx, ln.executorProfileID, ws.kind)
	if err == nil && ws.executor != "" && ws.executor != exec {
		var login string
		err = tx.QueryRowContext(ctx, `SELECT config_version, login_state FROM executor_profile
			WHERE executor=? AND git_run_check='passed' ORDER BY (login_state='passed') DESC, id DESC LIMIT 1`,
			string(ws.executor)).Scan(&version, &login)
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrKindUnverified
		} else if err == nil && login == "failed" {
			return Intake{Result: ResultRefused, Executor: ws.executor, WorkspaceID: ws.id}, ErrExecutorLogin, nil
		}
		exec = ws.executor
	}
	if errors.Is(err, ErrKindUnverified) {
		return Intake{Result: ResultRefused, WorkspaceID: ws.id, Executor: ws.executor}, err, nil
	}
	if err != nil {
		return Intake{}, nil, err
	}
	out, err := createTask(ctx, tx, taskSpec{bindingID: in.BindingID, ws: ws, exec: exec, configVersion: version,
		source: sourceMessage, eventID: eventID, prompt: in.Prompt, attachments: in.Attachments, withRound: true, keepCurrent: true}, now)
	out.Result, out.Executor = ResultCreated, exec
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
	out := Intake{TaskID: t.id, Number: t.number, WorkspaceID: t.workspaceID}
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
	if !in.Console {
		if _, err := tx.ExecContext(ctx, `UPDATE chat_state SET current_task_id=?, updated_at=? WHERE binding_id=?`,
			t.id, now, in.BindingID); err != nil {
			return Intake{}, nil, err
		}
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
	sessionID     string
	eventID       int64
	prompt        string
	attachments   string
	withRound     bool
	keepCurrent   bool // the chat's current task stays (a task the console started)
}

// consumeNewTaskFlag clears the "next message opens a new task" flag with a
// conditional update; only one message can consume it.
func consumeNewTaskFlag(ctx context.Context, tx *sql.Tx, bindingID, now int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE chat_state SET new_task_next=0, updated_at=? WHERE binding_id=? AND new_task_next=1`,
		now, bindingID)
	return affectedOne(res, err)
}

// createTask allocates the next number in the same transaction as the task
// insert and makes the task the chat's current task. Tasks have no branch
// of their own: they work on the workspace's checked-out branch.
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
	ref, err := modelRef(ctx, tx, spec.bindingID, spec.exec)
	if err != nil {
		return Intake{}, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO task (number, channel, binding_id, binding_version, executor,
		executor_config_version, workspace_id, source, session_id, last_activity_at, created_at, model_ref)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?)`,
		number, channel, spec.bindingID, bindingVersion, string(spec.exec), spec.configVersion, spec.ws.id, spec.source,
		spec.sessionID, now, now, ref)
	if err != nil {
		return Intake{}, err
	}
	taskID, _ := res.LastInsertId()
	out := Intake{TaskID: taskID, Number: number, WorkspaceID: spec.ws.id, NewTask: true}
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
	if !spec.keepCurrent {
		if _, err := tx.ExecContext(ctx, `UPDATE chat_state SET current_task_id=?, updated_at=? WHERE binding_id=?`,
			taskID, now, spec.bindingID); err != nil {
			return Intake{}, err
		}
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
	}
	return out, nil
}

// modelRef is the custom model a new task of the binding runs on: the
// model of the line's profile when the line is a custom model's, else the
// newest custom profile's (a task asked for with another word than the
// line's). "" for the CLIs.
func modelRef(ctx context.Context, tx *sql.Tx, bindingID int64, exec Executor) (string, error) {
	if exec != Custom {
		return "", nil
	}
	var ref string
	err := tx.QueryRowContext(ctx, `SELECT e.model FROM executor_profile e WHERE e.executor='custom'
		ORDER BY EXISTS (SELECT 1 FROM setup_profile p WHERE p.binding_id=? AND p.effective=1 AND p.executor_profile_id=e.id) DESC,
		e.id DESC LIMIT 1`, bindingID).Scan(&ref)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return ref, err
}
