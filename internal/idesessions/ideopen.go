package idesessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"agentrelay/internal/task"

	_ "modernc.org/sqlite"
)

// Kiro IDE's 「Active Sessions」 (its session list's first section) are
// the sessions open as panels in a window: the window's workspace storage
// (Kiro/User/workspaceStorage/<hash>/, workspace.json {"folder": URI})
// keeps them in state.vscdb, table ItemTable, key kiro.kiroAgent, a JSON
// object whose sessionPanels.entries is [{id, title, location, source}].
// Sorted newest first by session.json's lastModifiedAt; workflow step
// sessions are never in its lists (_meta.kiro.workflow). Read from Kiro
// IDE 0.x's kiro.kiro-agent (session-manager's useSessionHistory and
// SessionPanelRegistry, listSessions' isWorkflowStepSession); none of it
// is documented, and what does not parse counts as no window.
const (
	ideStateFile = "state.vscdb"
	ideStateKey  = "kiro.kiroAgent"
)

// ideWindow is one Kiro IDE window's open session panels.
type ideWindow struct {
	folder string
	ids    []string
	titles map[string]string // the panel's title, as the IDE shows it
}

// ideWindows reads the windows whose folder is in a workspace of live;
// none when Kiro IDE's storage is not configured or not there.
func (s *Service) ideWindows(ctx context.Context, live []task.WorkspaceInfo) []ideWindow {
	root := s.cfg.KiroIDE
	if root == "" {
		return nil
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []ideWindow
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		folder := ideFolder(dir)
		if folder == "" {
			continue
		}
		if _, ok := matchWorkspace(live, []string{folder}); !ok {
			continue
		}
		w, err := readPanels(ctx, filepath.Join(dir, ideStateFile))
		if err != nil {
			s.logf("idesessions: Kiro IDE window state %s: %v", e.Name(), err)
			continue
		}
		w.folder = folder
		out = append(out, w)
	}
	return out
}

// ideFolder is the folder of a window's workspace.json, "" for none (a
// multi-root workspace file, an empty window).
func ideFolder(dir string) string {
	data, _, err := readRegular(filepath.Join(dir, "workspace.json"), 1<<16)
	if err != nil {
		return ""
	}
	var w struct {
		Folder string `json:"folder"`
	}
	if json.Unmarshal(data, &w) != nil {
		return ""
	}
	u, err := url.Parse(w.Folder)
	if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") || !filepath.IsAbs(u.Path) {
		return ""
	}
	return filepath.Clean(u.Path)
}

// readPanels reads a window's open session panels, read only: the IDE
// may be writing the database.
func readPanels(ctx context.Context, path string) (ideWindow, error) {
	w := ideWindow{titles: map[string]string{}}
	if fi, err := os.Lstat(path); err != nil {
		if os.IsNotExist(err) {
			return w, nil
		}
		return w, err
	} else if !fi.Mode().IsRegular() {
		return w, nil
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(2000)")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String())
	if err != nil {
		return w, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var raw []byte
	err = db.QueryRowContext(ctx, `SELECT value FROM ItemTable WHERE key = ?`, ideStateKey).Scan(&raw)
	if err == sql.ErrNoRows {
		return w, nil
	}
	if err != nil {
		return w, err
	}
	var st struct {
		Entries []struct {
			ID     string `json:"id"`
			Title  string `json:"title"`
			Source string `json:"source"`
		} `json:"sessionPanels.entries"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return w, err
	}
	for _, e := range st.Entries {
		if !idPattern.MatchString(e.ID) || (e.Source != "" && e.Source != "local") {
			continue
		}
		if _, dup := w.titles[e.ID]; dup {
			continue
		}
		w.ids = append(w.ids, e.ID)
		w.titles[e.ID] = e.Title
	}
	return w, nil
}
