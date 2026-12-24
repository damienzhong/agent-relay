package idesessions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// sourceSessionImport is task.source of an imported session.
const sourceSessionImport = "session_import"

// summaryTurns is how many of the original's last turns a new session
// gets when the copy cannot be continued (design: 3).
const summaryTurns = 3

// Bounds of that summary (runes): each text, and all of it.
const (
	maxSummaryPart = 2000
	maxSummary     = 6000
)

// imported is the outcome of an import.
type imported struct {
	out       task.Intake
	duplicate bool   // the event was handled before; nothing to say
	reply     string // set when no task was made: what to tell the owner
	title     string
}

// Use implements scheduler.Sessions: /use <n> (or a /list card's 接着做,
// by session ID) takes over that session of the chat's last /list as a new
// task (task.Store.ImportSession with the event's dedup key), once its
// folder is an added workspace. A button tap on the session the chat's
// current task was imported from takes nothing over (R9.2: a second tap);
// /use <n> on it imports it again.
func (s *Service) Use(ctx context.Context, chat scheduler.Chat, pick scheduler.SessionPick, dedupKey string) (string, error) {
	cache, ok, err := s.loadCache(ctx, chat.BindingID)
	if err != nil {
		return "", err
	}
	var item cacheItem
	found := false
	for _, it := range cache.Items {
		if pick.ID != "" && it.ID == pick.ID || pick.ID == "" && it.N == pick.N {
			item, found = it, true
		}
	}
	switch {
	case !ok && pick.ID != "", !found && pick.ID != "":
		return s.once(ctx, dedupKey, textStaleList)
	case !ok:
		return s.once(ctx, dedupKey, textNoList)
	case !found:
		return s.once(ctx, dedupKey, textNotInList(pick.N))
	}
	exec, err := s.lineExecutor(ctx, chat.BindingID)
	switch {
	case err != nil:
		return "", err
	case exec == "":
		return s.once(ctx, dedupKey, textNoLine)
	case exec != cache.Executor:
		return s.once(ctx, dedupKey, textRelist)
	}
	// A session a task of this chat started (from a message): that task
	// becomes the current one again, nothing is taken over.
	if text, ok, err := s.backToTask(ctx, chat.BindingID, exec, item, dedupKey); err != nil || ok {
		return text, err
	}
	if pick.ID != "" {
		number, err := s.currentImport(ctx, chat.BindingID, item.ID)
		if err != nil {
			return "", err
		}
		if number != 0 {
			return s.once(ctx, dedupKey, s.withRecap(ctx, exec, item.ID,
				fmt.Sprintf("已经接手过「%s」了，就是 #%d。", item.Title, number), "发消息接着做。"))
		}
	}
	var res imported
	switch exec {
	case task.Kiro:
		ks, err := s.owner.Find(item.ID)
		if errors.Is(err, ErrNoSession) {
			return s.once(ctx, dedupKey, textGone)
		}
		if err != nil {
			return "", err
		}
		res, err = s.importKiro(ctx, chat.BindingID, ks, exec, dedupKey)
		if err != nil {
			return "", err
		}
	case task.Codex:
		res, err = s.importCodex(ctx, chat.BindingID, item, dedupKey)
		if err != nil {
			return "", err
		}
	default:
		return s.once(ctx, dedupKey, textNoLine)
	}
	switch {
	case res.duplicate:
		return "", nil
	case res.reply != "":
		return res.reply, nil
	}
	return s.withRecap(ctx, exec, item.ID, fmt.Sprintf("已接手「%s」，#%d。", res.title, res.out.Number), "发消息接着做。"), nil
}

// backToTask makes the task of this chat that started session item (from
// a message) the current task; ok is false when there is none.
func (s *Service) backToTask(ctx context.Context, bindingID int64, exec task.Executor, item cacheItem, dedupKey string) (string, bool, error) {
	tasks, err := s.taskSessions(ctx)
	if err != nil {
		return "", false, err
	}
	t, found := tasks[item.ID]
	if !found || t.bindingID != bindingID || t.source != "message" {
		return "", false, nil
	}
	if s.currentSessions(ctx, bindingID)[item.ID] {
		text, err := s.once(ctx, dedupKey, s.withRecap(ctx, exec, item.ID,
			fmt.Sprintf("现在用的就是「%s」，#%d。", item.Title, t.number), "发消息接着做。"))
		return text, true, err
	}
	res, err := s.store.SetCurrentTask(ctx, task.CommandInput{DedupKey: dedupKey, BindingID: bindingID}, t.taskID)
	switch {
	case errors.Is(err, task.ErrNotFound): // checked above: not this chat's
		return textStaleList, true, nil
	case err != nil:
		return "", false, err
	case res.Duplicate:
		return "", true, nil
	}
	return s.withRecap(ctx, exec, item.ID, fmt.Sprintf("已换回 #%d「%s」。", t.number, item.Title), "发消息接着做。"), true, nil
}

