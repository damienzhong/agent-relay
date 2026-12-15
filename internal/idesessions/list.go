package idesessions

import (
	"context"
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
}

// List implements scheduler.Sessions: the latest sessions in the folders
// of the workspaces of the chat's executor (Kiro: Kiro's own records; Codex:
// app-server's thread/list), numbered in the chat's /list cache.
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
	var items []listed
	var open bool
	switch exec {
	case task.Kiro:
		items, open, err = s.kiroList(ctx, live)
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
		return note("Claude Code 在电脑上的会话暂时不能在手机上接着做；直接发消息开一件新的事。")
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
	if exec == task.Kiro && s.cfg.KiroIDE != "" {
		if open {
			out.Note = textIDEOpen
		} else {
			out.Note = textIDENoneOpen
		}
	}
	if len(items) == 0 {
		out.Text = "已添加的工作区里还没有 " + name + " 会话。"
		return out, nil
	}
	var b strings.Builder
	if open {
		fmt.Fprintf(&b, "电脑上 %s 开着的会话（和 IDE 里的 Active Sessions 一样）：\n", name)
	} else {
		if out.Note != "" {
			b.WriteString(out.Note + "。\n")
		}
		fmt.Fprintf(&b, "最近的 %s 会话：\n", name)
	}
	for i, it := range items {
		when := s.when(it.updated)
		fmt.Fprintf(&b, "%d. %s · %s · %s\n", i+1, it.workspace, it.title, when)
		out.Items = append(out.Items, scheduler.SessionItem{N: i + 1, ID: it.id, Title: it.title, Workspace: it.workspace, When: when})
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

// What /list says about Kiro IDE's windows.
const (
	textIDEOpen     = "和电脑上 Kiro IDE 的 Active Sessions 一样"
	textIDENoneOpen = "电脑上的 Kiro IDE 里没有开着这些工作区的会话，下面是最近用过的"
)

// kiroList reads the owner's Kiro sessions whose workspacePaths contain
// the real path of a folder of a Kiro workspace. When Kiro IDE has some of
// them open (its Active Sessions), those, as the IDE orders them
// (lastModifiedAt, newest first) and titles them (open is true); else the
// newest (messages.jsonl's time, else session.json's), without workflow
// steps, which the IDE does not list either.
func (s *Service) kiroList(ctx context.Context, live []task.WorkspaceInfo) (items []listed, open bool, err error) {
	all, err := s.owner.All()
	if err != nil {
		return nil, false, err
	}
	if items := s.ideOpenList(ctx, live, all); len(items) > 0 {
		return items, true, nil
	}
	var out []listed
	for _, ks := range all {
		if ks.Step {
			continue
		}
		w, ok := matchWorkspace(live, ks.WorkspacePaths)
		if !ok {
			continue
		}
		out = append(out, listed{id: ks.ID, title: displayTitle(ks.Title, ks.ID), workspace: w.Name, updated: ks.Updated})
		if len(out) == maxList {
			break // All is sorted newest first
		}
	}
	return out, false, nil
}

// ideOpenList is the sessions of all open in a Kiro IDE window of a
// workspace of live, as kiroList shows them.
func (s *Service) ideOpenList(ctx context.Context, live []task.WorkspaceInfo, all []KiroSession) []listed {
	titles := map[string]string{}
	for _, win := range s.ideWindows(ctx, live) {
		for _, id := range win.ids {
			if _, ok := titles[id]; !ok {
				titles[id] = win.titles[id]
			}
		}
	}
	if len(titles) == 0 {
		return nil
	}
	var open []KiroSession
	seen := map[string]bool{}
	for _, ks := range all {
		if _, ok := titles[ks.ID]; !ok || seen[ks.ID] || ks.Step {
			continue
		}
		if _, ok := matchWorkspace(live, ks.WorkspacePaths); !ok {
			continue
		}
		seen[ks.ID] = true
		open = append(open, ks)
	}
	sort.SliceStable(open, func(i, j int) bool { return open[i].Modified.After(open[j].Modified) })
	var out []listed
	for _, ks := range open {
		w, _ := matchWorkspace(live, ks.WorkspacePaths)
		title := titles[ks.ID]
		if strings.TrimSpace(title) == "" {
			title = ks.Title
		}
		out = append(out, listed{id: ks.ID, title: displayTitle(title, ks.ID), workspace: w.Name, updated: ks.Modified})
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
