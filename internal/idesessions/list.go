package idesessions

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// maxList is how many sessions /list shows (R9.1).
const maxList = 10

// listed is one line of /list.
type listed struct {
	id        string
	title     string // display title
	workspace string // the workspace's name
	cwd       string // Codex: the thread's working directory
	updated   time.Time
	ideOpen   bool // Kiro: open in a Kiro IDE window (its Active Sessions)
}

// List implements scheduler.Sessions: the latest sessions in the folders
// of the workspaces of the chat's executor (Kiro: Kiro's own records; Codex:
// app-server's thread/list), wherever they were started, numbered in the
// chat's /list cache. Each says whether it is the chat's current task's
// (当前), open in Kiro IDE (IDE 开着) and started from a chat (Lark, 钉钉).
func (s *Service) List(ctx context.Context, chat scheduler.Chat) (scheduler.SessionList, error) {
	note := func(text string) (scheduler.SessionList, error) { return scheduler.SessionList{Text: text}, nil }
	exec, err := s.lineExecutor(ctx, chat.BindingID)
	if err != nil {
		return scheduler.SessionList{}, err
	}
	if exec == "" {
		return note(textNoLine)
	}
	live, err := s.store.Workspaces(ctx, exec)
	if err != nil {
		return scheduler.SessionList{}, err
	}
	if len(live) == 0 {
		return note("还没有添加工作区，先在引导页添加。")
	}
	tasks, err := s.taskSessions(ctx)
	if err != nil {
		return scheduler.SessionList{}, err
	}
	var items []listed
	switch exec {
	case task.Kiro:
		items, err = s.kiroList(ctx, live, tasks)
	case task.Codex:
		if s.cfg.Codex == nil {
			return note("这台 Mac 上现在列不出 Codex 会话。")
		}
		items, err = s.codexList(ctx, live)
		if err != nil {
			s.logf("idesessions: codex thread/list: %v", err)
			return note("现在列不出 Codex 会话，稍后再试一次。")
		}
	case task.Claude:
		return note("Claude Code 在电脑上的会话暂时不能在手机上接着做；直接发消息开一个新任务。")
	default:
		return note(textNoLine)
	}
	if err != nil {
		return scheduler.SessionList{}, err
	}
	if len(items) > maxList {
		items = items[:maxList]
	}
	cache := listCache{Executor: exec}
	for i, it := range items {
		cache.Items = append(cache.Items, cacheItem{N: i + 1, ID: it.id, Title: it.title, Cwd: it.cwd})
	}
	if err := s.saveCache(ctx, chat.BindingID, cache); err != nil {
		return scheduler.SessionList{}, err
	}
	name := executorNames[exec]
	out := scheduler.SessionList{Executor: name}
	if len(items) == 0 {
		out.Text = "已添加的工作区里还没有 " + name + " 会话。"
		return out, nil
	}
	current := s.currentSessions(ctx, chat.BindingID)
	var b strings.Builder
	fmt.Fprintf(&b, "最近的 %s 会话：\n", name)
	for i, it := range items {
		item := scheduler.SessionItem{N: i + 1, ID: it.id, Title: it.title, Workspace: it.workspace, When: s.when(it.updated),
			Current: current[it.id], IDEOpen: it.ideOpen, From: tasks[it.id].from()}
		fmt.Fprintf(&b, "%d. %s · %s · %s\n", i+1, it.workspace, it.title, strings.Join(append([]string{item.When}, item.Marks()...), " · "))
		out.Items = append(out.Items, item)
	}
	b.WriteString("发 /use 编号 接手一个会话，在同一个文件夹里接着做，原来的会话记录不会被改动。")
	out.Text = b.String()
	return out, nil
}