// FromNotice implements scheduler.Sessions: a reply to an IDE push takes
// over its Kiro session like /use; the scheduler then submits the reply as
// the new task's first round. On a Codex line the session cannot be
// resumed, so the first round starts a new session with its last turns.
func (s *Service) FromNotice(ctx context.Context, chat scheduler.Chat, session, dedupKey string) (int64, string, error) {
	ks, err := s.owner.Find(session)
	if errors.Is(err, ErrNoSession) {
		text, err := s.once(ctx, dedupKey, textNoNoticeGone)
		return 0, text, err
	}
	if err != nil {
		return 0, "", err
	}
	exec, err := s.lineExecutor(ctx, chat.BindingID)
	if err != nil {
		return 0, "", err
	}
	if exec == "" {
		text, err := s.once(ctx, dedupKey, textNoLine)
		return 0, text, err
	}
	res, err := s.importKiro(ctx, chat.BindingID, ks, exec, dedupKey)
	switch {
	case err != nil:
		return 0, "", err
	case res.duplicate:
		// The task (if the first delivery made one) gets the message; its
		// own dedup key keeps that to one round.
		return res.out.TaskID, "", nil
	case res.reply != "":
		return 0, res.reply, nil
	}
	return res.out.TaskID, fmt.Sprintf("已接手「%s」，#%d。", res.title, res.out.Number), nil
}

// currentImport is the number of the chat's current task when it was
// imported from session id, else 0.
func (s *Service) currentImport(ctx context.Context, bindingID int64, id string) (int64, error) {
	var number int64
	err := s.db.QueryRowContext(ctx, `SELECT t.number FROM chat_state c JOIN task t ON t.id = c.current_task_id
		JOIN session_import si ON si.task_id = t.id WHERE c.binding_id = ? AND si.source_session_id = ?`, bindingID, id).Scan(&number)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return number, err
}

// Resume implements scheduler.Sessions: an IDE push's 在手机上接着做 takes
// its session over like FromNotice, without a first round, unless the
// chat's current task already came from it.
func (s *Service) Resume(ctx context.Context, chat scheduler.Chat, session, dedupKey string) (string, error) {
	number, err := s.currentImport(ctx, chat.BindingID, session)
	if err != nil {
		return "", err
	}
	if number != 0 {
		title := session
		if ks, err := s.owner.Find(session); err == nil {
			title = displayTitle(ks.Title, ks.ID)
		}
		return s.once(ctx, dedupKey, s.withRecap(ctx, task.Kiro, session,
			fmt.Sprintf("已经接手过「%s」了，就是 #%d。", title, number), "发消息接着做。"))
	}
	taskID, text, err := s.FromNotice(ctx, chat, session, dedupKey)
	if err != nil || text == "" || taskID == 0 {
		return text, err
	}
	// IDE pushes are Kiro sessions, also on a Codex line.
	return s.withRecap(ctx, task.Kiro, session, text, "发消息接着做。"), nil
}

// once answers an event that makes no task, unless it was answered before.
func (s *Service) once(ctx context.Context, dedupKey, text string) (string, error) {
	dup, err := s.store.ClaimEvent(ctx, dedupKey, "command", task.ResultRejected)
	if err != nil || dup {
		return "", err
	}
	return text, nil
}

