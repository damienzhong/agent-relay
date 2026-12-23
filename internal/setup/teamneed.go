package setup

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"agentrelay/internal/team"
)

// 交给 AI 团队 (P2.3.2): a need for the module's product member, the
// owner's decisions on its design versions, and the design screens shown
// on the page. Nothing here starts an AI by itself: a step made ready
// wakes the team runner, which dispatches it as any other.

const teamFileAPI = "/api/console/teams/file"

// head is the project's current full commit (a need's developer works in
// a copy of it); nil when the project has no git.
func (s *Service) head(project string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		r, ok := s.repo(ctx, project)
		if !ok {
			return "", errors.New("项目不是 git 仓库，或这台 Mac 没有 git")
		}
		out, err := r.Output(ctx, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(out), nil
	}
}

// heads are project's n newest local branch heads (full commits).
func (s *Service) heads(project string) func(context.Context, int) ([]string, error) {
	return func(ctx context.Context, n int) ([]string, error) {
		r, ok := s.repo(ctx, project)
		if !ok {
			return nil, errors.New("项目不是 git 仓库，或这台 Mac 没有 git")
		}
		out, err := r.Output(ctx, "for-each-ref", "--sort=-committerdate", "--count="+strconv.Itoa(n), "--format=%(objectname)", "refs/heads")
		if err != nil {
			return nil, err
		}
		var list []string
		for _, l := range strings.Split(out, "\n") {
			if l = strings.TrimSpace(l); l != "" && !slices.Contains(list, l) {
				list = append(list, l)
			}
		}
		return list, nil
	}
}

// createNeed records a need for the module's product member.
func (s *Service) createNeed(ctx context.Context, t teamRow, env team.Env, module int64, n team.NeedIntake) (any, error) {
	n.TeamID, n.ModuleID = t.ID, module
	id, existing, err := team.CreateNeed(ctx, s.db, env, n)
	if err != nil {
		return nil, err
	}
	if !existing {
		s.WakeTeam()
	}
	return map[string]any{"id": id, "existing": existing}, nil
}

// decideDesign is the owner's decision on a design version from the
// console: the same record as the phone's.
func (s *Service) decideDesign(ctx context.Context, t teamRow, env team.Env, d team.Decide) (any, error) {
	d.Channel = "console"
	r, err := team.DecideDesign(ctx, s.db, env, t.ID, d)
	if err != nil {
		return nil, err
	}
	if r.Done {
		s.WakeTeam()
	}
	return r, nil
}

// teamFile shows one design screen of a need (or an attachment of a task)
// on the page: only a file the task recorded, with the content it
// recorded, as an image that runs nothing.
func (s *Server) teamFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	tid, _ := strconv.ParseInt(q.Get("team"), 10, 64)
	task, _ := strconv.ParseInt(q.Get("task"), 10, 64)
	rel := q.Get("path")
	t, err := s.svc.teamRow(ctx, tid)
	if err != nil || rel == "" || filepath.IsAbs(rel) || !filepath.IsLocal(rel) || team.MediaType(rel) == "" {
		http.NotFound(w, r)
		return
	}
	// A design screen by its version and path (team_screen keeps the SHA
	// of each as delivered, even when an older version or another screen
	// has the same content); an attachment or evidence file as recorded.
	var sum string
	err = s.svc.db.QueryRowContext(ctx, `SELECT sha256 FROM (
 SELECT 0 AS src,c.id,c.sha256 FROM team_screen c JOIN team_task k ON k.id=c.task_id WHERE c.task_id=? AND k.team_id=? AND c.path=?
 UNION ALL SELECT 1,a.id,a.sha256 FROM team_artifact a JOIN team_task k ON k.id=a.task_id
 WHERE a.task_id=? AND k.team_id=? AND a.path=? AND a.kind IN ('material','evidence')) ORDER BY src, id DESC LIMIT 1`,
		task, tid, filepath.Clean(rel), task, tid, filepath.Clean(rel)).Scan(&sum)
	if errors.Is(err, sql.ErrNoRows) || err != nil {
		http.NotFound(w, r)
		return
	}
	path := filepath.Join(t.Handoff, filepath.Clean(rel))
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > team.MaxMedia {
		http.NotFound(w, r)
		return
	}
	b := make([]byte, fi.Size())
	if _, err := f.ReadAt(b, 0); err != nil && fi.Size() > 0 {
		http.NotFound(w, r)
		return
	}
	if team.Digest(b) != sum {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "这个文件在交付后改过了。"})
		return
	}
	h := w.Header()
	h.Set("Content-Type", team.MediaType(rel))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox")
	h.Set("Cache-Control", "private, max-age=300")
	if team.ScreenType(rel) == "" {
		// A recording: ranges for the player, from the bytes just checked.
		http.ServeContent(w, r, filepath.Base(rel), fi.ModTime(), bytes.NewReader(b))
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}
