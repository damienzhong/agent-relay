package setup

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"
)

// 新建团队 · 选择文件夹 (v20 13n-new): the dialog's 「选择文件夹…」 shows the
// macOS folder panel through the window process and returns the folder.
// A folder chosen there may be read and added as a project even when it
// is outside every added folder: the owner pointed at it on this Mac.
// Typed paths keep the older rule (inside an added folder).

const teamPickAPI = "/api/console/teams/pick"

// pickLimit is how long the owner may take in the panel; pickKeep how
// long a chosen folder may be read and added afterwards.
const (
	pickLimit = 5 * time.Minute
	pickKeep  = time.Hour
)

func (s *Server) teamPick(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
		return
	}
	// The panel may stay open longer than the server's write timeout.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(pickLimit + 30*time.Second))
	path, err := s.svc.PickTeamFolder(r.Context())
	var we ErrWorkspace
	switch {
	case errors.Is(err, ErrCancelled):
		writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
	case errors.Is(err, errNoGUI):
		// No window process (script mode): the page asks for the path.
		writeJSON(w, http.StatusOK, map[string]any{"typed": true})
	case errors.As(err, &we):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": we.Reason + "。"})
	case err != nil:
		s.svc.logf("team pick: %v", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "没能打开选文件夹的窗口，请重试。"})
	default:
		writeJSON(w, http.StatusOK, map[string]string{"path": path})
	}
}

// PickTeamFolder shows the folder panel and remembers the real path of
// the folder chosen.
func (s *Service) PickTeamFolder(ctx context.Context) (string, error) {
	if s.cfg.GUI == nil || s.headless() {
		return "", errNoGUI
	}
	c, cancel := context.WithTimeout(ctx, pickLimit)
	defer cancel()
	path, err := s.cfg.GUI.PickFolder(c)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(real) {
		return "", errors.New("the folder chosen cannot be read")
	}
	if real == "/" || real == filepath.Clean(s.cfg.Home) {
		return "", ErrWorkspace{"不能用整个磁盘或个人文件夹当项目，请选项目自己的文件夹"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.picked == nil {
		s.picked = map[string]time.Time{}
	}
	now := s.now()
	for p, at := range s.picked {
		if now.Sub(at) > pickKeep {
			delete(s.picked, p)
		}
	}
	s.picked[real] = now
	return real, nil
}

// wasPicked reports whether real was chosen in the folder panel lately.
func (s *Service) wasPicked(real string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.picked[real]
	return ok && s.now().Sub(at) <= pickKeep
}

// helpers are the AI helpers that have a workspace.
func (s *Service) helpers(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT executor FROM workspace WHERE removed_at IS NULL ORDER BY executor`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