// importKiro imports Kiro session ks for a line on exec. On a Kiro line the
// session directory is copied first into a staging directory, and once
// the task has its number moved to KIRO_HOME/sessions/<hash of the
// workspace's real path>/<ID> (P35), where kiro-cli running in the
// workspace finds it. It is not copied, and the first round starts a new
// session, when the copy fails, when exec is not Kiro, or when AgentRelay's
// KIRO_HOME already has a session with that ID (an earlier import): two
// copies with one ID would leave it to Kiro which one --resume-id finds.
func (s *Service) importKiro(ctx context.Context, bindingID int64, ks KiroSession, exec task.Executor, dedupKey string) (imported, error) {
	w, ok, err := s.liveWorkspace(ctx, exec, ks.WorkspacePaths)
	if err != nil {
		return imported{}, err
	}
	if !ok {
		first := ks.Dir
		if len(ks.WorkspacePaths) > 0 {
			first = ks.WorkspacePaths[0]
		}
		text, err := s.once(ctx, dedupKey, textAddFirst(first))
		return imported{reply: text, duplicate: text == ""}, err
	}
	paused, err := s.intakePaused(ctx)
	if err != nil {
		return imported{}, err
	}
	var staged, copied string
	inPlace := !paused && exec == task.Kiro && s.cfg.Settings != nil && s.cfg.Settings().Shared &&
		filepath.Base(filepath.Dir(ks.Dir)) == HashDir(w.RealPath)
	if inPlace {
		// The runs share the owner's sessions: kiro-cli continues the IDE's
		// own session (the executor frees it from the IDE first), and the
		// IDE shows what the phone did.
		copied = ks.ID
	}
	if !paused && exec == task.Kiro && !inPlace {
		s.importMu.Lock()
		defer s.importMu.Unlock()
		switch {
		case s.own.Has(ks.ID):
			s.logf("idesessions: session copied before; the first round starts a new session")
		default:
			if staged, err = s.stage(ks); err != nil {
				s.logf("idesessions: copy of a Kiro session: %v", err)
				staged = ""
			} else {
				copied = ks.ID
			}
		}
	}
	out, refused := s.store.ImportSession(ctx, task.ImportInput{DedupKey: dedupKey, BindingID: bindingID, WorkspaceID: w.ID,
		SourceSessionID: ks.ID, CopiedSessionID: copied})
	res := imported{out: out, title: displayTitle(ks.Title, ks.ID)}
	if staged != "" && (refused != nil || out.Duplicate || !out.NewTask) {
		os.RemoveAll(staged)
		staged = ""
	}
	switch {
	case out.Duplicate:
		res.duplicate = true
		return res, nil
	case refused != nil && isRefusal(refused):
		res.reply = s.refusal(ctx, refused, out, exec)
		return res, nil
	case refused != nil:
		return imported{}, refused
	}
	if staged != "" {
		if err := s.place(ctx, out.TaskID, ks.ID, staged); err != nil {
			// The task cannot resume a copy it does not have: start anew.
			s.logf("idesessions: place the copy of #%d: %v", out.Number, err)
			if err := s.store.SetSession(ctx, out.TaskID, ""); err != nil {
				return imported{}, err
			}
		}
	}
	return res, nil
}

