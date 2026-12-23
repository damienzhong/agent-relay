package idesessions

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"

	"agentrelay/internal/task"
)

// The console's 对话 lists the owner's Kiro IDE sessions next to the
// conversations (需求第 80 条): one opens read only, and the first message
// sent from the console takes it over the way /use does.

// maxConsoleSessions is how many IDE sessions the console lists.
const maxConsoleSessions = 40

// ConsoleSession is a Kiro IDE session the console lists: one in a live
// Kiro workspace that no task runs in yet.
type ConsoleSession struct {
	ID          string
	Title       string
	WorkspaceID int64
	Workspace   string
	Updated     time.Time
	IDEOpen     bool // open in a Kiro IDE window
}

// ConsoleSessions lists the owner's Kiro IDE sessions in the folders of the
// Kiro workspaces, newest first, leaving out those a task already runs
// in or was taken over from (they are conversations of their own).
func (s *Service) ConsoleSessions(ctx context.Context) ([]ConsoleSession, error) {
	live, err := s.store.Workspaces(ctx, task.Kiro)
	if err != nil || len(live) == 0 {
		return nil, err
	}
	tasks, err := s.taskSessions(ctx)
	if err != nil {
		return nil, err
	}
	imported, err := s.importedSessions(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.owner.All()
	if err != nil {
		return nil, err
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Updated.After(all[j].Updated) })
	open := s.ideOpen(ctx, live)
	var out []ConsoleSession
	for _, ks := range all {
		if ks.Step {
			continue
		}
		if _, ok := tasks[ks.ID]; ok {
			continue
		}
		if imported[ks.ID] != 0 {
			continue
		}
		w, ok := matchWorkspace(live, ks.WorkspacePaths)
		if !ok {
			continue
		}
		out = append(out, ConsoleSession{ID: ks.ID, Title: displayTitle(ks.Title, ks.ID), WorkspaceID: w.ID, Workspace: w.Name,
			Updated: ks.Updated, IDEOpen: open[ks.ID]})
		if len(out) == maxConsoleSessions {
			break
		}
	}
	return out, nil
}

// importedSessions maps the sessions taken over to their newest task.
func (s *Service) importedSessions(ctx context.Context) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source_session_id, MAX(task_id) FROM session_import GROUP BY source_session_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var t int64
		if err := rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}

// maxConsoleTurns is how many of a session's last exchanges the console
// shows before it is taken over.
const maxConsoleTurns = 30

// ConsoleTurns reads a Kiro IDE session's last exchanges (the owner's
// text and the assistant's answers, without tool calls), read only.
func (s *Service) ConsoleTurns(_ context.Context, id string) (ConsoleSession, []Turn, error) {
	ks, err := s.owner.Find(id)
	if err != nil {
		return ConsoleSession{}, nil, err
	}
	turns, err := ks.LastTurns(maxConsoleTurns)
	return ConsoleSession{ID: ks.ID, Title: displayTitle(ks.Title, ks.ID), Updated: ks.Updated}, turns, err
}

// ConsoleUse takes a Kiro IDE session over for the console (as /use):
// the task it becomes, or the task that already runs in it. text says why
// nothing was taken over (folder not added, intake paused…).
func (s *Service) ConsoleUse(ctx context.Context, bindingID int64, id, dedupKey string) (taskID int64, text string, err error) {
	tasks, err := s.taskSessions(ctx)
	if err != nil {
		return 0, "", err
	}
	if ts, found := tasks[id]; found {
		return ts.taskID, "", nil
	}
	imported, err := s.importedSessions(ctx)
	if err != nil {
		return 0, "", err
	}
	if t := imported[id]; t != 0 {
		return t, "", nil
	}
	ks, err := s.owner.Find(id)
	if errors.Is(err, ErrNoSession) {
		return 0, textGone, nil
	}
	if err != nil {
		return 0, "", err
	}
	res, err := s.importKiro(ctx, bindingID, ks, task.Kiro, dedupKey)
	if err != nil {
		return 0, "", err
	}
	if res.reply != "" {
		return 0, res.reply, nil
	}
	if res.out.TaskID == 0 && res.duplicate {
		var t sql.NullInt64
		_ = s.db.QueryRowContext(ctx, `SELECT MAX(task_id) FROM session_import WHERE source_session_id = ?`, id).Scan(&t)
		return t.Int64, "", nil
	}
	return res.out.TaskID, "", nil
}
