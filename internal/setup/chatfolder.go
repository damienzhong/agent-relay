package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// FolderForChat is 「/ws 项目名」 for a project that is not a workspace yet
// (「默认在这里干活，在 Lark 里能换」): query is a full path ("/…" or "~/…")
// or a project name, matched (ignoring case) against the folders the AI
// helper was used in lately and the projects next to the workspaces and
// inside those folders. The one folder found is checked like on the first
// screen and added as a workspace of exec; its ID is returned. A name that
// matches no folder or several says so.
func (s *Service) FolderForChat(ctx context.Context, exec, query string) (int64, error) {
	query = strings.TrimSpace(query)
	if !validExecutor(exec) || query == "" {
		return 0, ErrWorkspace{"没有这个项目"}
	}
	var path string
	switch {
	case strings.HasPrefix(query, "~/"):
		path = filepath.Join(s.cfg.Home, query[2:])
	case filepath.IsAbs(query):
		path = query
	default:
		var found []string
		seen := map[string]bool{}
		for _, r := range s.chatCandidates(ctx, exec) {
			if strings.EqualFold(r.Name, query) && !seen[r.Path] {
				seen[r.Path] = true
				found = append(found, r.Path)
			}
		}
		switch len(found) {
		case 0:
			return 0, ErrWorkspace{"没找到叫「" + query + "」的项目，可以发完整路径，例如 /ws ~/workspace/" + query}
		case 1:
			path = found[0]
		default:
			return 0, ErrWorkspace{"有 " + strconv.Itoa(len(found)) + " 个叫「" + query + "」的项目，发完整路径选一个，例如 /ws " + found[0]}
		}
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return 0, ErrWorkspace{"找不到 " + query}
	}
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return 0, ErrWorkspace{query + " 不是文件夹"}
	}
	if tooBroad(real, s.cfg.Home) {
		return 0, ErrWorkspace{"不能把整个主目录交给 AI，选一个具体的项目"}
	}
	ws, err := s.Workspaces(ctx, exec)
	if err != nil {
		return 0, err
	}
	for _, w := range ws {
		for _, f := range w.Folders {
			if f.Path == filepath.Clean(real) {
				return w.ID, nil
			}
		}
	}
	info, err := s.AnalyseFolder(ctx, real, exec, 0)
	if err != nil {
		return 0, ErrWorkspace{"打不开 " + query}
	}
	if f := withFixes(info.Result, "").Failure(); f != nil {
		msg := "这个文件夹没通过检查"
		if f.Fix != nil {
			msg = f.Fix.Title + "：" + f.Fix.Text
		}
		return 0, ErrWorkspace{msg}
	}
	name := info.Name
	for i := 2; info.Taken && i < 100; i++ {
		name = info.Name + "-" + strconv.Itoa(i)
		if info.Taken, err = nameTaken(ctx, s.db, exec, name, 0); err != nil {
			return 0, err
		}
	}
	id, err := s.AddFolder(ctx, info, name, "")
	var we ErrWorkspace
	if errors.As(err, &we) && we.Reason == "请选一个默认分支" {
		return 0, ErrWorkspace{"这个 git 仓库看不出默认分支，在电脑上的控制台「连接」里添加它"}
	}
	if err == nil {
		s.logf("workspace %q added from the chat", name)
	}
	return id, err
}

// chatCandidates are the folders a project name is looked for in: the
// recent folders of exec, the folders inside them and next to them, and
// the folders next to each workspace folder.
func (s *Service) chatCandidates(ctx context.Context, exec string) []Recent {
	_, recent, _ := s.envDetections()
	out := append([]Recent(nil), recent[exec]...)
	parents := map[string]bool{}
	for _, r := range recent[exec] {
		parents[r.Path] = true
		parents[filepath.Dir(r.Path)] = true
	}
	if ws, err := s.Workspaces(ctx, exec); err == nil {
		for _, w := range ws {
			for _, f := range w.Folders {
				parents[filepath.Dir(f.Path)] = true
			}
		}
	}
	for p := range parents {
		if !tooBroad(p, s.cfg.Home) {
			out = append(out, subfolders(p)...)
		}
	}
	return out
}

// subfolders are the folders directly inside dir, hidden ones left out.
func subfolders(dir string) []Recent {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Recent
	for _, e := range ents {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, Recent{Path: filepath.Join(dir, e.Name()), Name: e.Name(), Source: "child"})
		}
	}
	return out
}