// when formats an update time for the list.
func (s *Service) when(t time.Time) string {
	t, now := t.In(s.loc), s.now().In(s.loc)
	switch {
	case sameDay(t, now):
		return "今天 " + t.Format("15:04")
	case sameDay(t, now.AddDate(0, 0, -1)):
		return "昨天 " + t.Format("15:04")
	case t.Year() == now.Year():
		return t.Format("01-02 15:04")
	}
	return t.Format("2006-01-02")
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

// kiroList reads the owner's Kiro sessions whose workspacePaths contain
// the real path of a folder of a Kiro workspace, and the sessions of tasks
// in AgentRelay's own KIRO_HOME (严格模式 runs there), newest first
// (messages.jsonl's time, else session.json's). Workflow steps are left
// out, as Kiro IDE lists them under their workflow, not as sessions.
func (s *Service) kiroList(ctx context.Context, live []task.WorkspaceInfo, tasks map[string]taskSession) ([]listed, error) {
	all, err := s.owner.All()
	if err != nil {
		return nil, err
	}
	own, err := s.own.All()
	if err != nil {
		s.logf("idesessions: AgentRelay's Kiro sessions: %v", err)
	}
	for _, ks := range own {
		if _, ok := tasks[ks.ID]; ok {
			all = append(all, ks)
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Updated.After(all[j].Updated) })
	open := s.ideOpen(ctx, live)
	var out []listed
	seen := map[string]bool{}
	for _, ks := range all {
		if ks.Step || seen[ks.ID] {
			continue
		}
		w, ok := matchWorkspace(live, ks.WorkspacePaths)
		if !ok {
			continue
		}
		seen[ks.ID] = true
		out = append(out, listed{id: ks.ID, title: displayTitle(ks.Title, ks.ID), workspace: w.Name, updated: ks.Updated, ideOpen: open[ks.ID]})
		if len(out) == maxList {
			break
		}
	}
	return out, nil
}

// taskSession is the newest task that runs in a session.
type taskSession struct {
	taskID, number, bindingID int64
	channel, source           string
}

// from is where the session was started: the chat of a task made from a
// message, "" for an IDE session (also one taken over).
func (t taskSession) from() string {
	if t.source != "message" {
		return ""
	}
	return channelNames[t.channel]
}

// channelNames are the chats' names in /list.
var channelNames = map[string]string{"lark": "Lark", "dingtalk": "钉钉"}

// taskSessions maps sessions to the newest task that runs in them.
func (s *Service) taskSessions(ctx context.Context) (map[string]taskSession, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, id, number, binding_id, channel, source FROM task
		WHERE session_id IS NOT NULL AND session_id <> '' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]taskSession{}
	for rows.Next() {
		var id string
		var t taskSession
		if err := rows.Scan(&id, &t.taskID, &t.number, &t.bindingID, &t.channel, &t.source); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}

// currentSessions are the sessions of the chat's current task: its own
// and the one it was taken over from.
func (s *Service) currentSessions(ctx context.Context, bindingID int64) map[string]bool {
	out := map[string]bool{}
	var own, source sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT t.session_id, si.source_session_id FROM chat_state c JOIN task t ON t.id = c.current_task_id
		LEFT JOIN session_import si ON si.task_id = t.id WHERE c.binding_id = ?`, bindingID).Scan(&own, &source)
	if err != nil {
		return out
	}
	for _, v := range []sql.NullString{own, source} {
		if v.String != "" {
			out[v.String] = true
		}
	}
	return out
}

// codexList asks app-server for the threads in the folders of the Codex
// workspaces. The title is the thread's name, else the start of its
// preview.
func (s *Service) codexList(ctx context.Context, live []task.WorkspaceInfo) ([]listed, error) {
	cwds := make([]string, 0, len(live))
	for _, w := range live {
		for _, f := range w.Folders {
			cwds = append(cwds, f.RealPath)
		}
	}
	threads, err := s.cfg.Codex.List(ctx, cwds)
	if err != nil {
		return nil, err
	}
	var out []listed
	for _, t := range threads {
		w, ok := matchWorkspace(live, []string{filepath.Clean(t.Cwd)})
		if !ok {
			continue
		}
		title := t.Name
		if strings.TrimSpace(title) == "" {
			title = t.Preview
		}
		out = append(out, listed{id: t.ID, title: displayTitle(title, t.ID), workspace: w.Name, cwd: t.Cwd, updated: t.Updated})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].updated.After(out[j].updated) })
	return out, nil
}