func isRefusal(err error) bool {
	for _, e := range []error{task.ErrIntakePaused, task.ErrLinePaused, task.ErrKindUnverified, task.ErrWorkspaceRemoved, task.ErrNotFound} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// stage copies ks into a new staging directory and returns it; the copy is
// <dir>/<ID>.
func (s *Service) stage(ks KiroSession) (string, error) {
	if err := os.MkdirAll(s.stagingRoot(), 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(s.stagingRoot(), "kiro-")
	if err != nil {
		return "", err
	}
	if err := copyTree(ks.Dir, filepath.Join(dir, ks.ID)); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

// place moves a staged copy to KIRO_HOME/sessions/<hash of the task's
// workspace>/<ID>.
func (s *Service) place(ctx context.Context, taskID int64, id, staged string) error {
	defer os.RemoveAll(staged)
	t, err := s.store.Task(ctx, taskID)
	if err != nil {
		return err
	}
	w, err := s.store.Workspace(ctx, t.WorkspaceID)
	if err != nil {
		return err
	}
	dir := filepath.Join(s.own.Root, HashDir(w.RealPath)) // the primary folder: kiro-cli's working directory
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Rename(filepath.Join(staged, id), filepath.Join(dir, id))
}

// importCodex imports thread item for a Codex line: thread/fork copies it
// (P37) before the task exists; a fork that ends up with no task is
// deleted again. When the fork fails the first round starts a new thread.
func (s *Service) importCodex(ctx context.Context, bindingID int64, item cacheItem, dedupKey string) (imported, error) {
	w, ok, err := s.liveWorkspace(ctx, task.Codex, []string{item.Cwd})
	if err != nil {
		return imported{}, err
	}
	if !ok {
		text, err := s.once(ctx, dedupKey, textAddFirst(item.Cwd))
		return imported{reply: text, duplicate: text == ""}, err
	}
	paused, err := s.intakePaused(ctx)
	if err != nil {
		return imported{}, err
	}
	var fork string
	if !paused && s.cfg.Codex != nil {
		if err := os.MkdirAll(s.importDir(), 0o700); err != nil {
			return imported{}, err
		}
		if fork, err = s.cfg.Codex.Fork(ctx, item.ID, s.importDir()); err != nil {
			s.logf("idesessions: codex thread/fork: %v", err)
			fork = ""
		}
	}
	out, refused := s.store.ImportSession(ctx, task.ImportInput{DedupKey: dedupKey, BindingID: bindingID, WorkspaceID: w.ID,
		SourceSessionID: item.ID, CopiedSessionID: fork})
	if fork != "" && (refused != nil || out.Duplicate || !out.NewTask) {
		if err := s.cfg.Codex.Delete(context.WithoutCancel(ctx), fork); err != nil {
			s.logf("idesessions: codex thread/delete of an unused fork: %v", err)
		}
	}
	res := imported{out: out, title: item.Title}
	switch {
	case out.Duplicate:
		res.duplicate = true
	case refused != nil && isRefusal(refused):
		res.reply = s.refusal(ctx, refused, out, task.Codex)
	case refused != nil:
		return imported{}, refused
	}
	return res, nil
}

// Prompt implements scheduler.SessionPrompts. When the first round of an
// imported session's task has no session to resume (the copy or fork
// failed, or the executor could not resume it and the scheduler started
// over), the original's last turns go first, and the card says so. The
// round works in the same workspace as the original session.
func (s *Service) Prompt(ctx context.Context, info task.RunInfo, _, prompt string) (string, []string) {
	if info.Task.Source != sourceSessionImport || info.RoundSeq != 1 || info.Kind == task.RunKindApprovalContinue ||
		info.Task.SessionID != "" {
		return prompt, nil
	}
	turns, err := s.sourceTurns(ctx, info.Task.ID)
	if err != nil {
		s.logf("idesessions: last turns for #%d: %v", info.Task.Number, err)
	}
	if len(turns) == 0 {
		return prompt, []string{scheduler.NoteResumeLost}
	}
	return summaryText(turns) + "\n\n" + prompt, []string{scheduler.NoteSessionSummary}
}

// sourceTurns reads the last turns of the session task taskID was
// imported from: a Kiro session when the owner's records have it (IDE
// pushes are Kiro sessions even on a Codex line), else a Codex thread.
func (s *Service) sourceTurns(ctx context.Context, taskID int64) ([]Turn, error) {
	var source string
	err := s.db.QueryRowContext(ctx, `SELECT source_session_id FROM session_import WHERE task_id=?`, taskID).Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if ks, err := s.owner.Find(source); err == nil {
		return ks.LastTurns(summaryTurns)
	}
	if s.cfg.Codex == nil {
		return nil, nil
	}
	return s.cfg.Codex.Turns(ctx, source, summaryTurns)
}

// summaryText puts turns into the prompt, oldest dropped first beyond
// maxSummary.
func summaryText(turns []Turn) string {
	var parts []string
	for _, t := range turns {
		var b strings.Builder
		if t.User != "" {
			b.WriteString("【用户】" + clip(t.User))
		}
		if t.Assistant != "" {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString("【助手】" + clip(t.Assistant))
		}
		parts = append(parts, b.String())
	}
	total := 0
	for _, p := range parts {
		total += utf8.RuneCountInString(p)
	}
	for len(parts) > 1 && total > maxSummary {
		total -= utf8.RuneCountInString(parts[0])
		parts = parts[1:]
	}
	return "原会话没法直接续上，下面是原会话最后几轮的对话（只有文字，不含工具输出），接着它做：\n" + strings.Join(parts, "\n\n")
}

func clip(s string) string {
	if utf8.RuneCountInString(s) <= maxSummaryPart {
		return s
	}
	return string([]rune(s)[:maxSummaryPart]) + "…"
}

// TaskCleaned is scheduler.TaskCleaner (design「附件」收件目录清理): when
// task taskID has been idle for 7 days, the Codex fork /use made for it is
// deleted with thread/delete, because while a fork exists the owner cannot
// delete the original thread (P37), and forgotten, so the next daily
// cleanup has nothing left to do. Other tasks have nothing to clean here;
// Kiro copies are AgentRelay's own data in KIRO_HOME.
func (s *Service) TaskCleaned(ctx context.Context, taskID int64) error {
	var exec string
	var fork sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT executor, copied_session_id FROM session_import WHERE task_id=?`, taskID).Scan(&exec, &fork)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if task.Executor(exec) != task.Codex || !fork.Valid || fork.String == "" {
		return nil
	}
	if s.cfg.Codex == nil {
		return errors.New("idesessions: no Codex client to delete the fork with")
	}
	if err := s.cfg.Codex.Delete(ctx, fork.String); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE session_import SET copied_session_id=NULL WHERE task_id=?`, taskID)
	return err
}
